package leva

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

const testGap = 30 * time.Millisecond

// fakeServer is the machine side of a net.Pipe. It records everything the
// client sends and lets tests write arbitrary byte chunks.
type fakeServer struct {
	nc net.Conn
}

func newPair(t *testing.T, opts ...Option) (*Conn, *fakeServer) {
	t.Helper()
	cl, sv := net.Pipe()
	c := NewConn(cl, append([]Option{WithIdleGap(testGap)}, opts...)...)
	t.Cleanup(func() {
		_ = c.Close()
		_ = sv.Close()
	})
	return c, &fakeServer{nc: sv}
}

// readLine reads up to and including the next LF from the client.
func (s *fakeServer) readLine(t *testing.T) string {
	t.Helper()
	var out []byte
	b := make([]byte, 1)
	_ = s.nc.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		if _, err := s.nc.Read(b); err != nil {
			t.Fatalf("server read: %v (got %q)", err, out)
		}
		out = append(out, b[0])
		if b[0] == '\n' {
			return string(out)
		}
	}
}

func (s *fakeServer) write(t *testing.T, p string) {
	t.Helper()
	_ = s.nc.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if _, err := s.nc.Write([]byte(p)); err != nil {
		t.Fatalf("server write: %v", err)
	}
}

// reply is what a Command returned.
type reply struct {
	lines []string
	err   error
}

// goCommand runs c.Command (or, with a gap, CommandOpts) and returns its
// result on a channel, so the test can play the machine and the clock
// meanwhile.
func goCommand(ctx context.Context, c *Conn, cmd string, opts ...time.Duration) <-chan reply {
	done := make(chan reply, 1)
	go func() {
		var r reply
		if len(opts) == 2 {
			r.lines, r.err = c.CommandOpts(ctx, cmd, opts[0], opts[1])
		} else {
			r.lines, r.err = c.Command(ctx, cmd)
		}
		done <- r
	}()
	return done
}

// stillWaiting fails if the command has returned.
func stillWaiting(t *testing.T, done <-chan reply) {
	t.Helper()
	select {
	case r := <-done:
		t.Fatalf("Command returned early: %q, %v", r.lines, r.err)
	default:
	}
}

func recvReport(t *testing.T, ch <-chan []byte) []byte {
	t.Helper()
	select {
	case r, ok := <-ch:
		if !ok {
			t.Fatal("reports channel closed")
		}
		return r
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for report")
		return nil
	}
}

