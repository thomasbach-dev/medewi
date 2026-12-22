package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/backup/backuptest"
	"github.com/thomasbach-dev/medewi/bootloader"
	"github.com/thomasbach-dev/medewi/fixture"
	"github.com/thomasbach-dev/medewi/leva"
	"github.com/thomasbach-dev/medewi/sim"
	"github.com/thomasbach-dev/medewi/store"
	"github.com/thomasbach-dev/medewi/xmodem"
)

// These tests run a whole apply against the simulator's bootloader port
// on 127.0.0.1. applySim checks at the end of each that no forbidden
// bootloader key arrived and that the tripwire saw nothing.

// startApply runs a daemon for apply tests and waits for a report line.
func startApply(t *testing.T, s *sim.Server, cfgFn func(*Config), tune ...func(*tuning)) applyEnv {
	t.Helper()
	e := runApplyDaemon(t, s, cfgFn, tune...)
	waitFor(t, "a report line", func() bool { st := e.d.Status(); return st.Reporting && st.SpecOK })
	return e
}

// planApply makes a plan and fails the test on an error.
func planApply(t *testing.T, d *Daemon, sets ...ApplySet) Apply {
	t.Helper()
	a, err := d.PlanApply(reqCtx(t), sets, false)
	if err != nil {
		t.Fatalf("PlanApply: %v", err)
	}
	return a
}

// waitApplyEnd waits until the record is closed or open and returns it.
func waitApplyEnd(t *testing.T, d *Daemon) Apply {
	t.Helper()
	var a Apply
	waitFor(t, "the apply to end", func() bool {
		a, _ = d.Apply()
		return a.State == ApplyClosed || a.State == ApplyOpen
	})
	return a
}

// confirmed plans sets, confirms the plan and waits for its end.
func confirmed(t *testing.T, d *Daemon, sets ...ApplySet) Apply {
	t.Helper()
	p := planApply(t, d, sets...)
	if err := d.ConfirmApply(reqCtx(t), p.ID); err != nil {
		t.Fatalf("ConfirmApply: %v", err)
	}
	return waitApplyEnd(t, d)
}

// storedApply returns the stored record and the Apply in its Doc.
func storedApply(t *testing.T, st *store.Store) (Apply, store.ApplyRecord) {
	t.Helper()
	rec, ok, err := st.Apply(context.Background())
	if err != nil || !ok {
		t.Fatalf("store.Apply: %v, %v", ok, err)
	}
	var doc applyDoc
	if err := json.Unmarshal(rec.Doc, &doc); err != nil {
		t.Fatalf("the record's doc: %v", err)
	}
	return doc.Apply, rec
}

// sameJSON fails unless a and b encode to the same JSON.
func sameJSON(t *testing.T, what string, a, b any) {
	t.Helper()
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	if !bytes.Equal(ja, jb) {
		t.Errorf("%s differ:\n%s\n%s", what, ja, jb)
	}
}

func stepTexts(a Apply) []string {
	out := make([]string, len(a.Steps))
	for i, s := range a.Steps {
		out[i] = s.Text
	}
	return out
}

// imageWith returns a copy of img with b at off and the fixture's
// checksum byte made again.
func imageWith(img []byte, off int, b ...byte) []byte {
	out := slices.Clone(img)
	copy(out[off:], b)
	var sum byte
	for _, v := range out[0x10:0x20] {
		sum ^= v
	}
	out[0x0F] = sum
	return out
}

// gain30 is the fixture's image with Alpha/Gain at 30.0 (raw 300).
func gain30() []byte { return imageWith(applyImage(), 0x12, 0x2C, 0x01) }

// sentBlocks is the step of a transfer of img.
func sentBlocks(img []byte) string {
	return fmt.Sprintf("sent %d blocks", (len(bootloader.Text(img))+xmodem.BlockSize-1)/xmodem.BlockSize)
}

var setGain = ApplySet{Path: "Alpha/Gain", Value: "30"}

// stopCmd is the stream stop, "MC " (a key of sim.Config.Switch).
const stopCmd = "MC" + " "

func TestApplyGood(t *testing.T) {
	t.Parallel()
	f := applyFixture(t)
	s := applySim(t, sim.Config{})
	e := startApply(t, s, nil)
	got := confirmed(t, e.d, setGain)

	if got.State != ApplyClosed || got.Result != ResultApplied || got.Message != "applied and verified" || got.Action != "apply" {
		t.Errorf("state %q, result %q, message %q, action %q", got.State, got.Result, got.Message, got.Action)
	}
	want := gain30()
	if !bytes.Equal(s.Image(), want) {
		t.Error("the sim's image is not the fixture with Gain 30.0 and its checksum")
	}
	wantSteps := []string{
		"session ended, entering the bootloader",
		sentBlocks(want),
		"machine is back",
		"MCm: identical to the image sent",
		// The fixture's image has no profile slots: the read is refused.
		"machine read: refused: profile slot 1: reserved byte 0x09 reads 0x00, want 0x01; a setting medewi does not know is in use",
		"MCu: Alpha/Gain shows 30.0%; nothing else changed",
		"applied and verified",
	}
	if !slices.Equal(stepTexts(got), wantSteps) {
		t.Errorf("steps\n%q\nwant\n%q", stepTexts(got), wantSteps)
	}
	stored, rec := storedApply(t, e.st)
	sameJSON(t, "the stored record and Apply()", stored, got)
	if rec.ID != got.ID || rec.State != "closed" || !bytes.Equal(rec.OldImage, f.Image) || !bytes.Equal(rec.NewImage, want) {
		t.Errorf("stored id %q, state %q, old image ok %v, new image ok %v", rec.ID, rec.State,
			bytes.Equal(rec.OldImage, f.Image), bytes.Equal(rec.NewImage, want))
	}
	st := e.d.Status()
	if st.Apply == nil || *st.Apply != (ApplyStatus{ID: got.ID, State: ApplyClosed, Message: "applied and verified"}) {
		t.Errorf("Status().Apply = %+v", st.Apply)
	}
	if !st.Reporting {
		t.Error("the daemon does not report after the apply")
	}
	if n := s.BootloaderConns(); n != 1 {
		t.Errorf("bootloader connections %d, want 1", n)
	}
	if mcu, mcm, _, ok := e.d.ApplyBackup(got.ID); !ok || !slices.Equal(mcu, f.MCu) || !slices.Equal(mcm, f.MCm) {
		t.Error("ApplyBackup of the record does not give the plan's dumps")
	}
}

func TestApplyNoSets(t *testing.T) {
	t.Parallel()
	f := applyFixture(t)
	s := applySim(t, sim.Config{})
	e := startApply(t, s, nil)
	got := confirmed(t, e.d)
	if got.State != ApplyClosed || got.Result != ResultApplied {
		t.Errorf("state %q, result %q", got.State, got.Result)
	}
	if !bytes.Equal(s.Image(), f.Image) {
		t.Error("the image changed")
	}
	if !slices.Contains(stepTexts(got), "MCu: nothing changed") {
		t.Errorf("steps %q", stepTexts(got))
	}
}

// noTransfer checks that nothing went to the bootloader and the image
// is the fixture's.
func noTransfer(t *testing.T, s *sim.Server) {
	t.Helper()
	if n := s.BootloaderConns(); n != 0 {
		t.Errorf("bootloader connections %d, want 0", n)
	}
	if !bytes.Equal(s.Image(), applyImage()) {
		t.Error("the image changed")
	}
}

