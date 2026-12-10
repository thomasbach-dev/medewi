package main

import (
	"bufio"
	"bytes"
	"math"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/backup/backuptest"
	"github.com/thomasbach-dev/medewi/leva"
	"github.com/thomasbach-dev/medewi/leva/levatest"
)

// leva's timings for a plain command; capture --commands must leave them
// as they are.
const (
	levaFirstLine = 2 * time.Second
	levaIdleGap   = 300 * time.Millisecond
)

// dumpMachine is a fake machine for one capture --commands run, played by
// the test itself, with the capture's connection on a fake clock: the
// test sees every wait of the capture with its duration, sends each reply
// line once the capture waits for it, and lets time pass by hand.
type dumpMachine struct {
	t    *testing.T
	ev   *levatest.Timers
	conn net.Conn
	// lines are the command lines received; closed when the capture has
	// hung up.
	lines chan string
	exit  chan int
	errb  bytes.Buffer // the capture's stderr; read it after exit only

	// The timer the capture waits on, and what it is set to.
	timer *levatest.Timer
	armed time.Duration

	mu       sync.Mutex
	replying bool
	got      []string // command lines received, in order
	collided []string // commands received while a reply was still being sent
}

// startDumpCapture starts capture --commands into dir against a new
// dumpMachine and plays the machine up to the point where the capture
// takes it for ready: one banner, then the settle time.
func startDumpCapture(t *testing.T, dir string) *dumpMachine {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	m := &dumpMachine{t: t, ev: levatest.NewTimers(), lines: make(chan string, 16), exit: make(chan int, 1)}
	oldOpts, oldGap := dialOpts, dumpIdleGap
	dialOpts = []leva.Option{leva.WithTimers(m.ev.New)}
	dumpIdleGap = leva.DumpIdleGap // the real one: the clock is fake
	go func() {
		var out bytes.Buffer
		m.exit <- run([]string{"capture", "--commands", "--addr", ln.Addr().String(), "--out", dir}, strings.NewReader(""), &out, &m.errb)
	}()
	_ = ln.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second)) // only a broken capture reaches it
	m.conn, err = ln.Accept()
	_ = ln.Close()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = m.conn.Close()
		<-m.exit // the capture has ended: nothing reads the variables any more
		m.exit <- 0
		dialOpts, dumpIdleGap = oldOpts, oldGap
	})
	go func() {
		defer close(m.lines)
		sc := bufio.NewScanner(m.conn)
		for sc.Scan() {
			l := strings.TrimRight(sc.Text(), "\r")
			m.mu.Lock()
			m.got = append(m.got, l)
			if m.replying {
				m.collided = append(m.collided, l)
			}
			m.mu.Unlock()
			m.lines <- l
		}
	}()
	m.write("$id: leva! 3.2")
	m.event(false, bannerSettle) // the first banner was seen
	m.silence(math.MaxInt64)     // no second banner: the settle time passes
	return m
}

func (m *dumpMachine) write(line string) {
	m.t.Helper()
	if _, err := m.conn.Write([]byte(line + "\r\n")); err != nil {
		m.t.Fatalf("machine write: %v", err)
	}
}

// event takes the capture's next timer event, which must be a start (reset
// false) or a reset with duration d.
func (m *dumpMachine) event(reset bool, d time.Duration) {
	m.t.Helper()
	e := m.ev.Next(m.t)
	if e.Reset != reset || e.D != d {
		m.t.Fatalf("timer event: reset %v, %v; want reset %v, %v", e.Reset, e.D, reset, d)
	}
	m.timer, m.armed = e.Timer, e.D
}

// silence lets d pass without a line from the machine: the capture's
// timer runs out if it is set to d or less.
func (m *dumpMachine) silence(d time.Duration) {
	if m.armed <= d {
		m.timer.Fire()
	}
}

// command waits for the capture's next command, which must be want, and
// for its wait for the reply's first line, which must be first long.
func (m *dumpMachine) command(want string, first time.Duration) {
	m.t.Helper()
	l, ok := <-m.lines
	if !ok {
		m.t.Fatalf("the capture hung up; want %s next", want)
	}
	if l != want {
		m.t.Fatalf("command %q, want %s", l, want)
	}
	m.event(false, first)
}

// send sends reply lines, each one once the capture waits for it; every
// line must restart the capture's wait with gap.
func (m *dumpMachine) send(gap time.Duration, lines ...string) {
	m.t.Helper()
	for _, l := range lines {
		m.write(l)
		m.event(true, gap)
	}
}

