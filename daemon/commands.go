package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/leva"
)

// Request refusals and failures. A refusal (ErrReleased, ErrDisconnected,
// ErrBrewOpen, ErrSpecMismatch, ErrInvalidPower, ErrColdMode,
// ErrPowerUnknown) means nothing was sent.
// ErrDisconnected also covers a connection on which no report line has been
// observed yet (just connected, or a spec mismatch, which never starts
// reports): until then nothing is known about a running brew.
var (
	ErrDisconnected   = errors.New("daemon: not connected to the machine")
	ErrBrewOpen       = errors.New("daemon: a brew is in progress")
	ErrSpecMismatch   = errors.New("daemon: machine XML does not match the loaded spec")
	ErrVerifyFailed   = errors.New("daemon: machine did not reach the requested power state")
	ErrIncompleteDump = errors.New("daemon: settings dump is incomplete")
	ErrInvalidPower   = errors.New("daemon: invalid power state")
	// ErrColdMode: PID1 control is off (mode CLD). What the power toggles
	// do from there is unverified; leave cold mode on the machine.
	ErrColdMode = errors.New("daemon: machine is in cold mode (PID1 control off); switch it on at the machine")
	// ErrPowerUnknown: reports arrive but their mode field is not one the
	// daemon knows, so a power switch could not be verified.
	ErrPowerUnknown = errors.New("daemon: machine reports an unrecognised power mode")
)

// powerCmd maps a target state to its power toggle. These are the only
// commands to port 23 that change the machine; the other writes are an
// apply's EEPROM image, which goes through restore.Send (see the package
// comment).
var powerCmd = map[PowerState]string{
	PowerActive:  "MCa",
	PowerEco:     "MCe",
	PowerStandby: "MCE",
}

// Dump is a settings dump: the reply lines (CR+LF stripped), the firmware
// version from the id banner ("unknown" if none) and the completion time.
type Dump struct {
	Lines    []string
	Firmware string
	Done     time.Time
}

// request is one unit of work for the command worker. run gets the
// connection current when the worker took the request.
type request struct {
	ctx  context.Context
	run  func(ctx context.Context, conn *leva.Conn)
	done chan struct{}
	// apply marks the apply's own requests (after its transfer): they run
	// while the record is running. Every other request is refused then.
	apply bool
	err   error // set by the worker when it refused the request
}

// worker serves requests one at a time until ctx is done. While the
// apply's hold is set it runs none (the machine is away, the line may be
// in the bootloader); while an apply record is running it runs only the
// apply's own requests. A refused request gets ErrApplyRunning.
func (d *Daemon) worker(ctx context.Context) {
	defer close(d.workerDone)
	for {
		select {
		case <-ctx.Done():
			return
		case req := <-d.reqs:
			d.mu.RLock()
			conn, held := d.conn, d.applyHold
			d.mu.RUnlock()
			switch {
			case held, !req.apply && d.applyRunning():
				req.err = ErrApplyRunning
			default:
				rctx, cancel := context.WithCancel(req.ctx)
				stop := context.AfterFunc(ctx, cancel) // Run's end aborts the request
				req.run(rctx, conn)
				stop()
				cancel()
			}
			close(req.done)
		}
	}
}

// do hands run to the worker and waits for it. Without a running worker it
// waits for ctx; after Run has returned it fails with ErrDisconnected.
// While an apply runs it fails with ErrApplyRunning, and run does not run.
func (d *Daemon) do(ctx context.Context, run func(context.Context, *leva.Conn)) error {
	return d.send(&request{ctx: ctx, run: run, done: make(chan struct{})})
}

// doApply is do for the apply's own requests after its transfer.
func (d *Daemon) doApply(ctx context.Context, run func(context.Context, *leva.Conn)) error {
	return d.send(&request{ctx: ctx, run: run, done: make(chan struct{}), apply: true})
}

func (d *Daemon) send(req *request) error {
	select {
	case d.reqs <- req:
	case <-d.workerDone:
		return ErrDisconnected
	case <-req.ctx.Done():
		return req.ctx.Err()
	}
	<-req.done // run honours ctx, so this ends promptly once ctx is done
	return req.err
}

// refuse runs the checks a request makes before sending anything, in this
// order: (power only) an open apply (ErrApplyOpen), released
// (ErrReleased), disconnected, (power only) spec mismatch (MC? named
// another XML), no report observed yet on this connection, which covers
// a spec check that has not finished (ErrDisconnected), (power only) cold
// or unrecognised mode, brew open. A dump needs no known power mode.
func (d *Daemon) refuse(conn *leva.Conn, st Status, power bool) error {
	switch {
	case power && d.applyOpen():
		return ErrApplyOpen
	case st.ReleasedUntil != nil:
		return releasedErr(*st.ReleasedUntil)
	case conn == nil || !st.Connected:
		return ErrDisconnected
	case power && st.SpecMismatch:
		return ErrSpecMismatch
	case !st.Reporting:
		return ErrDisconnected
	case power && st.Power == PowerCold:
		return ErrColdMode
	case power && st.Power == PowerUnknown:
		return ErrPowerUnknown
	case st.BrewOpen:
		return ErrBrewOpen
	}
	return nil
}