func TestApplyConfirmWrongID(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	e := startApply(t, s, nil)
	p := planApply(t, e.d, setGain)
	if err := e.d.ConfirmApply(reqCtx(t), "zzzzzz"); !errors.Is(err, ErrNoPlan) {
		t.Errorf("error %v, want ErrNoPlan", err)
	}
	if a, ok := e.d.Apply(); !ok || a.ID != p.ID || a.State != ApplyPlanned {
		t.Errorf("Apply() = %+v, %v; want the plan", a, ok)
	}
	noTransfer(t, s)
}

func TestApplyConfirmExpired(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	e := startApply(t, s, nil)
	p := planApply(t, e.d, setGain)
	e.clk.Advance(15*time.Minute + time.Second)
	if err := e.d.ConfirmApply(reqCtx(t), p.ID); !errors.Is(err, ErrNoPlan) {
		t.Errorf("error %v, want ErrNoPlan", err)
	}
	noTransfer(t, s)
}

func TestApplyConfirmStale(t *testing.T) {
	t.Parallel()
	t.Run("a setting", func(t *testing.T) {
		t.Parallel()
		s := applySim(t, sim.Config{})
		e := startApply(t, s, nil)
		p := planApply(t, e.d, setGain)
		s.SetImage(imageWith(applyImage(), 0x10, 4)) // Level 3 -> 4
		if err := e.d.ConfirmApply(reqCtx(t), p.ID); !errors.Is(err, ErrPlanStale) {
			t.Errorf("error %v, want ErrPlanStale", err)
		}
		if n := s.BootloaderConns(); n != 0 {
			t.Errorf("bootloader connections %d, want 0", n)
		}
		if a, _ := e.d.Apply(); a.State != ApplyPlanned {
			t.Errorf("state %q, want the plan kept", a.State)
		}
	})
	t.Run("only the counter", func(t *testing.T) {
		t.Parallel()
		s := applySim(t, sim.Config{})
		e := startApply(t, s, nil)
		p := planApply(t, e.d, setGain)
		counted := applyImage()
		counted[applyStateBase]++ // the counter 0x012A -> 0x012B
		s.SetImage(counted)
		if err := e.d.ConfirmApply(reqCtx(t), p.ID); err != nil {
			t.Fatalf("ConfirmApply: %v", err)
		}
		got := waitApplyEnd(t, e.d)
		if got.State != ApplyClosed || got.Result != ResultApplied {
			t.Errorf("state %q, result %q", got.State, got.Result)
		}
		want := gain30()
		want[applyStateBase]++
		if !bytes.Equal(s.Image(), want) {
			t.Error("the new image does not carry the new counter")
		}
		if _, rec := storedApply(t, e.st); !bytes.Equal(rec.OldImage, counted) {
			t.Error("the old image is not the newest MCm")
		}
	})
}

func TestApplyConfirmRefusals(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		cfg     sim.Config
		prepare func(t *testing.T, e applyEnv)
		wantErr error
	}{
		{
			name: "brew open",
			// The plan's MCm starts a shot.
			cfg: sim.Config{Switch: map[string][]fixture.Event{"MCm": stream(pumpLines(20)...)}},
			prepare: func(t *testing.T, e applyEnv) {
				waitFor(t, "brew open", func() bool { return e.d.Status().BrewOpen })
			},
			wantErr: ErrBrewOpen,
		},
		{
			name:    "program frame",
			prepare: func(_ *testing.T, e applyEnv) { showFrame(e.d, warmUpFrame, e.clk.Now()) },
			wantErr: ErrProgramRunning,
		},
		{
			name: "released",
			prepare: func(t *testing.T, e applyEnv) {
				if _, err := e.d.Release(reqCtx(t), time.Now().Add(time.Hour)); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: ErrReleased,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := applySim(t, tc.cfg)
			e := startApply(t, s, nil)
			p := planApply(t, e.d, setGain)
			tc.prepare(t, e)
			if err := e.d.ConfirmApply(reqCtx(t), p.ID); !errors.Is(err, tc.wantErr) {
				t.Errorf("error %v, want %v", err, tc.wantErr)
			}
			noTransfer(t, s)
			if _, ok, _ := e.st.Apply(context.Background()); ok {
				t.Error("a refused confirm stored a record")
			}
		})
	}
}

func TestApplyConfirmTwice(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	e := startApply(t, s, nil)
	p := planApply(t, e.d, setGain)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() { errs[i] = e.d.ConfirmApply(reqCtx(t), p.ID) })
	}
	wg.Wait()
	ok, running := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ErrApplyRunning):
			running++
		default:
			t.Errorf("error %v", err)
		}
	}
	if ok != 1 || running != 1 {
		t.Errorf("errors %v; want one nil and one ErrApplyRunning", errs)
	}
	if a := waitApplyEnd(t, e.d); a.Result != ResultApplied {
		t.Errorf("result %q", a.Result)
	}
	if n := s.BootloaderConns(); n != 1 {
		t.Errorf("bootloader connections %d, want 1", n)
	}
}

func TestApplyStoreFailsBeforeTransfer(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	e := startApply(t, s, nil, func(k *tuning) {
		k.applyStoreWrite = func(context.Context, func(context.Context) error) error { return errors.New("disk full") }
	})
	p := planApply(t, e.d, setGain)
	mcq := count(s.Received(), "MC?")
	if err := e.d.ConfirmApply(reqCtx(t), p.ID); !errors.Is(err, ErrApplyStore) {
		t.Fatalf("error %v, want ErrApplyStore", err)
	}
	noTransfer(t, s)
	st := e.d.Status()
	if !st.Reporting || st.Apply != nil {
		t.Errorf("reporting %v, apply %+v; want the session kept and no record", st.Reporting, st.Apply)
	}
	if n := count(s.Received(), "MC "); n != 0 {
		t.Errorf("the stream was stopped %d times", n)
	}
	if n := count(s.Received(), "MC?"); n != mcq {
		t.Errorf("MC? sent %d times, was %d: the session was not kept", n, mcq)
	}
	// The session takes commands again.
	if _, err := e.d.DumpMCu(reqCtx(t)); err != nil {
		t.Errorf("DumpMCu after the refusal: %v", err)
	}
}

func TestApplyNoBanner(t *testing.T) {
	t.Parallel()
	// Only the banner on connect: after "MC " no idle banner comes, as when
	// another client keeps a stream on.
	s := applySim(t, sim.Config{BannerInterval: time.Hour})
	e := startApply(t, s, nil, func(k *tuning) { k.releaseBannerTimeout = 300 * time.Millisecond })
	got := confirmed(t, e.d, setGain)
	if got.State != ApplyClosed || got.Result != ResultNotApplied ||
		got.Message != "not applied: nothing was sent (the machine did not go idle)" {
		t.Errorf("state %q, result %q, message %q", got.State, got.Result, got.Message)
	}
	noTransfer(t, s)
	waitFor(t, "reporting again", func() bool { return e.d.Status().Reporting })
}

