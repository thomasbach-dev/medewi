package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/bootloader"
	"github.com/thomasbach-dev/medewi/leva"
	"github.com/thomasbach-dev/medewi/xmodem"
)

// Rule: levarestore writes nothing to the bootloader connection itself.
// Every byte to it comes from bootloader.Restore (decision 0009). On
// port 23 the only command sent is MCm, for the read-back.

// sessionLimit is the deadline of the bootloader session.
const sessionLimit = 5 * time.Minute

// readySettle is WaitReady's settle time; source: defaultSettle in
// daemon/daemon.go, the value medewid uses on the same port.
const readySettle = 1500 * time.Millisecond

var (
	// retryPause is the pause between two tries of the read-back.
	retryPause = 2 * time.Second
	// senderLimits are the XMODEM sender's limits; zero fields get the
	// bootloader client's defaults. Tests shorten them.
	senderLimits xmodem.Sender
)

// restoreSession runs the bootloader session and, after an image was
// sent, the read-back. It returns the exit code.
func restoreSession(ctx context.Context, e env, j job) int {
	wl := &wireLog{w: j.wire}
	code := sendImage(ctx, e, j, wl)
	if err := wl.failed(); err != nil {
		warn(e.stderr, "--wire-log: %v: the log stops there", err)
	}
	return code
}

// sendImage runs the bootloader session and reports its outcome; for
// Sent it goes on with the read-back.
func sendImage(ctx context.Context, e env, j job, wl *wireLog) int {
	dialBoot := e.dialBootloader
	if dialBoot == nil {
		dialBoot = bootloader.Dial
	}
	sctx, cancel := context.WithTimeout(ctx, sessionLimit)
	defer cancel()
	c, err := dialBoot(sctx, j.bootloader)
	if err != nil {
		return fail(e.stderr, 1, "bootloader %s: %v: nothing was sent", j.bootloader, err)
	}
	blocks := (len(bootloader.Text(j.img)) + xmodem.BlockSize - 1) / xmodem.BlockSize
	var seen string // the banner's firmware version
	out, err := bootloader.Restore(sctx, c, j.img, bootloader.Options{
		Wire:     wl.chunk,
		Sender:   senderLimits,
		Firmware: j.firmware,
		Banner: func(line string) {
			seen = leva.FirmwareVersion(line)
			if seen != j.firmware {
				return // Restore stops before the first byte
			}
			_, _ = fmt.Fprintf(e.stdout, "banner seen (firmware %s), entering the bootloader\n", seen)
			_, _ = fmt.Fprintf(e.stdout, "will send %d blocks\n", blocks)
		},
	})
	cancel()
	why := cause(ctx, err)
	switch out {
	case bootloader.NotStarted:
		switch {
		case errors.Is(err, bootloader.ErrBusy):
			why = "Another client holds the machine: release medewid (medewictl release) and close other apps, then run this again."
		case errors.Is(err, bootloader.ErrFirmware):
			why = fmt.Sprintf("The machine runs firmware %s, the image is for firmware %s.", orUnknown(seen), j.firmware)
		}
		return fail(e.stderr, 1, "not started: nothing was sent. %s", why)
	case bootloader.ResetOnly:
		warn(e.stderr, "%s", why)
		code := fail(e.stderr, 1, "reset only: the controller was reset, nothing was written. You can run this again (it asks for the yes again).")
		rerunLine(e.stderr, j)
		return code
	case bootloader.Partial:
		warn(e.stderr, "%s", why)
		code := fail(e.stderr, 1, "partly written: the image may be stored in part. Run the same command again now (it asks for the yes again). Do not reclaim, and do not change settings by hand. See docs/runbooks/eeprom-restore.md, \"The transfer fails\".")
		rerunLine(e.stderr, j)
		return code
	case bootloader.Sent:
		_, _ = fmt.Fprintln(e.stdout, "sent")
		return readBack(ctx, e, j)
	}
	return fail(e.stderr, 1, "unknown outcome %v: %s", out, why)
}

// cause words the error of a session: an interrupt and the session's
// deadline in plain words, any other error as it is.
func cause(ctx context.Context, err error) string {
	switch {
	case ctx.Err() != nil:
		return "interrupted"
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Sprintf("the session took more than %v", sessionLimit)
	case err == nil:
		return ""
	}
	return err.Error()
}