// SetPower switches the machine to want (active, eco or standby) and
// verifies the switch from the report stream. It returns the observed state,
// also on failure. It refuses without sending anything on an invalid want
// (ErrInvalidPower), while an apply is open (ErrApplyOpen) or running
// (ErrApplyRunning), while released (ErrReleased), when disconnected or before the first report line on
// this connection (ErrDisconnected), on a spec mismatch (ErrSpecMismatch) or
// while a brew is open, pumping or coasting (ErrBrewOpen); it succeeds
// without sending anything when the machine is already in want.
// ErrVerifyFailed means the command went out but the state did not follow
// within tuning.verifyTimeout.
func (d *Daemon) SetPower(ctx context.Context, want PowerState) (PowerState, error) {
	cmd, ok := powerCmd[want]
	if !ok {
		return d.Status().Power, fmt.Errorf("%w: %q", ErrInvalidPower, want)
	}
	var (
		got  PowerState
		rerr error
	)
	err := d.do(ctx, func(ctx context.Context, conn *leva.Conn) {
		got, rerr = d.setPower(ctx, conn, want, cmd)
	})
	if err != nil {
		return d.Status().Power, err
	}
	return got, rerr
}

// setPower is SetPower's work on the worker: the refusals, the command
// cmd for want, the verify. The apply calls it after its transfer.
func (d *Daemon) setPower(ctx context.Context, conn *leva.Conn, want PowerState, cmd string) (PowerState, error) {
	st := d.Status()
	if err := d.refuse(conn, st, true); err != nil {
		return st.Power, err
	}
	if st.Power == want {
		return want, nil
	}
	slog.Info("setting power", "from", st.Power, "to", want, "cmd", cmd)
	if _, err := conn.Command(ctx, cmd); err != nil {
		return d.Status().Power, err
	}
	return d.verifyPower(ctx, want)
}

// verifyPower polls Status().Power until it is want or tuning.verifyTimeout passes.
func (d *Daemon) verifyPower(ctx context.Context, want PowerState) (PowerState, error) {
	deadline := time.Now().Add(d.tn.verifyTimeout)
	t := time.NewTicker(d.tn.verifyPoll)
	defer t.Stop()
	for {
		got := d.Status().Power
		if got == want {
			return got, nil
		}
		if !time.Now().Before(deadline) {
			slog.Warn("power state not verified", "want", want, "got", got)
			return got, ErrVerifyFailed
		}
		select {
		case <-ctx.Done():
			return d.Status().Power, ctx.Err()
		case <-t.C:
		}
	}
}

// DumpMCu returns the machine's user settings (MCu). A dump that fails
// backup.ParseMCu gives ErrIncompleteDump.
func (d *Daemon) DumpMCu(ctx context.Context) (Dump, error) { return d.dump(ctx, "MCu") }

// DumpMCm returns the machine's settings memory (MCm) as Intel HEX. A dump
// that fails backup.ParseMCm gives ErrIncompleteDump.
func (d *Daemon) DumpMCm(ctx context.Context) (Dump, error) { return d.dump(ctx, "MCm") }

// dump runs cmd with the dump timings. It refuses, sending nothing, while
// released with ErrReleased, when disconnected or before the first report line on this connection (so also
// on a spec mismatch, where reports never start) with ErrDisconnected, and
// while a brew is open with ErrBrewOpen. An empty reply is incomplete.
func (d *Daemon) dump(ctx context.Context, cmd string) (Dump, error) {
	var (
		out  Dump
		rerr error
	)
	err := d.do(ctx, func(ctx context.Context, conn *leva.Conn) {
		if rerr = d.refuse(conn, d.Status(), false); rerr != nil {
			return
		}
		lines, err := conn.CommandOpts(ctx, cmd, d.tn.dumpFirstLine, d.tn.dumpIdleGap)
		if err != nil {
			rerr = fmt.Errorf("daemon: %s dump: %w", cmd, err)
			return
		}
		if !complete(cmd, lines) {
			rerr = fmt.Errorf("%w: %s, %d lines", ErrIncompleteDump, cmd, len(lines))
			return
		}
		fw := leva.FirmwareVersion(conn.ID())
		if fw == "" {
			fw = "unknown"
		}
		out = Dump{Lines: lines, Firmware: fw, Done: time.Now().UTC()}
	})
	if err != nil {
		return Dump{}, err
	}
	return out, rerr
}

// complete reports whether a dump reply is whole: non-empty, and for MCm and
// MCu passing backup.ParseMCm / backup.ParseMCu. Trailing blank lines are
// ignored.
func complete(cmd string, lines []string) bool {
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return len(lines) > 0 && len(backup.CheckDump(cmd, lines)) == 0
}