// The daemon writes no byte to port 23 from the "MC " of its stop until
// restore.Send has returned, and does not dial it: every byte the
// daemon writes to port 23 is counted on the wire.
func TestApplyNothingSentWhileAway(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	var (
		dp                atomic.Pointer[Daemon]
		powerErr, dumpErr error
		calledDuringSend  atomic.Bool
		out               wireLog      // every byte the daemon wrote to port 23
		dials             atomic.Int64 // the daemon's dials of port 23
		atDial, atClose   atomic.Int64 // bytes written when the bootloader connection opened, closed
		tailAtDial        atomic.Value // the last bytes written before it opened
		dialsAtClose      atomic.Int64
	)
	e := startApply(t, s, func(c *Config) {
		c.DisplayEvery, c.DisplayFor = 30*time.Millisecond, 15*time.Millisecond
	}, func(k *tuning) {
		k.dial = func(ctx context.Context, addr string) (*leva.Conn, error) {
			dials.Add(1)
			var nd net.Dialer
			nc, err := nd.DialContext(ctx, "tcp", addr)
			if err != nil {
				return nil, err
			}
			return leva.NewConn(&countingConn{Conn: nc, log: &out}), nil
		}
		k.restoreOpts.Dial = func(ctx context.Context, addr string) (net.Conn, error) {
			n, tail := out.snapshot()
			atDial.Store(int64(n))
			tailAtDial.Store(tail)
			var nd net.Dialer
			c, err := nd.DialContext(ctx, "tcp", addr)
			if err != nil {
				return nil, err
			}
			return &closeHook{Conn: c, closed: func() {
				n, _ := out.snapshot()
				atClose.Store(int64(n))
				dialsAtClose.Store(dials.Load())
			}}, nil
		}
		k.restoreOpts.Banner = func(string, int) {
			// Before the first byte to the bootloader.
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, powerErr = dp.Load().SetPower(ctx, PowerEco)
			_, dumpErr = dp.Load().DumpMCu(ctx)
			calledDuringSend.Store(true)
		}
	})
	dp.Store(e.d)
	waitFor(t, "a display sample", func() bool { return count(s.Received(), "MC@") > 0 })
	p := planApply(t, e.d, setGain)
	dialsAtConfirm := dials.Load()
	if err := e.d.ConfirmApply(reqCtx(t), p.ID); err != nil {
		t.Fatal(err)
	}
	got := waitApplyEnd(t, e.d)
	if got.Result != ResultApplied {
		t.Fatalf("result %q, steps %q", got.Result, stepTexts(got))
	}
	if !calledDuringSend.Load() {
		t.Fatal("the bootloader banner hook did not run")
	}
	if !errors.Is(powerErr, ErrApplyRunning) || !errors.Is(dumpErr, ErrApplyRunning) {
		t.Errorf("SetPower: %v, DumpMCu: %v; want ErrApplyRunning", powerErr, dumpErr)
	}
	tail, _ := tailAtDial.Load().(string)
	if !strings.HasSuffix(strings.TrimRight(tail, "\r\n"), "MC ") {
		t.Errorf("the last bytes on port 23 before the transfer are %q, want the stop's \"MC \"", tail)
	}
	if a, c := atDial.Load(), atClose.Load(); c != a {
		t.Errorf("the daemon wrote %d bytes to port 23 during the transfer", c-a)
	}
	if n := dialsAtClose.Load(); n != dialsAtConfirm {
		t.Errorf("the daemon dialled port 23 %d times between the confirm and the end of the transfer", n-dialsAtConfirm)
	}
}

// wireLog keeps every byte written through a countingConn.
type wireLog struct {
	mu  sync.Mutex
	buf []byte
}

// snapshot returns the number of bytes written and the last 16 of them.
func (w *wireLog) snapshot() (int, string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.buf), string(w.buf[max(0, len(w.buf)-16):])
}

// countingConn is a net.Conn that logs what is written to it.
type countingConn struct {
	net.Conn
	log *wireLog
}

func (c *countingConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.log.mu.Lock()
	c.log.buf = append(c.log.buf, p[:n]...)
	c.log.mu.Unlock()
	return n, err
}

// closeHook is a net.Conn that calls closed on its first Close.
type closeHook struct {
	net.Conn
	once   sync.Once
	closed func()
}

func (c *closeHook) Close() error {
	c.once.Do(c.closed)
	return c.Conn.Close()
}

// fakeBootloader returns a restore dial to a local peer that runs peer
// on the connection; the sim's bootloader port is not touched.
func fakeBootloader(t *testing.T, peer func(c net.Conn)) func(context.Context, string) (net.Conn, error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		peer(c)
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		<-done
	})
	return func(ctx context.Context, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", ln.Addr().String())
	}
}

func TestApplyOutcomes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		cfg     sim.Config
		tune    func(t *testing.T, k *tuning)
		state   ApplyState
		result  string // closed: the result; open: in the reason
		message string // in the message
		image   []byte // the sim's image afterwards
	}{
		{
			name: "busy line",
			tune: func(t *testing.T, k *tuning) {
				k.restoreOpts.Dial = fakeBootloader(t, func(c net.Conn) {
					_, _ = c.Write([]byte("{ - PID   93.0}\r\n"))
					_, _ = io.Copy(io.Discard, c)
				})
			},
			state: ApplyClosed, result: ResultNotApplied,
			message: "not applied: nothing was sent (another client holds the machine)",
			image:   applyImage(),
		},
		{
			name: "other firmware",
			tune: func(t *testing.T, k *tuning) {
				k.restoreOpts.Dial = fakeBootloader(t, func(c net.Conn) {
					_, _ = c.Write([]byte("$id: leva! (3.1)\r\n"))
					_, _ = io.Copy(io.Discard, c)
				})
			},
			state: ApplyClosed, result: ResultNotApplied,
			message: "not applied: nothing was sent (the machine runs firmware 3.1, the plan is for 3.2)",
			image:   applyImage(),
		},
		{
			name: "reset only",
			tune: func(t *testing.T, k *tuning) {
				k.restoreOpts.Dial = fakeBootloader(t, func(c net.Conn) {
					_, _ = c.Write([]byte("$id: leva! (3.2)\r\n"))
					b := make([]byte, 2)
					_, _ = io.ReadFull(c, b) // the CR LF; then it closes
				})
			},
			state: ApplyClosed, result: ResultNotApplied,
			message: "not applied: the controller was reset, the settings are unchanged",
			image:   applyImage(),
		},
		{
			name: "cut transfer",
			cfg: sim.Config{XmodemFault: func(block, _ int) xmodem.Fault {
				if block == 5 {
					return xmodem.FaultNAK
				}
				return xmodem.FaultNone
			}},
			tune: func(_ *testing.T, k *tuning) {
				k.restoreOpts.Sender = xmodem.Sender{Retries: 2}
			},
			state:   ApplyOpen,
			result:  "partly written: the transfer was cut after block 4 of ",
			message: "partly written",
		},
		{
			name: "cut at the first block",
			cfg: sim.Config{XmodemFault: func(block, _ int) xmodem.Fault {
				if block == 1 {
					return xmodem.FaultNAK
				}
				return xmodem.FaultNone
			}},
			tune: func(_ *testing.T, k *tuning) {
				k.restoreOpts.Sender = xmodem.Sender{Retries: 2}
			},
			state:   ApplyOpen,
			result:  "partly written: the transfer was cut before the first block was acknowledged",
			message: "partly written",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := applySim(t, tc.cfg)
			e := startApply(t, s, nil, func(k *tuning) { tc.tune(t, k) })
			got := confirmed(t, e.d, setGain)
			if got.State != tc.state || !strings.Contains(got.Result, tc.result) || !strings.Contains(got.Message, tc.message) {
				t.Errorf("state %q, result %q, message %q; want %q, %q, %q", got.State, got.Result, got.Message, tc.state, tc.result, tc.message)
			}
			if tc.image != nil && !bytes.Equal(s.Image(), tc.image) {
				t.Error("the sim's image is not the old one")
			}
			stored, rec := storedApply(t, e.st)
			sameJSON(t, "the stored record and Apply()", stored, got)
			if rec.State != string(tc.state) {
				t.Errorf("stored state %q", rec.State)
			}
		})
	}
}

