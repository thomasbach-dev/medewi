package leva

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/leva/levatest"
)

// These tests run the Conn's waits on fake timers (levatest): a test sees
// each timer the Conn starts or resets, with its duration, and fires it by
// hand. No test here waits on the real clock for an outcome.

// newFakePair is newPair with the Conn's timers faked.
func newFakePair(t *testing.T) (*Conn, *fakeServer, *levatest.Timers) {
	t.Helper()
	ev := levatest.NewTimers()
	c, s := newPair(t, WithTimers(ev.New))
	return c, s, ev
}

// expect fails unless e is a start (reset false) or reset of duration d.
func expect(t *testing.T, e levatest.Event, reset bool, d time.Duration) {
	t.Helper()
	if e.Reset != reset || e.D != d {
		t.Fatalf("timer event: reset %v, %v; want reset %v, %v", e.Reset, e.D, reset, d)
	}
}

const (
	dumpFirst = time.Minute
	dumpGap   = time.Hour // far above testGap: a drain with testGap shows at once
)

// cancelMidDump runs a dump that the caller gives up after its first
// line, and returns the timer events. The machine goes on with the dump.
func cancelMidDump(t *testing.T, c *Conn, s *fakeServer, ev *levatest.Timers) {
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
	expect(t, ev.Next(t), false, dumpFirst)
	s.write(t, "| PID 1...\r\n")
	expect(t, ev.Next(t), true, dumpGap)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

// After a dump the caller gave up, the next command waits until the line
// was quiet for the dump's own idle gap, not the shorter default one: a
// command sent into a running dump restarted the controller once.
func TestCancelledDumpDrainsWithItsGap(t *testing.T) {
	c, s, ev := newFakePair(t) // the default gap is testGap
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
	drain := ev.Next(t)
	expect(t, drain, false, dumpGap)
	s.write(t, "| | Kc      9.9\r\n") // the dump goes on
	expect(t, ev.Next(t), true, dumpGap)
	select {
	case r := <-done:
		t.Fatalf("Command returned during the drain: %v, %v", r.lines, r.err)
	default:
	}
	drain.Timer.Fire() // the line was quiet for the dump's gap
	if got := s.readLine(t); got != "MCh\r\n" {
		t.Fatalf("server got %q", got)
	}
	reply := ev.Next(t)
	expect(t, reply, false, defaultFirstLine)
	s.write(t, "fresh\r\n")
	expect(t, ev.Next(t), true, testGap)
	reply.Timer.Fire()
	r := <-done
	if r.err != nil || !reflect.DeepEqual(r.lines, []string{"fresh"}) {
		t.Errorf("got %q, %v; want [fresh]", r.lines, r.err)
	}
}

// The stream controls wait for the same drain: "MC " after a dump the
// caller gave up goes out only once the line was quiet.
func TestStopReportsDrainsAfterCancelledDump(t *testing.T) {
	c, s, ev := newFakePair(t)
	cancelMidDump(t, c, s, ev)
	done := make(chan error, 1)
	go func() { done <- c.StopReports(context.Background()) }()
	drain := ev.Next(t)
	expect(t, drain, false, dumpGap)
	select {
	case err := <-done:
		t.Fatalf("StopReports returned during the drain: %v", err)
	default:
	}
	drain.Timer.Fire()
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
	expect(t, ev.Next(t), false, defaultFirstLine)
}

// A stream control that gives up while it waits for the drain sends
// nothing, and the drain stays owed.
func TestStopReportsGivesUpInDrain(t *testing.T) {
	c, s, ev := newFakePair(t)
	cancelMidDump(t, c, s, ev)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.StopReports(ctx) }()
	expect(t, ev.Next(t), false, dumpGap)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	go func() { _, _ = c.Command(context.Background(), "MCh") }()
	drain := ev.Next(t)
	expect(t, drain, false, dumpGap)
	drain.Timer.Fire()
	if got := s.readLine(t); got != "MCh\r\n" {
		t.Fatalf("server got %q, want MCh (no MC  before it)", got)
	}
}

// WaitQuiet returns once no command output came for the gap; output that
// arrives meanwhile restarts the wait and is not part of the next reply.
func TestWaitQuiet(t *testing.T) {
	c, s, ev := newFakePair(t)
	done := make(chan error, 1)
	go func() { done <- c.WaitQuiet(context.Background(), dumpGap) }()
	quiet := ev.Next(t)
	expect(t, quiet, false, dumpGap)
	s.write(t, "late dump line\r\n")
	expect(t, ev.Next(t), true, dumpGap)
	select {
	case err := <-done:
		t.Fatalf("WaitQuiet returned early: %v", err)
	default:
	}
	quiet.Timer.Fire()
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
	reply := ev.Next(t)
	expect(t, reply, false, defaultFirstLine)
	s.write(t, "fresh\r\n")
	expect(t, ev.Next(t), true, testGap)
	reply.Timer.Fire()
	if r := <-got; r.err != nil || !reflect.DeepEqual(r.lines, []string{"fresh"}) {
		t.Errorf("got %q, %v; want [fresh]", r.lines, r.err)
	}
}

// WaitQuiet gives up with ctx, and with a dead connection.
func TestWaitQuietEnds(t *testing.T) {
	c, s, ev := newFakePair(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.WaitQuiet(ctx, dumpGap) }()
	expect(t, ev.Next(t), false, dumpGap)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	go func() { done <- c.WaitQuiet(context.Background(), dumpGap) }()
	expect(t, ev.Next(t), false, dumpGap)
	_ = s.nc.Close()
	if err := <-done; err == nil {
		t.Error("WaitQuiet on a dead connection returned nil")
	}
}