func orUnknown(v string) string {
	if v == "" {
		return "unknown"
	}
	return v
}

// readBack reads the image back with MCm on port 23 until it gets a whole
// one or j.timeout is over, and compares it with the image sent. It runs
// on its own context: the session's has ended, but ctx still ends on
// Ctrl-C.
func readBack(ctx context.Context, e env, j job) int {
	if ctx.Err() != nil {
		return unverified(e.stderr, "interrupted")
	}
	rctx, cancel := context.WithTimeout(ctx, j.timeout)
	defer cancel()
	r := readBacker{e: e, j: j}
	var last error
	for {
		img, err := r.try(rctx)
		if err == nil {
			return compare(e, j, img)
		}
		if rctx.Err() == nil || last == nil {
			last = err // keep the cause of a try that the limit did not cut
		}
		select {
		case <-rctx.Done():
		case <-time.After(retryPause):
			continue
		}
		if ctx.Err() != nil {
			return unverified(e.stderr, "interrupted")
		}
		return unverified(e.stderr, fmt.Sprintf("no good read-back within %v (last try: %v)", j.timeout, last))
	}
}

func unverified(stderr io.Writer, reason string) int {
	return fail(stderr, 1, "sent, but not verified: %s. If the machine is back (display on, banner on port 23): medewictl reclaim, then medewictl backup and levabak diff against the image. "+
		"If it is not back: docs/runbooks/eeprom-restore.md, \"The controller does not come back after closing\".", reason)
}

// readBacker takes one MCm dump per try.
type readBacker struct {
	e     env
	j     job
	ready bool // the progress line was printed
}

// try dials port 23, waits for the firmware's banners, takes an MCm dump
// and closes the connection. It returns the image of a whole dump.
func (r *readBacker) try(ctx context.Context) ([]byte, error) {
	dial := r.e.dialMachine
	if dial == nil {
		dial = func(ctx context.Context, addr string) (*leva.Conn, error) { return leva.Dial(ctx, addr) }
	}
	conn, err := dial(ctx, r.j.machine)
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", r.j.machine, err)
	}
	defer func() { _ = conn.Close() }()
	if err := leva.WaitReady(ctx, conn, readySettle); err != nil {
		return nil, fmt.Errorf("no banner on %s: %w", r.j.machine, err)
	}
	if !r.ready {
		r.ready = true
		_, _ = fmt.Fprintln(r.e.stdout, "firmware is back, reading MCm")
	}
	lines, err := conn.CommandOpts(ctx, "MCm", leva.DumpFirstLine, leva.DumpIdleGap)
	if err != nil {
		return nil, fmt.Errorf("MCm: %w", err)
	}
	m := backup.ParseMCm(lines)
	if len(m.Problems) > 0 {
		return nil, fmt.Errorf("MCm dump damaged: %s", m.Problems[0].Text)
	}
	if len(m.Image) != imageSize {
		return nil, fmt.Errorf("MCm dump has %d bytes, want %d", len(m.Image), imageSize)
	}
	return m.Image, nil
}

// compare reports the read-back: exit 0 when it is identical to the image
// sent, else 1 with the differing EEPROM rows, each named, and a verdict:
// only counters of the state block differ, or more.
func compare(e env, j job, got []byte) int {
	if bytes.Equal(got, j.img) {
		_, _ = fmt.Fprintln(e.stdout, "read-back: identical to the image sent")
		return 0
	}
	sent := &backup.Backup{MCm: &backup.MCm{Image: j.img}}
	read := &backup.Backup{MCm: &backup.MCm{Image: got}}
	l, haveLayout := backup.LayoutFor(j.firmware)
	if !haveLayout {
		l = backup.Layout{}
	}
	warn(e.stderr, "read-back: differs from the image sent")
	counters := true
	for _, c := range backup.Diff(sent, read, l, haveLayout) {
		if c.Section != "eeprom" {
			continue
		}
		label, counter := rowLabel(c, l, j.img, got)
		counters = counters && counter
		_, _ = fmt.Fprintf(e.stderr, "  %s  %s  sent %s, read %s\n", c.Key, label, c.A, c.B)
	}
	if !counters {
		return fail(e.stderr, 1, "More than counters differ: run the same command again (it asks for the yes again). "+
			"If it differs again: docs/runbooks/eeprom-restore.md, \"By hand (fallback)\".")
	}
	warn(e.stderr, "Only counters differ. The settings are as sent; the machine counted between the restore and the read-back.")
	return fail(e.stderr, 1, "Exit code 1 because the read-back is not identical.")
}