func TestApplyReadBack(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		mcm    func(img []byte) []byte
		state  ApplyState
		result string // closed: the result; open: in the reason
		mcm2   int    // MCm sent after the transfer
	}{
		{
			name:  "only the counter differs",
			mcm:   func(img []byte) []byte { img[applyStateBase]++; return img },
			state: ApplyClosed, result: ResultApplied, mcm2: 1,
		},
		{
			name:  "a setting differs",
			mcm:   func(img []byte) []byte { img[0x10] = 9; return img },
			state: ApplyOpen, result: "MCm: 1 row differs from the image sent", mcm2: 1,
		},
		{
			name:  "no whole MCm twice",
			mcm:   func(img []byte) []byte { return img[:2048] },
			state: ApplyOpen, result: "MCm: no whole dump", mcm2: 2,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := applySim(t, sim.Config{MCmImage: tc.mcm})
			e := startApply(t, s, nil)
			p := planApply(t, e.d, setGain)
			if err := e.d.ConfirmApply(reqCtx(t), p.ID); err != nil {
				t.Fatal(err)
			}
			_, m0 := dumpsSent(s)
			got := waitApplyEnd(t, e.d)
			if got.State != tc.state || !strings.Contains(got.Result, tc.result) {
				t.Errorf("state %q, result %q; want %q, %q", got.State, got.Result, tc.state, tc.result)
			}
			if _, m := dumpsSent(s); m-m0 != tc.mcm2 {
				t.Errorf("MCm sent %d times after the confirm, want %d", m-m0, tc.mcm2)
			}
			if !bytes.Equal(s.Image(), gain30()) {
				t.Error("the sim does not hold the new image")
			}
		})
	}
}

// changedMCu is an MCuLines hook that prints line i as line, once the
// image differs from the fixture's (after the transfer).
func changedMCu(i int, line string) func([]byte) []string {
	base := applyImage()
	return func(img []byte) []string {
		lines := applyMCuLines(img)
		if !bytes.Equal(img, base) {
			lines[i] = line
		}
		return lines
	}
}

// temp60 is the fixture's image with Alpha/Temp set to 60 (raw 61).
func temp60() []byte { return imageWith(applyImage(), 0x17, 61) }

// mcuLine is a change of the MCu after the transfer for TestMCuFindings:
// line i reads line.
func mcuLine(i int, line string) func([]string) []string {
	return func(lines []string) []string {
		lines[i] = line
		return lines
	}
}

// TestMCuFindings is the MCu compare of an apply on what a run hands it:
// the changes of the plan's edit, the plan's MCu, the MCu after the
// transfer and the image read back. TestApplyMCu runs one finding through
// a whole apply, TestApplyGood a compare without one.
func TestMCuFindings(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		set      ApplySet
		before   []byte                  // the image before the plan; nil: the fixture's
		after    func([]string) []string // changes the MCu of the new image; nil: as the image says
		findings []string
		shows    string // without findings: what the MCu shows for the set's path
	}{
		{
			name:     "unset, set to a number, still shows -°",
			set:      ApplySet{Path: "Alpha/Temp", Value: "92"},
			after:    mcuLine(5, applyLeaf("Temp", "-\xb0")),
			findings: []string{"Alpha/Temp: asked 92°, still shows -°"},
		},
		{
			name:   "set, made not set",
			set:    ApplySet{Path: "Alpha/Temp", Value: "-"},
			before: temp60(),
			shows:  "-°",
		},
		{
			name:     "set, made not set, still shows the number",
			set:      ApplySet{Path: "Alpha/Temp", Value: "-"},
			before:   temp60(),
			after:    mcuLine(5, applyLeaf("Temp", "60\xb0")),
			findings: []string{"Alpha/Temp: asked -, still shows 60°"},
		},
		{
			name:     "a changed path missing from the MCu",
			set:      ApplySet{Path: "Alpha/Temp", Value: "92"},
			after:    func(lines []string) []string { return slices.Delete(lines, 5, 6) }, // no Temp line
			findings: []string{"Alpha/Temp: asked 92°, not shown"},
		},
		{
			name:  "a word that changes (not compared)",
			set:   ApplySet{Path: "Alpha/Mode", Value: "2"},
			shows: "Auto",
		},
		{
			name:     "a word that does not change (not compared)",
			set:      ApplySet{Path: "Alpha/Mode", Value: "2"},
			after:    mcuLine(4, applyLeaf("Mode", "On")),
			findings: []string{"Alpha/Mode: asked 2, still shows On"},
		},
		{
			name:  "unset, then a number",
			set:   ApplySet{Path: "Alpha/Temp", Value: "92"},
			shows: "92°",
		},
		{
			name:     "another value on a changed path",
			set:      setGain,
			after:    mcuLine(2, applyLeaf("Gain", "31.0%")),
			findings: []string{"Alpha/Gain: asked 30.0%, shown 31.0%"},
		},
		{
			name:     "a change on another path",
			set:      setGain,
			after:    mcuLine(1, applyLeaf("Level", "9")),
			findings: []string{"Alpha/Level: asked no change (3), shown 9"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			old := tc.before
			if old == nil {
				old = applyImage()
			}
			before := backup.ParseMCu(applyMCuLines(old))
			img, changes, err := edit(applyLayout, before, old, []ApplySet{tc.set}, false)
			if err != nil {
				t.Fatal(err)
			}
			if len(changes) != 1 || changes[0].AlreadySet || bytes.Equal(img, old) {
				t.Fatalf("changes %+v, image changed %v; want one change", changes, !bytes.Equal(img, old))
			}
			lines := applyMCuLines(img)
			if tc.after != nil {
				lines = tc.after(lines)
			}
			after := backup.ParseMCu(lines)
			got := mcuFindings(applyLayout, changes, before, after, img)
			if !slices.Equal(got, tc.findings) {
				t.Errorf("findings %q, want %q", got, tc.findings)
			}
			if tc.findings == nil {
				if shows := mcuShows(after, tc.set.Path); shows != tc.shows {
					t.Errorf("the MCu shows %q for %s, want %q", shows, tc.set.Path, tc.shows)
				}
			}
		})
	}
}

// setpointImage is backuptest.Image32 (PID 1/Setpoint 93.0°, slot 1 in
// use) with two invented profiles; pid1 is slot 1's own PID 1 setpoint
// in tenths, 0 for none.
func setpointImage(pid1 int) []byte {
	img := backuptest.Image32()
	backuptest.SetSlot32(img, 1, "TEST A", map[int]byte{0x67: byte(pid1), 0x68: byte(pid1 >> 8)})
	backuptest.SetShotPoint32(img, 1, 1, 3, 9)
	backuptest.SetSlot32(img, 2, "TEST B", nil)
	backuptest.SetShotPoint32(img, 2, 1, 5, 6)
	return img
}

// setpointMCu is a small invented MCu of img under the 3.2 layout:
// PID 1/Setpoint (only "°" when blank), Profiles/Use and the PID 1 of
// slots 1 and 2. A setpoint of its own replaces the image's when not
// nil.
func setpointMCu(t *testing.T, img []byte, blank bool, own *string) []string {
	t.Helper()
	lines, err := setpointLines(img, blank, own)
	if err != nil {
		t.Fatal(err)
	}
	return lines
}

// setpointLines is setpointMCu without the test, for a sim's MCu hook.
func setpointLines(img []byte, blank bool, own *string) ([]string, error) {
	l, _ := backup.LayoutFor("3.2")
	m, err := l.Machine(img)
	if err != nil {
		return nil, err
	}
	deg := func(v *float64) string {
		if v == nil {
			return "-\xb0"
		}
		return fmt.Sprintf("%.1f\xb0", *v)
	}
	sp := deg(m.SetpointC)
	if own != nil {
		sp = *own
	}
	if blank {
		sp = "\xb0"
	}
	use := "-"
	if m.InUse > 0 {
		use = m.Slots[m.InUse-1].Label
	}
	leaf := func(depth int, label, value string) string {
		return backuptest.Cell(depth, label+strings.Repeat(" ", max(2, 15-len(label)-len(value)))+value)
	}
	return []string{
		backuptest.Cell(0, "PID 1..."),
		leaf(1, "Setpoint", sp),
		backuptest.Cell(0, "Profiles..."),
		leaf(1, "Use", use),
		backuptest.Cell(1, "Edit..."),
		backuptest.Cell(2, "1..."),
		leaf(3, "PID 1", deg(m.Slots[0].Profile.PID1C)),
		backuptest.Cell(2, "2..."),
		leaf(3, "PID 1", deg(m.Slots[1].Profile.PID1C)),
		backuptest.Cell(0, "Cancel"),
	}, nil
}

