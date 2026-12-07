package leva

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

// These tests run the Conn's waits on fake timers: a test sees each
// timer the Conn starts or resets, with its duration, and fires it by
// hand. No test here waits on the real clock for an outcome.

// fakeTimer is a timer that fires only when the test says so.
type fakeTimer struct {
	c  chan time.Time
	ev chan<- timerEvent
}

// timerEvent is a timer started (reset false) or reset, with its duration.
type timerEvent struct {
	t     *fakeTimer
	d     time.Duration
	reset bool
}

func (f *fakeTimer) C() <-chan time.Time { return f.c }

func (f *fakeTimer) Reset(d time.Duration) {
	select { // like time.Timer since Go 1.23: no stale tick after Reset
	case <-f.c:
	default:
	}
	f.ev <- timerEvent{t: f, d: d, reset: true}
}

func (f *fakeTimer) Stop() {}

// fire makes the timer's channel ready.
func (f *fakeTimer) fire() { f.c <- time.Time{} }

// fakeTimers installs fake timers on c and returns their events.
func fakeTimers(c *Conn) <-chan timerEvent {
	ev := make(chan timerEvent, 64)
	c.newTimer = func(d time.Duration) timer {
		t := &fakeTimer{c: make(chan time.Time, 1), ev: ev}
		ev <- timerEvent{t: t, d: d}
		return t
	}
	return ev
}

// next returns the next timer event; it fails the test after a long
// limit, which only a broken Conn reaches.
func next(t *testing.T, ev <-chan timerEvent) timerEvent {
	t.Helper()
	select {
	case e := <-ev:
		return e
	case <-time.After(5 * time.Second):
		t.Fatal("no timer event")
		return timerEvent{}
	}
}

// expect fails unless e is a start (reset false) or reset of duration d.
func expect(t *testing.T, e timerEvent, reset bool, d time.Duration) {
	t.Helper()
	if e.reset != reset || e.d != d {
		t.Fatalf("timer event: reset %v, %v; want reset %v, %v", e.reset, e.d, reset, d)
	}
}

const (
	dumpFirst = time.Minute
	dumpGap   = time.Hour // far above testGap: a drain with testGap shows at once
)

// cancelMidDump runs a dump that the caller gives up after its first
// line, and returns the timer events. The machine goes on with the dump.
func cancelMidDump(t *testing.T, c *Conn, s *fakeServer, ev <-chan timerEvent) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := c.CommandOpts(ctx, "MCu", dumpFirst, dumpGap)
		done <- err
	}()
	if got := s.readLine(t); got != "MCu\r\n" {
		t.Fatalf("server got %q", got)
	}
	expect(t, next(t, ev), false, dumpFirst)
	s.write(t, "| PID 1...\r\n")
	expect(t, next(t, ev), true, dumpGap)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

// After a dump the caller gave up, the next command waits until the line
// was quiet for the dump's own idle gap, not the shorter default one: a
// command sent into a running dump restarted the controller once.
func TestCancelledDumpDrainsWithItsGap(t *testing.T) {
	c, s := newPair(t) // the default gap is testGap
	ev := fakeTimers(c)
	cancelMidDump(t, c, s, ev)

	type result struct {
		lines []string
		err   error
	}
	done := make(chan result, 1)
	go func() {
		l, err := c.Command(context.Background(), "MCh")
		done <- result{l, err}
	}()
	drain := next(t, ev)
	expect(t, drain, false, dumpGap)
	s.write(t, "| | Kc      9.9\r\n") // the dump goes on
	expect(t, next(t, ev), true, dumpGap)
	select {
	case r := <-done:
		t.Fatalf("Command returned during the drain: %v, %v", r.lines, r.err)
	default:
	}
	drain.t.fire() // the line was quiet for the dump's gap
	if got := s.readLine(t); got != "MCh\r\n" {
		t.Fatalf("server got %q", got)
	}
	reply := next(t, ev)
	expect(t, reply, false, defaultFirstLine)
	s.write(t, "fresh\r\n")
	expect(t, next(t, ev), true, testGap)
	reply.t.fire()
	r := <-done
	if r.err != nil || !reflect.DeepEqual(r.lines, []string{"fresh"}) {
		t.Errorf("got %q, %v; want [fresh]", r.lines, r.err)
	}
}