func TestDialRefuses2323(t *testing.T) {
	// If the guard were missing, a listener on 2323 would receive a
	// connection; try to bind one so the test can prove nothing connects.
	var accepted chan struct{}
	if ln, err := net.Listen("tcp", "127.0.0.1:2323"); err == nil {
		accepted = make(chan struct{}, 1)
		defer func() { _ = ln.Close() }()
		go func() {
			if c, err := ln.Accept(); err == nil {
				accepted <- struct{}{}
				_ = c.Close()
			}
		}()
	}

	t.Setenv("MEDEWI_MACHINE_ADDR", "127.0.0.1:2323")
	for _, addr := range []string{
		"host:2323",
		"127.0.0.1:2323",
		"[::1]:2323",
		"rancilio:02323",
		os.Getenv("MEDEWI_MACHINE_ADDR"),
	} {
		c, err := Dial(context.Background(), addr)
		if !errors.Is(err, ErrBootloaderPort) {
			t.Errorf("Dial(%q) err = %v, want ErrBootloaderPort", addr, err)
		}
		if c != nil {
			t.Errorf("Dial(%q) returned a conn", addr)
		}
	}
	if accepted != nil {
		select {
		case <-accepted:
			t.Fatal("a connection attempt reached port 2323")
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func TestDialRejectsBadAddr(t *testing.T) {
	if _, err := Dial(context.Background(), "no-port"); err == nil {
		t.Fatal("want error for address without port")
	}
}

func TestDialConnects(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		_, _ = c.Write([]byte("$id: leva!\r\n"))
		_ = c.Close()
	}()
	c, err := Dial(context.Background(), ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	<-c.done
	if got := c.ID(); got != "$id: leva!" {
		t.Errorf("ID = %q", got)
	}
}

func TestCommandCollectsResponse(t *testing.T) {
	c, s := newPair(t)
	go func() {
		if got := s.readLine(t); got != "MCh\r\n" {
			t.Errorf("tx = %q, want %q", got, "MCh\r\n")
		}
		s.write(t, "first\r\nsecond\r\n")
	}()
	got, err := c.Command(context.Background(), "MCh")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"first", "second"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestCommandContextCancel(t *testing.T) {
	c, s, ev := newFakePair(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := goCommand(ctx, c, "MCh")
	s.readLine(t)
	expect(t, ev.Next(t), false, defaultFirstLine)
	s.write(t, "partial\r\n")
	expect(t, ev.Next(t), true, testGap) // the reply is under way
	cancel()
	if r := <-done; !errors.Is(r.err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", r.err)
	}
}

func TestDemuxInterleaved(t *testing.T) {
	c, s := newPair(t)
	go func() {
		s.readLine(t) // MCr
	}()
	reports, err := c.StartReports(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		s.readLine(t) // MCh
		s.write(t, "line1\r\n{r1}\r\nline2\r\n$id: leva!\r\n{r2}\r\nline3\r\n")
	}()
	got, err := c.Command(context.Background(), "MCh")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"line1", "line2", "line3"}; !reflect.DeepEqual(got, want) {
		t.Errorf("command lines = %q, want %q", got, want)
	}
	for _, want := range []string{"{r1}", "{r2}"} {
		if r := recvReport(t, reports); string(r) != want {
			t.Errorf("report = %q, want %q", r, want)
		}
	}
	if id := c.ID(); id != "$id: leva!" {
		t.Errorf("ID = %q", id)
	}
	select {
	case r := <-reports:
		t.Errorf("unexpected extra report %q", r)
	default:
	}
}

func TestReportsBinarySafe(t *testing.T) {
	c, s := newPair(t)
	go func() { s.readLine(t) }()
	reports, err := c.StartReports(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	raw := "{1.5;\x00;\xdf;\xe4;x}"
	s.write(t, raw+"\r\n")
	if r := recvReport(t, reports); !bytes.Equal(r, []byte(raw)) {
		t.Errorf("report = %q, want %q", r, raw)
	}
}

func TestSplitCRLFAcrossReads(t *testing.T) {
	c, s := newPair(t)
	go func() { s.readLine(t) }()
	reports, err := c.StartReports(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, chunk := range []string{"{a", "b}\r", "\n{c}", "\r", "\n"} {
		s.write(t, chunk)
		time.Sleep(5 * time.Millisecond)
	}
	for _, want := range []string{"{ab}", "{c}"} {
		if r := recvReport(t, reports); string(r) != want {
			t.Errorf("report = %q, want %q", r, want)
		}
	}
}

func TestOversizedLineDropped(t *testing.T) {
	old := maxLine
	maxLine = 8192
	t.Cleanup(func() { maxLine = old })
	c, s := newPair(t)
	go func() {
		s.readLine(t)
		s.write(t, strings.Repeat("x", maxLine+10)+"\r\nok\r\n")
	}()
	got, err := c.Command(context.Background(), "MCh")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"ok"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %d lines (first %.20q), want [ok]", len(got), got)
	}
	if c.Oversized() != 1 {
		t.Errorf("Oversized = %d, want 1", c.Oversized())
	}
}

func TestReportOverflowDrops(t *testing.T) {
	c, s := newPair(t, WithReportBuffer(2))
	go func() { s.readLine(t) }()
	reports, err := c.StartReports(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	s.write(t, "{1}\r\n{2}\r\n{3}\r\n{4}\r\n{5}\r\n")
	deadline := time.Now().Add(2 * time.Second)
	for c.Dropped() != 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if c.Dropped() != 3 {
		t.Fatalf("Dropped = %d, want 3", c.Dropped())
	}
	// Oldest reports are kept; newest are dropped.
	for _, want := range []string{"{1}", "{2}"} {
		if r := recvReport(t, reports); string(r) != want {
			t.Errorf("report = %q, want %q", r, want)
		}
	}
}

func TestStopReportsSendsMCSpace(t *testing.T) {
	c, s := newPair(t)
	got := make(chan string, 1)
	go func() { got <- s.readLine(t) }()
	if err := c.StopReports(context.Background()); err != nil {
		t.Fatal(err)
	}
	if g := <-got; g != "MC \r\n" {
		t.Errorf("tx = %q", g)
	}
}

func TestPeerDisconnectClosesReports(t *testing.T) {
	c, s := newPair(t)
	go func() { s.readLine(t) }()
	reports, err := c.StartReports(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if c.Err() != nil {
		t.Fatalf("Err before disconnect = %v", c.Err())
	}
	_ = s.nc.Close()

	select {
	case _, ok := <-reports:
		if ok {
			t.Fatal("unexpected report")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reports channel not closed after peer disconnect")
	}
	select {
	case <-c.done:
	case <-time.After(2 * time.Second):
		t.Fatal("reader goroutine did not exit")
	}
	if c.Err() == nil {
		t.Error("Err() = nil after peer disconnect")
	}
	if _, err := c.Command(context.Background(), "MCh"); err == nil {
		t.Error("Command on dead conn should fail")
	}
	// Close after peer disconnect is safe and idempotent.
	_ = c.Close()
	_ = c.Close()
}

func TestCloseTerminatesReader(t *testing.T) {
	c, _ := newPair(t)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-c.done:
	case <-time.After(2 * time.Second):
		t.Fatal("reader goroutine did not exit after Close")
	}
	if err := c.Err(); err != nil {
		t.Errorf("Err after local Close = %v, want nil", err)
	}
}

func TestTapSeesBothDirections(t *testing.T) {
	c, s := newPair(t)
	var mu sync.Mutex
	var tx, rx []byte
	remove := c.Tap(func(dir string, p []byte) {
		mu.Lock()
		defer mu.Unlock()
		switch dir {
		case "tx":
			tx = append(tx, p...)
		case "rx":
			rx = append(rx, p...)
		default:
			t.Errorf("bad dir %q", dir)
		}
	})
	go func() {
		s.readLine(t)
		s.write(t, "a\r\n{r}\r\n")
	}()
	if _, err := c.Command(context.Background(), "MCh"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if string(tx) != "MCh\r\n" || string(rx) != "a\r\n{r}\r\n" {
		t.Errorf("tx=%q rx=%q", tx, rx)
	}
	tx, rx = nil, nil
	mu.Unlock()

	remove()
	go func() {
		s.readLine(t)
		s.write(t, "b\r\n")
	}()
	if _, err := c.Command(context.Background(), "MCh"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(tx) != 0 || len(rx) != 0 {
		t.Errorf("tap fired after remove: tx=%q rx=%q", tx, rx)
	}
}

func TestCancelDuringSendDoesNotWedge(t *testing.T) {
	cl, sv := net.Pipe()
	c := NewConn(cl, WithIdleGap(testGap))
	t.Cleanup(func() { _ = c.Close(); _ = sv.Close() })
	go func() { _, _ = io.Copy(io.Discard, sv) }()

	for i := range 300 {
		ctx, cancel := context.WithCancel(context.Background())
		go cancel()
		_ = c.send(ctx, "MC ") // may succeed or fail; must not leave a stale deadline
		cancel()
		if err := c.send(context.Background(), "MC "); err != nil {
			t.Fatalf("iteration %d: send after cancel failed: %v", i, err)
		}
	}
}

func TestCancelledCommandReplyDoesNotLeak(t *testing.T) {
	c, s := newPair(t)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		s.readLine(t)
		cancel()
		time.Sleep(testGap / 3)
		s.write(t, "late\r\n")
	}()
	if _, err := c.Command(ctx, "MCh"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	go func() {
		s.readLine(t)
		s.write(t, "fresh\r\n")
	}()
	got, err := c.Command(context.Background(), "MCh")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"fresh"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// The first line may take far longer than the idle gap: the wait for it
// runs on the first-line timeout, the idle gap only after it.
func TestCommandWaitsForSlowFirstLine(t *testing.T) {
	c, s, ev := newFakePair(t)
	done := goCommand(context.Background(), c, "MCh")
	s.readLine(t)
	wait := ev.Next(t)
	expect(t, wait, false, defaultFirstLine)
	if defaultFirstLine <= 3*testGap {
		t.Fatalf("first-line timeout %v is not above the pause", defaultFirstLine)
	}
	// 3*testGap pass: the first-line timer has not run out.
	stillWaiting(t, done)
	s.write(t, "slow\r\n")
	expect(t, ev.Next(t), true, testGap)
	s.write(t, "second\r\n")
	expect(t, ev.Next(t), true, testGap)
	stillWaiting(t, done)
	wait.Timer.Fire() // testGap without a line
	r := <-done
	if r.err != nil {
		t.Fatal(r.err)
	}
	if want := []string{"slow", "second"}; !reflect.DeepEqual(r.lines, want) {
		t.Errorf("got %q, want %q", r.lines, want)
	}
}

// A command without output costs the first-line timeout, no more: when
// it runs out, Command returns no lines and no error.
func TestCommandNoOutputBounded(t *testing.T) {
	c, s, ev := newFakePair(t)
	done := goCommand(context.Background(), c, "MC ")
	s.readLine(t)
	wait := ev.Next(t)
	expect(t, wait, false, defaultFirstLine)
	stillWaiting(t, done)
	wait.Timer.Fire()
	r := <-done
	if r.err != nil {
		t.Fatal(r.err)
	}
	if len(r.lines) != 0 {
		t.Errorf("got %q, want no lines", r.lines)
	}
}

func TestCommandFirstLineWaitHonoursContext(t *testing.T) {
	c, s, ev := newFakePair(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := goCommand(ctx, c, "MCh")
	s.readLine(t)
	expect(t, ev.Next(t), false, defaultFirstLine) // waiting for the first line
	cancel()
	if r := <-done; !errors.Is(r.err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", r.err)
	}
}

// goWaitReady runs WaitReady and returns its result on a channel.
func goWaitReady(c *Conn, settle time.Duration) <-chan error {
	done := make(chan error, 1)
	go func() { done <- WaitReady(context.Background(), c, settle) }()
	return done
}

// The second banner ends the wait, long before the settle time.
func TestWaitReadyTwoBannersFast(t *testing.T) {
	c, s, ev := newFakePair(t)
	const settle = 3 * time.Second
	done := goWaitReady(c, settle)
	s.write(t, "$id: leva!\r\n")
	expect(t, ev.Next(t), false, settle) // the first banner was seen
	select {
	case err := <-done:
		t.Fatalf("WaitReady returned after one banner, before settle: %v", err)
	default:
	}
	s.write(t, "$id: leva!\r\n")
	if err := <-done; err != nil { // the settle timer never fired
		t.Fatal(err)
	}
	if c.Banners() != 2 {
		t.Errorf("Banners=%d, want 2", c.Banners())
	}
}

// A single banner is enough once the settle time has passed since
// WaitReady saw it, and not before.
func TestWaitReadySingleBannerSettles(t *testing.T) {
	c, s, ev := newFakePair(t)
	const settle = 300 * time.Millisecond
	done := goWaitReady(c, settle)
	s.write(t, "$id: leva!\r\n")
	wait := ev.Next(t)
	expect(t, wait, false, settle)
	select {
	case err := <-done:
		t.Fatalf("WaitReady returned before settle: %v", err)
	default:
	}
	wait.Timer.Fire()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if c.Banners() != 1 {
		t.Errorf("Banners=%d, want 1", c.Banners())
	}
}

// A connection lost during the settle time ends the wait with the
// connection error, not with ready.
func TestWaitReadyConnectionLost(t *testing.T) {
	c, s, ev := newFakePair(t)
	done := goWaitReady(c, time.Second)
	s.write(t, "$id: leva!\r\n")
	expect(t, ev.Next(t), false, time.Second) // never fired
	_ = s.nc.Close()
	var err error
	select {
	case err = <-done:
	case <-time.After(5 * time.Second): // only broken code gets here
		t.Fatal("WaitReady still waiting after the connection was lost")
	}
	if err == nil || !strings.Contains(err.Error(), "connection lost") {
		t.Fatalf("err=%v, want connection lost", err)
	}
}

func TestWaitReadyNoBannerDeadline(t *testing.T) {
	c, _ := newPair(t)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	err := WaitReady(ctx, c, 50*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err=%v, want deadline exceeded", err)
	}
}

// A reply that pauses for 3*testGap after its first line: CommandOpts
// with a longer idle gap gets all of it, Command ends at the pause.
func TestCommandOptsLongGap(t *testing.T) {
	const pause = 3 * testGap
	t.Run("long idle gap bridges the pause", func(t *testing.T) {
		const first, gap = time.Second, 5 * testGap
		c, s, ev := newFakePair(t)
		done := goCommand(context.Background(), c, "MCm", first, gap)
		s.readLine(t)
		wait := ev.Next(t)
		expect(t, wait, false, first)
		s.write(t, "a\r\n")
		expect(t, ev.Next(t), true, gap)
		if gap <= pause {
			t.Fatalf("gap %v does not bridge the pause %v", gap, pause)
		}
		// The pause passes: the timer, set to gap, does not fire.
		stillWaiting(t, done)
		s.write(t, "b\r\n")
		expect(t, ev.Next(t), true, gap)
		wait.Timer.Fire() // gap without a line
		r := <-done
		if r.err != nil {
			t.Fatal(r.err)
		}
		if want := []string{"a", "b"}; !reflect.DeepEqual(r.lines, want) {
			t.Errorf("got %q, want %q", r.lines, want)
		}
	})
	t.Run("Command keeps the configured gap", func(t *testing.T) {
		c, s, ev := newFakePair(t)
		done := goCommand(context.Background(), c, "MCm")
		s.readLine(t)
		wait := ev.Next(t)
		expect(t, wait, false, defaultFirstLine)
		s.write(t, "a\r\n")
		expect(t, ev.Next(t), true, testGap)
		if testGap > pause {
			t.Fatalf("gap %v bridges the pause %v", testGap, pause)
		}
		wait.Timer.Fire() // the pause is longer than the timer's testGap
		r := <-done
		if r.err != nil {
			t.Fatal(r.err)
		}
		if want := []string{"a"}; !reflect.DeepEqual(r.lines, want) {
			t.Errorf("got %q, want %q", r.lines, want)
		}
	})
}

func TestStartDisplaySendsMCAt(t *testing.T) {
	c, s := newPair(t)
	got := make(chan string, 1)
	go func() { got <- s.readLine(t) }()
	if err := c.StartDisplay(context.Background()); err != nil {
		t.Fatal(err)
	}
	if g := <-got; g != "MC@\r\n" {
		t.Errorf("tx = %q", g)
	}
}

// A stream switch (MCr/MC@) can cut a report or display frame off without
// its CRLF and glue the next record onto it; all shapes below were seen in
// real captures. The cut-off part is dropped and counted, the record after
// it is delivered.
func TestGluedRecordsSplit(t *testing.T) {
	report := "{ -1PID091.20091.0008-001.70009.20000.00000~ 6D}"
	frame := "<102WARM-UP         01m:34s                       0% 0.0b\x05  4s 239ml>"
	if len(frame) != 69 {
		t.Fatalf("test frame is %d bytes, want 69", len(frame))
	}
	for _, tc := range []struct {
		name              string
		line              string
		reports           []string
		frames, fragments uint64
		banners           uint64
	}{
		{"report cut, report", "{ -1PID091.20091.0008-001.70009" + report, []string{report}, 0, 1, 0},
		{"frame cut, report", "<102SOAK 1.0b       1: 91.0\xdf \x04 91.0\xdf\x01             5% 0" + report, []string{report}, 0, 1, 0},
		{"frame cut, frame", "<102WARM-UP         01m:42s                    " + frame, nil, 1, 1, 0},
		{"report cut, frame", "{ -1PID090.95091.00060000." + frame, nil, 1, 1, 0},
		{"frame cut, banner", "<102SOAK 1.0b   $id: leva! (3.2)", nil, 0, 1, 1},
		{"whole frame, report", frame + report, []string{report}, 1, 0, 0},
		{"intact frame with <100 in its text", "<102MENU   <100ms  " + frame[19:], nil, 1, 0, 0},
		{"report with label digits", "{ -1PID<1x9 label~ 00}", []string{"{ -1PID<1x9 label~ 00}"}, 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, s := newPair(t)
			go func() { s.readLine(t) }() // MCr
			reports, err := c.StartReports(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			s.write(t, tc.line+"\r\n{end}\r\n")
			var got []string
			for {
				r := string(recvReport(t, reports))
				if r == "{end}" {
					break
				}
				got = append(got, r)
			}
			if !reflect.DeepEqual(got, tc.reports) {
				t.Errorf("reports = %q, want %q", got, tc.reports)
			}
			if c.Frames() != tc.frames || c.Fragments() != tc.fragments || c.Banners() != tc.banners {
				t.Errorf("frames %d fragments %d banners %d, want %d %d %d",
					c.Frames(), c.Fragments(), c.Banners(), tc.frames, tc.fragments, tc.banners)
			}
		})
	}
}

// Command replies are never split: help text may contain "<100" and such.
func TestReplyLinesNotSplit(t *testing.T) {
	c, s := newPair(t)
	go func() {
		s.readLine(t)
		s.write(t, "wait <100 ms, then { -x\r\n")
	}()
	got, err := c.Command(context.Background(), "MCh")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"wait <100 ms, then { -x"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if c.Fragments() != 0 || c.Frames() != 0 {
		t.Errorf("fragments %d frames %d", c.Fragments(), c.Frames())
	}
}

// Display frames arrive every 100 ms on the real machine, faster than the
// idle gap: they must neither end up in a reply nor keep Command's
// pre-send drain from ever seeing a quiet line.
func TestDisplayFramesNotCommandReplies(t *testing.T) {
	c, s := newPair(t)
	go func() { s.readLine(t) }() // MC@
	if err := c.StartDisplay(context.Background()); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(testGap / 3):
				_, _ = s.nc.Write([]byte("<002SOAK 1.0b       1: 91.0\xdf     PID|             4% 0.0b\x05  0s   0ml>\r\n"))
			}
		}
	}()
	go func() {
		s.readLine(t) // MC?
		s.write(t, "XML=x\r\n")
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	got, err := c.Command(ctx, "MC?")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"XML=x"}; !reflect.DeepEqual(got, want) {
		t.Errorf("command lines = %q, want %q", got, want)
	}
	if c.Frames() == 0 {
		t.Error("Frames() = 0, want frames counted")
	}
}

// A tap must see a command's tx before the first byte of its reply: the
// raw traffic log keys reply handling on the tx it saw last.
func TestTapTXBeforeReply(t *testing.T) {
	c, s, ev := newFakePair(t)
	var mu sync.Mutex
	var seq []string
	c.Tap(func(dir string, _ []byte) {
		mu.Lock()
		defer mu.Unlock()
		seq = append(seq, dir)
	})
	const rounds = 50
	for i := range rounds {
		mu.Lock()
		seq = append(seq, "round")
		mu.Unlock()
		done := goCommand(context.Background(), c, "MC?")
		s.readLine(t)
		s.write(t, "XML=test\r\n") // at once: the reply races the tx tap
		wait := ev.Next(t)
		expect(t, wait, false, defaultFirstLine)
		expect(t, ev.Next(t), true, testGap)
		wait.Timer.Fire()
		if r := <-done; r.err != nil {
			t.Fatalf("round %d: %v", i, r.err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	state := ""
	for _, d := range seq {
		switch d {
		case "round":
			state = "round"
		case "tx":
			state = "tx"
		case "rx":
			if state == "round" {
				t.Fatalf("rx before this round's tx (state %q)", state)
			}
			state = "rx"
		}
	}
}

// StreamLines counts report records and display frames, whether or not a
// stream was started on this connection: a stream left on by another
// client shows only there. Banners and other text do not count.
func TestStreamLinesCounted(t *testing.T) {
	for _, tc := range []struct {
		name string
		line string
		want uint64
	}{
		{"report", "{ -1PID091.20091.0008-001.70009.20000.00000~ 6D}", 1},
		{"display frame", "<102WARM-UP         01m:34s                       0% 0.0b\x05  4s 239ml>", 1},
		{"banner", "$id: leva! (3.2)", 0},
		{"other text", "e - write eeprom", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, s := newPair(t)
			// The notice after the line is routed after it: once it is
			// read, the line has been counted.
			s.write(t, tc.line+"\r\n[end]\r\n")
			select {
			case <-c.Notices():
			case <-time.After(2 * time.Second):
				t.Fatal("no notice")
			}
			if got := c.StreamLines(); got != tc.want {
				t.Errorf("StreamLines() = %d, want %d", got, tc.want)
			}
		})
	}
}