// TestMCuFindingsHiddenSetpoint: the menu can show PID 1/Setpoint without
// a number while the profile in use has its own PID 1 setpoint, equal to
// the machine-wide one or not (docs/machine-behaviour.md, "A profile's
// own setpoint"; #177). While the new image has such a profile in use,
// the blank and the image's number are no findings; the blank without
// one, or another number, still are.
func TestMCuFindingsHiddenSetpoint(t *testing.T) {
	t.Parallel()
	l, _ := backup.LayoutFor("3.2")
	n92 := "92.0\xb0"
	for _, tc := range []struct {
		name          string
		before        int // slot 1's PID 1 before, in tenths; 0: none
		set           ApplySet
		blankBefore   bool
		blankAfter    bool
		setpointAfter *string // the MCu's PID 1/Setpoint after; nil: the image's
		findings      []string
	}{
		{
			name:       "the profile in use gets a lower setpoint, blank after",
			set:        ApplySet{Path: "Profiles/Edit/1/PID 1", Value: "91"},
			blankAfter: true,
		},
		{
			name:       "the profile in use gets the same setpoint, blank after (#177)",
			set:        ApplySet{Path: "Profiles/Edit/1/PID 1", Value: "93"},
			blankAfter: true,
		},
		{
			name:        "the profile in use keeps the same setpoint, the number is back",
			before:      930,
			set:         ApplySet{Path: "Profiles/Edit/2/PID 1", Value: "91"},
			blankBefore: true,
		},
		{
			name:       "the profile in use keeps the same setpoint, number before, blank after (#177)",
			before:     930,
			set:        ApplySet{Path: "Profiles/Edit/2/PID 1", Value: "91"},
			blankAfter: true,
		},
		{
			name:          "the profile in use gets a setpoint, another number after",
			set:           ApplySet{Path: "Profiles/Edit/1/PID 1", Value: "91"},
			setpointAfter: &n92,
			findings:      []string{"PID 1/Setpoint: asked no change (93.0°), shown 92.0°"},
		},
		{
			name:       "a profile not in use gets a setpoint, blank after",
			set:        ApplySet{Path: "Profiles/Edit/2/PID 1", Value: "91"},
			blankAfter: true,
			findings:   []string{"PID 1/Setpoint: asked no change (93.0°), shown °"},
		},
		{
			name:        "the profile in use loses its setpoint, the number is back",
			before:      910,
			set:         ApplySet{Path: "Profiles/Edit/1/PID 1", Value: "0"}, // raw 0: none; the entry takes no "-"
			blankBefore: true,
		},
		{
			name:        "the profile in use gets the same setpoint, the number is back",
			before:      910,
			set:         ApplySet{Path: "Profiles/Edit/1/PID 1", Value: "93"},
			blankBefore: true,
		},
		{
			name:        "another profile in use, the number is back",
			before:      910,
			set:         ApplySet{Path: "Profiles/Use", Value: "2"},
			blankBefore: true,
		},
		{
			name:          "the number is back, another than the image's",
			before:        910,
			set:           ApplySet{Path: "Profiles/Edit/1/PID 1", Value: "0"}, // raw 0: none; the entry takes no "-"
			blankBefore:   true,
			setpointAfter: &n92,
			findings:      []string{"PID 1/Setpoint: asked no change (°), shown 92.0°"},
		},
		{
			name:        "still blank, although the image shows the number (no change)",
			before:      910,
			set:         ApplySet{Path: "Profiles/Edit/1/PID 1", Value: "0"}, // raw 0: none; the entry takes no "-"
			blankBefore: true,
			blankAfter:  true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			old := setpointImage(tc.before)
			before := backup.ParseMCu(setpointMCu(t, old, tc.blankBefore, nil))
			img, changes, err := edit(l, before, old, []ApplySet{tc.set}, false)
			if err != nil {
				t.Fatal(err)
			}
			if len(changes) != 1 || changes[0].AlreadySet {
				t.Fatalf("changes %+v; want one change", changes)
			}
			after := backup.ParseMCu(setpointMCu(t, img, tc.blankAfter, tc.setpointAfter))
			if len(after.Problems) > 0 {
				t.Fatalf("fixture MCu has problems: %+v", after.Problems)
			}
			got := mcuFindings(l, changes, before, after, img)
			if !slices.Equal(got, tc.findings) {
				t.Errorf("findings %q, want %q", got, tc.findings)
			}
		})
	}
}

// hidesSetpoint is one model of the menu: PID 1/Setpoint shows "°" alone
// while the profile in use has its own PID 1 setpoint that differs from
// the machine-wide one. The menu was seen doing that, and also blanking
// it with both equal (hidesOwnSetpoint, #177).
func hidesSetpoint(img []byte) bool {
	l, _ := backup.LayoutFor("3.2")
	m, err := l.Machine(img)
	if err != nil || m.SetpointC == nil || m.InUse == 0 {
		return false
	}
	own := m.Slots[m.InUse-1].Profile.PID1C
	return own != nil && math.Abs(*own-*m.SetpointC) > 0.05
}

// hidesOwnSetpoint is the other model of the menu: "°" alone whenever the
// profile in use has its own PID 1 setpoint, equal or not (#177).
func hidesOwnSetpoint(img []byte) bool {
	l, _ := backup.LayoutFor("3.2")
	m, err := l.Machine(img)
	return err == nil && m.SetpointMayHide()
}

// TestApplyHiddenSetpoint runs applies around a hidden PID 1/Setpoint on
// the 3.2 layout and the sim's bootloader. An apply cannot change
// PID 1/Setpoint itself: the entry lies in the state block, outside the
// region the checksum is known to cover, so the plan refuses it, hidden
// or not, and nothing is sent. The MCu check therefore never meets a
// changed setpoint that the menu hides. If this refusal goes, that check
// needs a rule for it. A profile that gets its own setpoint (#149) still
// applies without a finding.
func TestApplyHiddenSetpoint(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		before int // slot 1's PID 1 before, in tenths; 0: none
		sets   []ApplySet
		refuse string            // the plan's error; "": the apply runs
		hides  func([]byte) bool // the sim's menu model; nil: hidesSetpoint
	}{
		{
			name:   "the setpoint, hidden before",
			before: 910,
			sets:   []ApplySet{{Path: "PID 1/Setpoint", Value: "92"}},
			refuse: "PID 1/Setpoint: byte 0x0005 is outside the region the checksum is known to cover",
		},
		{
			name:   "the setpoint, not hidden",
			sets:   []ApplySet{{Path: "PID 1/Setpoint", Value: "92"}},
			refuse: "PID 1/Setpoint: byte 0x0005 is outside the region the checksum is known to cover",
		},
		{
			name:   "the setpoint and the profile's own one",
			before: 910,
			sets: []ApplySet{
				{Path: "PID 1/Setpoint", Value: "92"},
				{Path: "Profiles/Edit/1/PID 1", Value: "0"}, // raw 0: none
			},
			refuse: "PID 1/Setpoint: byte 0x0005 is outside the region the checksum is known to cover",
		},
		{
			name: "the profile in use gets a lower setpoint (#149)",
			sets: []ApplySet{{Path: "Profiles/Edit/1/PID 1", Value: "91"}},
		},
		{
			name:  "the profile in use gets the same setpoint, the menu blanks it (#177)",
			sets:  []ApplySet{{Path: "Profiles/Edit/1/PID 1", Value: "93"}},
			hides: hidesOwnSetpoint,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			hides := tc.hides
			if hides == nil {
				hides = hidesSetpoint
			}
			s := applySim(t, sim.Config{MCuLines: func(img []byte) []string {
				lines, _ := setpointLines(img, hides(img), nil)
				return lines
			}})
			s.SetImage(setpointImage(tc.before))
			e := startApply(t, s, nil, realLayout)
			if tc.refuse != "" {
				_, err := e.d.PlanApply(reqCtx(t), tc.sets, false)
				if err == nil || !strings.Contains(err.Error(), tc.refuse) {
					t.Errorf("PlanApply: %v; want a refusal with %q", err, tc.refuse)
				}
				if n := s.BootloaderConns(); n != 0 {
					t.Errorf("bootloader connections %d, want 0", n)
				}
				return
			}
			got := confirmed(t, e.d, tc.sets...)
			if got.State != ApplyClosed || got.Result != ResultApplied || len(got.Findings) > 0 {
				t.Errorf("state %q, result %q, findings %q; want closed, applied, none", got.State, got.Result, got.Findings)
			}
			if !hides(s.Image()) {
				t.Error("the new image does not hide the setpoint")
			}
		})
	}
}