// The stream controls wait for the same drain: "MC " after a dump the
// caller gave up goes out only once the line was quiet.
func TestStopReportsDrainsAfterCancelledDump(t *testing.T) {
	c, s := newPair(t)
	ev := fakeTimers(c)
	cancelMidDump(t, c, s, ev)
	done := make(chan error, 1)
	go func() { done <- c.StopReports(context.Background()) }()
	drain := next(t, ev)
	expect(t, drain, false, dumpGap)
	select {
	case err := <-done:
		t.Fatalf("StopReports returned during the drain: %v", err)
	default:
	}
	drain.t.fire()
	if got := s.readLine(t); got != "MC \r\n" {
		t.Fatalf("server got %q", got)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// The drain is done: the next command is not held up.
	go func() { _, _ = c.Command(context.Background(), "MCh") }()
	if got := s.readLine(t); got != "MCh\r\n" {
		t.Fatalf("server got %q", got)
	}
	expect(t, next(t, ev), false, defaultFirstLine)
}

// A stream control that gives up while it waits for the drain sends
// nothing, and the drain stays owed.
func TestStopReportsGivesUpInDrain(t *testing.T) {
	c, s := newPair(t)
	ev := fakeTimers(c)
	cancelMidDump(t, c, s, ev)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.StopReports(ctx) }()
	expect(t, next(t, ev), false, dumpGap)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	go func() { _, _ = c.Command(context.Background(), "MCh") }()
	drain := next(t, ev)
	expect(t, drain, false, dumpGap)
	drain.t.fire()
	if got := s.readLine(t); got != "MCh\r\n" {
		t.Fatalf("server got %q, want MCh (no MC  before it)", got)
	}
}

// WaitQuiet returns once no command output came for the gap; output that
// arrives meanwhile restarts the wait and is not part of the next reply.
func TestWaitQuiet(t *testing.T) {
	c, s := newPair(t)
	ev := fakeTimers(c)
	done := make(chan error, 1)
	go func() { done <- c.WaitQuiet(context.Background(), dumpGap) }()
	quiet := next(t, ev)
	expect(t, quiet, false, dumpGap)
	s.write(t, "late dump line\r\n")
	expect(t, next(t, ev), true, dumpGap)
	select {
	case err := <-done:
		t.Fatalf("WaitQuiet returned early: %v", err)
	default:
	}
	quiet.t.fire()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	type result struct {
		lines []string
		err   error
	}
	got := make(chan result, 1)
	go func() {
		l, err := c.Command(context.Background(), "MCh")
		got <- result{l, err}
	}()
	if l := s.readLine(t); l != "MCh\r\n" {
		t.Fatalf("server got %q", l)
	}
	reply := next(t, ev)
	expect(t, reply, false, defaultFirstLine)
	s.write(t, "fresh\r\n")
	expect(t, next(t, ev), true, testGap)
	reply.t.fire()
	if r := <-got; r.err != nil || !reflect.DeepEqual(r.lines, []string{"fresh"}) {
		t.Errorf("got %q, %v; want [fresh]", r.lines, r.err)
	}
}

// WaitQuiet gives up with ctx, and with a dead connection.
func TestWaitQuietEnds(t *testing.T) {
	c, s := newPair(t)
	ev := fakeTimers(c)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.WaitQuiet(ctx, dumpGap) }()
	expect(t, next(t, ev), false, dumpGap)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	go func() { done <- c.WaitQuiet(context.Background(), dumpGap) }()
	expect(t, next(t, ev), false, dumpGap)
	_ = s.nc.Close()
	if err := <-done; err == nil {
		t.Error("WaitQuiet on a dead connection returned nil")
	}
}