// rowLabel names what a row of backup.Diff's EEPROM rows is, and says
// whether it is a counter of the state block. The rows of the block's
// entries carry the read image's offsets; Diff names them only when both
// images hold the block.
func rowLabel(c backup.Change, l backup.Layout, sent, read []byte) (label string, counter bool) {
	off, err := strconv.ParseInt(c.Key, 0, 0)
	if err != nil {
		return c.Note, false
	}
	_, inSent := l.State.Find(sent)
	base, inRead := l.State.Find(read)
	switch {
	case c.Note == "state block moved":
		return "(the state block moved)", false
	case strings.HasPrefix(c.Note, "in the state block"):
		return "(no known entry) " + c.Note, false
	case c.Note == "" && inSent && inRead && int(off) >= base && int(off) < base+l.State.Size:
		return "(no known entry) in the state block", false
	case c.Note == "":
		return "(no known entry)", false
	}
	if inSent && inRead {
		if _, counter, ok := l.StateEntry(read, int(off)); ok {
			if counter {
				return c.Note + "; a counter in the state block", true
			}
			return c.Note + "; a setpoint in the state block", false
		}
	}
	return c.Note, false
}

// wireLog writes the chunks of the bootloader session to w, one line
// each. After the first write error it writes nothing more, so the
// session goes on; failed returns that error.
type wireLog struct {
	w   io.Writer // nil: no log
	mu  sync.Mutex
	err error
}

// chunk is bootloader.Options.Wire. The line is made inside the call,
// so p is copied before Restore reuses it.
func (l *wireLog) chunk(sent bool, p []byte) {
	if l.w == nil {
		return
	}
	dir := "<"
	if sent {
		dir = ">"
	}
	line := time.Now().Format("2006-01-02T15:04:05.000000000Z07:00") + " " + dir + " " + hex.EncodeToString(p) + "\n"
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		return
	}
	if _, err := io.WriteString(l.w, line); err != nil {
		l.err = err
	}
}

func (l *wireLog) failed() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.err
}

// rerunLine prints the command as it was given (without --yes: a rerun
// asks again), each argument quoted where a shell needs it. The wire log
// exists after this run and the tool refuses an existing one, so the
// line names a fresh file.
func rerunLine(w io.Writer, j job) {
	parts := []string{"levarestore"}
	renamed := false
	for i := 0; i < len(j.args); i++ {
		a := j.args[i]
		switch {
		case a == "--wire-log" && i+1 < len(j.args):
			i++
			parts = append(parts, shellQuote(a), shellQuote(freshName(j.args[i])))
			renamed = true
		case strings.HasPrefix(a, "--wire-log="):
			parts = append(parts, shellQuote("--wire-log="+freshName(strings.TrimPrefix(a, "--wire-log="))))
			renamed = true
		default:
			parts = append(parts, shellQuote(a))
		}
	}
	_, _ = fmt.Fprintf(w, "  %s\n", strings.Join(parts, " "))
	if renamed {
		_, _ = fmt.Fprintln(w, "  (a new --wire-log name: the first file holds this run's log)")
	}
}

// freshName appends -2 to path, then -3, ... until no such file exists.
// A path that already ends in -N counts up from N+1 instead.
func freshName(path string) string {
	base, n := path, 2
	if i := strings.LastIndex(path, "-"); i >= 0 {
		if v, err := strconv.Atoi(path[i+1:]); err == nil && v >= 0 {
			base, n = path[:i], v+1
		}
	}
	for {
		name := base + "-" + strconv.Itoa(n)
		if _, err := os.Lstat(name); err != nil {
			return name
		}
		n++
	}
}

// shellQuote leaves plain arguments as they are and puts anything else
// in single quotes.
func shellQuote(a string) string {
	plain := a != "" && a[0] != '=' // zsh expands a leading =
	for _, r := range a {
		letter := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
		if !letter && !strings.ContainsRune("-_./:=@%+,", r) {
			plain = false
		}
	}
	if plain {
		return a
	}
	return "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
}