// TestApplyMCu is the MCu step of a whole apply: a finding, and a damaged
// MCu. TestMCuFindings has the other findings.
func TestApplyMCu(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		hook     func(n *atomic.Int32) func([]byte) []string
		damage   int32 // damaged MCu replies after the plan
		result   string
		findings []string
		mcu      int       // MCu sent after the transfer
		set      *ApplySet // the plan's one set; nil: setGain
	}{
		{
			name: "unset, set to a number, still shows -°",
			hook: func(*atomic.Int32) func([]byte) []string {
				return changedMCu(5, applyLeaf("Temp", "-\xb0"))
			},
			set:      &ApplySet{Path: "Alpha/Temp", Value: "92"},
			result:   ResultAppliedFinding,
			findings: []string{"Alpha/Temp: asked 92°, still shows -°"},
			mcu:      1,
		},
		{
			name:   "damaged twice",
			hook:   func(n *atomic.Int32) func([]byte) []string { return damagedMCu(n, applyMCuLines) },
			damage: 2,
			result: ResultAppliedUnchecked,
			mcu:    2,
		},
		{
			name:   "damaged once, then good",
			hook:   func(n *atomic.Int32) func([]byte) []string { return damagedMCu(n, applyMCuLines) },
			damage: 1,
			result: ResultApplied,
			mcu:    2,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var n atomic.Int32
			s := applySim(t, sim.Config{MCuLines: tc.hook(&n)})
			e := startApply(t, s, nil)
			set := setGain
			if tc.set != nil {
				set = *tc.set
			}
			p := planApply(t, e.d, set)
			n.Store(tc.damage)
			if err := e.d.ConfirmApply(reqCtx(t), p.ID); err != nil {
				t.Fatal(err)
			}
			u0, _ := dumpsSent(s)
			got := waitApplyEnd(t, e.d)
			if got.State != ApplyClosed || got.Result != tc.result || !slices.Equal(got.Findings, tc.findings) {
				t.Errorf("state %q, result %q, findings %q; want closed, %q, %q", got.State, got.Result, got.Findings, tc.result, tc.findings)
			}
			if u, _ := dumpsSent(s); u-u0 != tc.mcu {
				t.Errorf("MCu sent %d times after the confirm, want %d", u-u0, tc.mcu)
			}
			if tc.result == ResultAppliedUnchecked && got.Message != "applied; the settings as the machine shows them were not checked" {
				t.Errorf("message %q", got.Message)
			}
		})
	}
}

func standbyLines(n int) [][]byte { return repeat(n, line('?', "???", 0, 0, 0, 0, 0, 0)) }

func TestApplyPower(t *testing.T) {
	t.Parallel()
	active := stream(idleLines(20)...)
	for _, tc := range []struct {
		name  string
		lines [][]byte
		sw    map[string][]fixture.Event
		tune  func(*tuning)
		step  string // "" for no power step
		sent  map[string]int
		power PowerState // after the apply
	}{
		{
			name:  "eco",
			lines: ecoLines(20),
			sw:    map[string][]fixture.Event{stopCmd: active, "MCe": stream(ecoLines(10)...)},
			step:  "power: back to eco",
			sent:  map[string]int{"MCe": 1, "MCE": 0, "MCa": 0},
			power: PowerEco,
		},
		{
			name:  "standby",
			lines: standbyLines(20),
			sw:    map[string][]fixture.Event{stopCmd: active, "MCE": stream(standbyLines(20)...)},
			step:  "power: back to standby",
			sent:  map[string]int{"MCe": 0, "MCE": 1, "MCa": 0},
			power: PowerStandby,
		},
		{
			name:  "active",
			lines: idleLines(20),
			sent:  map[string]int{"MCe": 0, "MCE": 0, "MCa": 0},
			power: PowerActive,
		},
		{
			name:  "switch not verified",
			lines: ecoLines(20),
			sw:    map[string][]fixture.Event{stopCmd: active},
			tune:  func(k *tuning) { k.verifyTimeout, k.verifyPoll = 300*time.Millisecond, 20*time.Millisecond },
			step:  "power: still active",
			sent:  map[string]int{"MCe": 1, "MCE": 0, "MCa": 0},
			power: PowerActive,
		},
		{
			name:  "cold",
			lines: coldLines(10),
			sw:    map[string][]fixture.Event{stopCmd: active},
			step:  "power: cold mode was lost",
			sent:  map[string]int{"MCe": 0, "MCE": 0, "MCa": 0},
			power: PowerActive,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := applySim(t, sim.Config{Stream: stream(tc.lines...), Switch: tc.sw})
			var tune []func(*tuning)
			if tc.tune != nil {
				tune = append(tune, tc.tune)
			}
			e := startApply(t, s, nil, tune...)
			got := confirmed(t, e.d, setGain)
			if got.State != ApplyClosed || got.Result != ResultApplied {
				t.Errorf("state %q, result %q, steps %q", got.State, got.Result, stepTexts(got))
			}
			var power []string
			for _, st := range stepTexts(got) {
				if strings.HasPrefix(st, "power:") {
					power = append(power, st)
				}
			}
			var want []string
			if tc.step != "" {
				want = []string{tc.step}
			}
			if !slices.Equal(power, want) {
				t.Errorf("power steps %q, want %q", power, want)
			}
			for cmd, n := range tc.sent {
				if c := count(s.Received(), cmd); c != n {
					t.Errorf("%s sent %d times, want %d", cmd, c, n)
				}
			}
			if p := e.d.Status().Power; p != tc.power {
				t.Errorf("power %q, want %q", p, tc.power)
			}
		})
	}
}

func TestApplyMachineNotBack(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	var (
		clk    atomic.Pointer[testClock]
		closed atomic.Bool
	)
	e := startApply(t, s, nil, func(k *tuning) {
		k.dial = func(ctx context.Context, addr string) (*leva.Conn, error) {
			if s.BootloaderConns() == 0 {
				return leva.Dial(ctx, addr)
			}
			// After the transfer port 23 stays closed; the first try
			// finds the limit run out.
			if closed.CompareAndSwap(false, true) {
				clk.Load().Advance(3*time.Minute + time.Second)
			}
			return nil, errors.New("test: port 23 stays closed")
		}
	})
	clk.Store(e.clk)
	got := confirmed(t, e.d, setGain)
	if got.State != ApplyOpen || got.Result != "the machine did not come back within 3 minutes" {
		t.Errorf("state %q, result %q", got.State, got.Result)
	}
	if !bytes.Equal(s.Image(), gain30()) {
		t.Error("the sim does not hold the new image")
	}
	_, rec := storedApply(t, e.st)
	if rec.State != "open" {
		t.Errorf("stored state %q", rec.State)
	}
}