// reply answers a plain command with one line and then stays silent.
func (m *dumpMachine) reply(cmd, line string) {
	m.t.Helper()
	m.command(cmd, levaFirstLine)
	m.send(levaIdleGap, line)
	m.silence(math.MaxInt64)
}

// dump answers MCu or MCm with lines and then stays silent.
func (m *dumpMachine) dump(cmd string, lines []string) {
	m.t.Helper()
	m.command(cmd, leva.DumpFirstLine)
	m.send(leva.DumpIdleGap, lines...)
	m.silence(math.MaxInt64)
}

// setReplying marks the time in which a reply is under way.
func (m *dumpMachine) setReplying(on bool) {
	m.mu.Lock()
	m.replying = on
	m.mu.Unlock()
}

// finish waits for the capture to end and returns its exit code, its
// stderr and what the machine received.
func (m *dumpMachine) finish() (code int, stderr string, got, collided []string) {
	code = <-m.exit
	m.exit <- code // for the cleanup
	for range m.lines {
		// The capture has hung up when this ends: got is complete.
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return code, m.errb.String(), slices.Clone(m.got), slices.Clone(m.collided)
}

// The MCu reply stops after half its lines for 700 ms, as the real dump
// did on 2026-11-21 (524 ms after ~560 lines): longer than leva's default
// idle gap, shorter than the dump idle gap. The capture must wait for the
// rest and send nothing meanwhile.
func TestCaptureWaitsForPausingMCuDump(t *testing.T) {
	old := cmdWait
	cmdWait = 10 * time.Millisecond
	t.Cleanup(func() { cmdWait = old })
	const pause = 700 * time.Millisecond
	if pause <= levaIdleGap || pause >= leva.DumpIdleGap {
		t.Fatalf("pause %v is not between the idle gaps", pause)
	}
	mcu := backuptest.ValidMCu()
	half := len(mcu) / 2

	m := startDumpCapture(t, t.TempDir())
	m.reply("MCh", "MCh reply")
	m.reply("MC?", "XML=synthetic")
	m.command("MCu", leva.DumpFirstLine)
	m.setReplying(true)
	m.send(leva.DumpIdleGap, mcu[:half]...)
	m.silence(pause) // a wait with the default idle gap would end here
	m.send(leva.DumpIdleGap, mcu[half:]...)
	m.setReplying(false)
	m.silence(math.MaxInt64)
	m.dump("MCm", backuptest.ValidMCm())
	m.reply("MCb", "MCb reply")
	m.reply("MCf", "MCf reply")

	code, stderr, got, collided := m.finish()
	if len(collided) > 0 {
		t.Errorf("sent %q while the MCu dump was still running", collided)
	}
	if code != 0 {
		t.Fatalf("exit %d, stderr %s", code, stderr)
	}
	if want := safeCommands; !slices.Equal(got, want) {
		t.Errorf("commands = %q, want %q", got, want)
	}
}

func TestCaptureStopsAfterIncompleteDump(t *testing.T) {
	old := cmdWait
	cmdWait = 10 * time.Millisecond
	t.Cleanup(func() { cmdWait = old })
	mcu, mcm := backuptest.ValidMCu(), backuptest.ValidMCm()
	for name, tc := range map[string]struct {
		mcu, mcm []string
		want     []string // commands the machine must receive, in order
	}{
		"MCu without Cancel":   {mcu[:len(mcu)-1], mcm, []string{"MCh", "MC?", "MCu"}},
		"MCm without EOF":      {mcu, mcm[:len(mcm)-1], []string{"MCh", "MC?", "MCu", "MCm"}},
		"MCm missing a record": {mcu, []string{mcm[1], mcm[2]}, []string{"MCh", "MC?", "MCu", "MCm"}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			m := startDumpCapture(t, dir)
			m.reply("MCh", "MCh reply")
			m.reply("MC?", "XML=synthetic")
			m.dump("MCu", tc.mcu)
			last := tc.want[len(tc.want)-1]
			if last == "MCm" {
				m.dump("MCm", tc.mcm)
			}
			code, stderr, got, _ := m.finish()
			if code != 1 {
				t.Fatalf("exit %d, want 1; stderr %s", code, stderr)
			}
			if !strings.Contains(stderr, last+": incomplete dump") {
				t.Errorf("stderr %q does not name the incomplete %s dump", stderr, last)
			}
			// The partial log is kept, under its partial name.
			if _, err := os.Stat(filepath.Join(dir, "log.partial.jsonl")); err != nil {
				t.Error(err)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("commands = %q, want %q (nothing after the incomplete dump)", got, tc.want)
			}
		})
	}
}
