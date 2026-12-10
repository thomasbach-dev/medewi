// Package levatest holds a fake clock for tests of code that waits on a
// leva.Conn: with leva.WithTimers(timers.New), every timer the Conn starts
// (the waits of Command for a reply's lines, the drain after an aborted
// command, WaitQuiet, the settle time of WaitReady) is a fake one. The
// test sees each timer started or reset, with its duration, and fires it
// by hand, so no outcome depends on the real clock.
//
// It does not import leva, so leva's own tests can use it.
package levatest

import (
	"sync"
	"testing"
	"time"
)

// Timers makes fake timers and queues their events.
type Timers struct {
	mu   sync.Mutex
	q    []Event
	wake chan struct{}
}

// NewTimers returns a fake clock without timers.
func NewTimers() *Timers { return &Timers{wake: make(chan struct{}, 1)} }

// Event is a timer started (Reset false) or reset, with its duration.
type Event struct {
	Timer *Timer
	D     time.Duration
	Reset bool
}

// New starts a fake timer; pass it to leva.WithTimers.
func (ts *Timers) New(d time.Duration) *Timer {
	t := &Timer{c: make(chan time.Time, 1), ts: ts}
	ts.push(Event{Timer: t, D: d})
	return t
}

func (ts *Timers) push(e Event) {
	ts.mu.Lock()
	ts.q = append(ts.q, e)
	ts.mu.Unlock()
	select {
	case ts.wake <- struct{}{}:
	default:
	}
}

// Next returns the next event, in the order the timers were started and
// reset. It fails the test after a long limit, which only broken code
// reaches.
func (ts *Timers) Next(t testing.TB) Event {
	t.Helper()
	limit := time.After(5 * time.Second)
	for {
		ts.mu.Lock()
		if len(ts.q) > 0 {
			e := ts.q[0]
			ts.q = ts.q[1:]
			ts.mu.Unlock()
			return e
		}
		ts.mu.Unlock()
		select {
		case <-ts.wake:
		case <-limit:
			t.Fatal("no timer event")
			return Event{}
		}
	}
}

// Timer is a timer that fires only when the test says so.
type Timer struct {
	c  chan time.Time
	ts *Timers
}

// C is the channel a Fire makes ready.
func (t *Timer) C() <-chan time.Time { return t.c }

// Reset queues a reset event. Like time.Timer since Go 1.23, it leaves no
// stale tick behind.
func (t *Timer) Reset(d time.Duration) {
	select {
	case <-t.c:
	default:
	}
	t.ts.push(Event{Timer: t, D: d, Reset: true})
}

// Stop does nothing: a fake timer never fires by itself.
func (t *Timer) Stop() {}

// Fire makes the timer's channel ready, as if its duration had passed.
func (t *Timer) Fire() {
	select {
	case t.c <- time.Time{}:
	default:
	}
}