// A stop during the transfer does not cut it: Run returns only after the
// bootloader session ended, and the record stays running. The sim holds
// block 5 until the test lets it go on, so the stop lands in the transfer
// whatever the clock.
func TestApplyShutdownDuringTransfer(t *testing.T) {
	t.Parallel()
	reached := make(chan struct{})
	gate := make(chan struct{})
	var reachedOnce, gateOnce sync.Once
	release := func() { gateOnce.Do(func() { close(gate) }) }
	defer release() // a failed test must not leave the sim stuck
	s := applySim(t, sim.Config{XmodemFault: func(block, try int) xmodem.Fault {
		if block == 5 && try == 1 {
			reachedOnce.Do(func() { close(reached) })
			<-gate // the sim stands still until the test lets the transfer go on
		}
		return xmodem.FaultNone
	}})
	e := startApply(t, s, nil, func(k *tuning) {
		// The gate, not the sender's timeout, holds the transfer: the
		// sender must not send block 5 again while it waits.
		k.restoreOpts.Sender = xmodem.Sender{AckTimeout: time.Hour}
	})
	p := planApply(t, e.d, setGain)
	if err := e.d.ConfirmApply(reqCtx(t), p.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-reached:
	case <-time.After(waitLong):
		t.Fatal("the transfer did not reach block 5")
	}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		e.stop()
	}()
	// The worker ends on the stop; Run then waits for the transfer.
	select {
	case <-e.d.workerDone:
	case <-time.After(waitLong):
		t.Fatal("the stop did not end the worker")
	}
	select {
	case <-stopped:
		t.Fatal("Run returned while the transfer was held")
	default:
	}
	release()
	<-stopped
	if !bytes.Equal(s.Image(), gain30()) {
		t.Error("the transfer was cut: the sim does not hold the whole new image")
	}
	stored, rec := storedApply(t, e.st)
	if rec.State != "running" || stored.State != ApplyRunning {
		t.Errorf("stored state %q, %q; want running", rec.State, stored.State)
	}
	if a, _ := e.d.Apply(); a.State != ApplyRunning {
		t.Errorf("Apply().State = %q", a.State)
	}
	if want := sentBlocks(gain30()); !slices.Contains(stepTexts(stored), want) {
		t.Errorf("stored steps %q lack %q", stepTexts(stored), want)
	}
}

// The record is stored before Apply() shows it: at every write the
// record in memory has not yet ended.
func TestApplyStoredBeforeShown(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	var (
		dp     atomic.Pointer[Daemon]
		mu     sync.Mutex
		writes []ApplyState
	)
	e := startApply(t, s, nil, func(k *tuning) {
		k.applyStoreWrite = func(ctx context.Context, write func(context.Context) error) error {
			if d := dp.Load(); d != nil {
				a, _ := d.Apply()
				mu.Lock()
				writes = append(writes, a.State)
				mu.Unlock()
			}
			return write(ctx)
		}
	})
	dp.Store(e.d)
	if got := confirmed(t, e.d, setGain); got.State != ApplyClosed {
		t.Fatalf("state %q", got.State)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(writes) < 2 {
		t.Fatalf("%d writes", len(writes))
	}
	for i, st := range writes {
		if st != ApplyPlanned && st != ApplyRunning {
			t.Errorf("write %d: memory already shows %q", i, st)
		}
	}
}

// While an apply runs, Release and Reclaim are refused, and so are the
// public machine calls.
func TestApplyRunningRefusals(t *testing.T) {
	t.Parallel()
	gate := make(chan struct{})
	entered := make(chan struct{})
	s := applySim(t, sim.Config{})
	e := startApply(t, s, nil, func(k *tuning) {
		k.restoreOpts.Banner = func(string, int) {
			close(entered)
			<-gate
		}
	})
	p := planApply(t, e.d, setGain)
	if err := e.d.ConfirmApply(reqCtx(t), p.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(waitLong):
		t.Fatal("the transfer did not start")
	}
	if _, err := e.d.Release(reqCtx(t), time.Now().Add(time.Hour)); !errors.Is(err, ErrApplyRunning) {
		t.Errorf("Release: %v", err)
	}
	if err := e.d.Reclaim(reqCtx(t)); !errors.Is(err, ErrApplyRunning) {
		t.Errorf("Reclaim: %v", err)
	}
	if _, err := e.d.DumpMCm(reqCtx(t)); !errors.Is(err, ErrApplyRunning) {
		t.Errorf("DumpMCm: %v", err)
	}
	if _, err := e.d.PlanApply(reqCtx(t), nil, false); !errors.Is(err, ErrApplyRunning) {
		t.Errorf("PlanApply: %v", err)
	}
	if err := e.d.ConfirmApply(reqCtx(t), p.ID); !errors.Is(err, ErrApplyRunning) {
		t.Errorf("ConfirmApply: %v", err)
	}
	if st := e.d.Status(); st.Apply == nil || st.Apply.State != ApplyRunning {
		t.Errorf("Status().Apply = %+v", st.Apply)
	}
	close(gate)
	if a := waitApplyEnd(t, e.d); a.Result != ResultApplied {
		t.Errorf("result %q", a.Result)
	}
}

// A session that the hold ends inside StartReports (MCr sent, no report
// yet) may leave the stream on: it claims no banner, and the apply sends
// nothing to the bootloader, although banners came before.
func TestApplyCancelInStartReports(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	var (
		dp    atomic.Pointer[Daemon]
		ready = make(chan struct{})
		held  = make(chan *sessionHandle, 1)
		once  sync.Once
	)
	e := runApplyDaemon(t, s, nil, func(k *tuning) {
		k.startReports = func(ctx context.Context, conn *leva.Conn) (<-chan []byte, error) {
			first := false
			once.Do(func() { first = true })
			if !first {
				return conn.StartReports(ctx)
			}
			<-ready
			if _, err := conn.StartReports(ctx); err != nil { // MCr goes out
				t.Errorf("StartReports: %v", err)
			}
			held <- dp.Load().hold() // cancels ctx with errApplying
			return nil, ctx.Err()
		}
	})
	dp.Store(e.d)
	close(ready)
	h := <-held
	if h == nil {
		t.Fatal("no session was up")
	}
	<-h.done
	if h.banner == nil || *h.banner {
		t.Fatalf("banner %v, want false", h.banner)
	}
	// StartReports returns once MCr is written; the sim reads it on its
	// own goroutine.
	waitFor(t, "the sim to read MCr", func() bool { return count(s.Received(), "MCr") > 0 })
	if n := count(s.Received(), "MCr"); n != 1 {
		t.Fatalf("MCr sent %d times, want 1", n)
	}

	img := applyImage()
	rec := &applyEntry{Apply: Apply{ID: "test", State: ApplyRunning, Action: "apply", Firmware: "3.2"}, old: img, img: gain30()}
	e.d.ap.mu.Lock()
	e.d.ap.rec = rec
	e.d.ap.mu.Unlock()
	e.d.startRun(&applyRun{e: rec, img: rec.img, prior: img, h: h, l: applyLayout})
	got := waitApplyEnd(t, e.d)
	if got.State != ApplyClosed || got.Result != ResultNotApplied || got.Message != "not applied: nothing was sent (the machine did not go idle)" {
		t.Errorf("state %q, result %q, message %q", got.State, got.Result, got.Message)
	}
	noTransfer(t, s)
}

// A failed record write is tried once more; if that fails too, the
// message says so, in Apply() and in the status.
func TestApplyStoreWriteFails(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		fail    func(call int) bool // call 1 is the confirm's write
		result  string
		message string
		stored  string // the state in the store at the end
		boot    int    // bootloader connections
		writes  int64  // store writes; 0: the confirm's, then two per step
	}{
		{
			// The step before the transfer is not stored: nothing is
			// sent, and the store keeps "running" without that step,
			// which the start-up reads as "nothing was sent".
			name:    "every write after the confirm",
			fail:    func(call int) bool { return call > 1 },
			result:  ResultNotApplied,
			message: "not applied: nothing was sent (the record could not be saved before the transfer); the record could not be saved",
			stored:  "running",
			writes:  5, // the confirm's, two for the dropped step, two for the end
		},
		{
			name:    "the step before the transfer",
			fail:    func(call int) bool { return call == 2 || call == 3 },
			result:  ResultNotApplied,
			message: "not applied: nothing was sent (the record could not be saved before the transfer)",
			stored:  "closed",
			writes:  4, // the confirm's, two for the step, one for the end
		},
		{
			name:    "the first try of each",
			fail:    func(call int) bool { return call > 1 && call%2 == 0 },
			result:  ResultApplied,
			message: "applied and verified",
			stored:  "closed",
			boot:    1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := applySim(t, sim.Config{})
			var calls atomic.Int64
			e := startApply(t, s, nil, func(k *tuning) {
				k.applyStoreWrite = func(ctx context.Context, write func(context.Context) error) error {
					if tc.fail(int(calls.Add(1))) {
						return errors.New("disk full")
					}
					return write(ctx)
				}
			})
			got := confirmed(t, e.d, setGain)
			if got.State != ApplyClosed || got.Result != tc.result || got.Message != tc.message {
				t.Errorf("state %q, result %q, message %q; want closed, %q, %q", got.State, got.Result, got.Message, tc.result, tc.message)
			}
			if st := e.d.Status(); st.Apply == nil || st.Apply.Message != tc.message {
				t.Errorf("Status().Apply = %+v, want message %q", st.Apply, tc.message)
			}
			want := tc.writes
			if want == 0 {
				want = int64(1 + 2*len(got.Steps))
			}
			if n := calls.Load(); n != want {
				t.Errorf("%d writes, want %d", n, want)
			}
			if n := s.BootloaderConns(); n != tc.boot {
				t.Errorf("bootloader connections %d, want %d", n, tc.boot)
			}
			// A step whose write failed before the transfer did not happen.
			if tc.boot == 0 && slices.Contains(stepTexts(got), stepEntering) {
				t.Errorf("steps %q hold %q", stepTexts(got), stepEntering)
			}
			if _, rec := storedApply(t, e.st); rec.State != tc.stored {
				t.Errorf("stored state %q, want %q", rec.State, tc.stored)
			}
		})
	}
}

// A confirm whose newest MCm is not whole was not started; it reads so.
func TestApplyConfirmShortMCm(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{MCmImage: func(img []byte) []byte { return img[:2048] }})
	e := startApply(t, s, nil)
	p := planApply(t, e.d, setGain)
	s.SetImage(applyImage()) // MCm answers through MCmImage from here
	err := e.d.ConfirmApply(reqCtx(t), p.ID)
	if !errors.Is(err, ErrApplyNotStarted) || errors.Is(err, ErrApplyInvalid) ||
		err.Error() != "daemon: the apply was not started: the MCm dump holds 2048 bytes, want 4096; nothing was sent" {
		t.Errorf("error %v", err)
	}
	if n := s.BootloaderConns(); n != 0 {
		t.Errorf("bootloader connections %d", n)
	}
}

// A confirm whose edit fails was not started; the error gives the edit's
// own reason, without the plan's wording.
func TestApplyConfirmEditFails(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	var confirming atomic.Bool
	noGain := applyLayout
	noGain.Entries = slices.DeleteFunc(slices.Clone(applyLayout.Entries), func(e backup.Entry) bool { return e.Name == "gain" })
	e := startApply(t, s, nil, func(k *tuning) {
		k.layoutFor = func(fw string) (backup.Layout, bool) {
			if confirming.Load() {
				return noGain, fw == "3.2"
			}
			return applyLayout, fw == "3.2"
		}
	})
	p := planApply(t, e.d, setGain)
	confirming.Store(true)
	err := e.d.ConfirmApply(reqCtx(t), p.ID)
	want := `daemon: the apply was not started: no EEPROM entry for the path "Alpha/Gain"; nothing was sent`
	if !errors.Is(err, ErrApplyNotStarted) || err.Error() != want {
		t.Errorf("error %v, want %q", err, want)
	}
	if n := s.BootloaderConns(); n != 0 {
		t.Errorf("bootloader connections %d", n)
	}
}

// The limit of the wait for the machine, for people.
func TestWaitText(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		d    time.Duration
		want string
	}{
		{3 * time.Minute, "3 minutes"},
		{time.Minute, "1 minute"},
		{90 * time.Second, "90 seconds"},
		{time.Second, "1 second"},
		{1500 * time.Millisecond, "2 seconds"},
		{300 * time.Millisecond, "1 second"},
	} {
		if got := waitText(tc.d); got != tc.want {
			t.Errorf("waitText(%v) = %q, want %q", tc.d, got, tc.want)
		}
	}
}

// The confirm's wording of a dump that failed on every try.
func TestConfirmDumpErrText(t *testing.T) {
	t.Parallel()
	err := notStartedErr(&dumpError{text: "the MCm dump is damaged: MCm line 3: bad", damaged: true})
	if want := "daemon: the apply was not started: the MCm dump is damaged: MCm line 3: bad; nothing was sent"; err.Error() != want {
		t.Errorf("%q, want %q", err, want)
	}
	if pe := planDumpErr(&dumpError{text: "the MCu dump is damaged: x", damaged: true}); !errors.Is(pe, ErrApplyInvalid) ||
		pe.Error() != "daemon: the plan cannot be made: the MCu dump is damaged: x" {
		t.Errorf("plan: %v", pe)
	}
}

// A refusal after the last block says that all blocks were sent; earlier
// refusals and cuts stay "partly written". A refusal advises the rollback.
func TestPartialReason(t *testing.T) {
	refused := func(acked int) error {
		return &xmodem.TransferError{Blocks: 91, Acked: acked, Err: xmodem.ErrCancelled}
	}
	for _, tc := range []struct {
		err            error
		reason, advice string
	}{
		{refused(91), "the bootloader refused the image at its end: all 91 blocks were sent, and the image may be stored whole", "rollback"},
		{refused(40), "partly written: the bootloader refused the image after block 40 of 91", "rollback"},
		{refused(0), "partly written: the bootloader refused the image before the first block was acknowledged", "rollback"},
		{&xmodem.TransferError{Blocks: 91, Acked: 91, Err: errors.New("timeout")}, "the end of the transfer was not acknowledged: all 91 blocks were sent, and the image may be stored whole", ""},
		{&xmodem.TransferError{Blocks: 91, Acked: 90, Err: errors.New("timeout")}, "partly written: the transfer was cut after block 90 of 91", ""},
		{errors.New("eof"), "partly written: the transfer was cut (eof)", ""},
	} {
		reason, advice := partial(tc.err)
		if reason != tc.reason || advice != tc.advice {
			t.Errorf("%v: %q, %q; want %q, %q", tc.err, reason, advice, tc.reason, tc.advice)
		}
	}
}
