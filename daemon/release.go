package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/thomasbach-dev/medewi/leva"
)

// Release refusals and failures. ErrReleased wraps every request refused
// because the machine is released; its message names the end time.
var (
	ErrReleased       = errors.New("daemon: machine released")
	ErrInvalidRelease = errors.New("daemon: release end must be in the future")
	ErrReleaseStore   = errors.New("daemon: release state could not be saved")
)

// errReleased is the cancel cause of a session ended by Release.
var errReleased = errors.New("daemon: session ended by a release")

// sessionHandle lets Release end the running session and wait for it.
type sessionHandle struct {
	cancel context.CancelCauseFunc
	done   chan struct{} // closed once the session has fully ended
	// banner is the session's own result for ReleaseResult.Banner; written
	// by the session goroutine before done closes.
	banner *bool
}

// ReleaseResult is a successful release: its end and whether the idle
// banner was seen after the session ended (nil: no session was up).
type ReleaseResult struct {
	Until  time.Time
	Banner *bool
}

// releasedErr is the refusal for a request while released until until.
func releasedErr(until time.Time) error {
	return fmt.Errorf("%w until %s", ErrReleased, until.Local().Format(time.DateTime))
}

// Release gives up the machine until until, which must lie in the future
// (ErrInvalidRelease); a release while released replaces the end. The end
// is persisted first: if that fails, nothing changes and the error wraps
// ErrReleaseStore. A running session then stops the report stream, checks
// for the idle banner (bounded by tuning.releaseBannerTimeout) and closes, and only
// then does Release return. If ctx ends first it returns ctx's error; the
// release stays in effect. While an apply runs it refuses with
// ErrApplyRunning, changing nothing.
func (d *Daemon) Release(ctx context.Context, until time.Time) (ReleaseResult, error) {
	if !until.After(time.Now()) {
		return ReleaseResult{}, ErrInvalidRelease
	}
	until = until.UTC()
	// releaseMu keeps the store and the state in step against a concurrent
	// Release, Reclaim or ConfirmApply; it is not held while waiting for
	// the session.
	d.releaseMu.Lock()
	if d.applyRunning() {
		d.releaseMu.Unlock()
		return ReleaseResult{}, ErrApplyRunning
	}
	if err := d.storeRelease(ctx, func(ctx context.Context) error {
		return d.cfg.Store.SetRelease(ctx, until)
	}); err != nil {
		d.releaseMu.Unlock()
		return ReleaseResult{}, err
	}
	// Setting the state and taking d.sess under one lock: a session either
	// registered before (and is cancelled here) or sees the release and
	// refuses to start.
	d.mu.Lock()
	u := until
	d.st.ReleasedUntil = &u
	d.met.status(d.st)
	d.met.wifi.clear()
	h := d.sess
	if h != nil {
		h.cancel(errReleased)
	}
	d.mu.Unlock()
	d.releaseMu.Unlock()
	d.signalWake()
	slog.Info("machine released", "until", until.Local().Format(time.DateTime), "session", h != nil)
	res := ReleaseResult{Until: until}
	if h == nil {
		return res, nil
	}
	select {
	case <-h.done:
	case <-ctx.Done():
		return res, ctx.Err()
	}
	res.Banner = h.banner
	return res, nil
}

// Reclaim ends a release early and wakes the reconnect loop; it does not
// wait for the reconnect. It is no error when nothing is released (the wake
// it leaves buffered then just skips one backoff, which is harmless). If the
// persisted release cannot be cleared the daemon stays released and the
// error wraps ErrReleaseStore. While an apply runs it refuses with
// ErrApplyRunning.
func (d *Daemon) Reclaim(ctx context.Context) error {
	d.releaseMu.Lock()
	if d.applyRunning() {
		d.releaseMu.Unlock()
		return ErrApplyRunning
	}
	if err := d.storeRelease(ctx, d.cfg.Store.ClearRelease); err != nil {
		d.releaseMu.Unlock()
		return err
	}
	var was *time.Time
	d.update(func(s *Status) { was, s.ReleasedUntil = s.ReleasedUntil, nil })
	d.releaseMu.Unlock()
	d.signalWake()
	if was != nil {
		slog.Info("machine reclaimed")
	}
	return nil
}

// storeRelease runs a release store write bounded by storeTimeout.
func (d *Daemon) storeRelease(ctx context.Context, write func(context.Context) error) error {
	if d.cfg.Store == nil {
		return fmt.Errorf("%w: no store", ErrReleaseStore)
	}
	sctx, cancel := storeCtx(ctx)
	defer cancel()
	if err := d.tn.releaseStoreWrite(sctx, write); err != nil {
		slog.Error("storing the machine release", "err", err)
		return fmt.Errorf("%w: %w", ErrReleaseStore, err)
	}
	d.tn.afterReleaseWrite()
	return nil
}

// signalWake nudges the reconnect loop without blocking; one pending
// wake-up is enough.
func (d *Daemon) signalWake() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// releasedNow reports whether the state holds a release that has not yet
// run out. Call with d.mu held.
func (d *Daemon) releasedNow() bool {
	r := d.st.ReleasedUntil
	return r != nil && r.After(time.Now())
}

// waitReleased returns once no release is in effect and no apply holds
// the machine: at once if neither does, else at the release's end, a
// reclaim or the end of the hold (both signal d.wake). An expired release
// is cleared from the status (not from the store: a past end has no
// effect). waited says whether it had to wait; ok is false when ctx ended
// first.
func (d *Daemon) waitReleased(ctx context.Context) (waited, ok bool) {
	for {
		d.mu.Lock()
		var r *time.Time // a copy of the release's end
		hold := d.applyHold
		if u := d.st.ReleasedUntil; u != nil && u.After(time.Now()) {
			end := *u
			r = &end
		} else if u != nil {
			d.st.ReleasedUntil = nil
			d.met.status(d.st)
			slog.Info("machine release ended")
		}
		d.mu.Unlock()
		if r == nil && !hold {
			return waited, true
		}
		waited = true
		if !d.waitWake(ctx, r) {
			return waited, false
		}
	}
}

// waitWake waits for a wake-up, or for until if it is set; false means
// ctx ended first.
func (d *Daemon) waitWake(ctx context.Context, until *time.Time) bool {
	var end <-chan time.Time
	if until != nil {
		t := time.NewTimer(time.Until(*until))
		defer t.Stop()
		end = t.C
	}
	select {
	case <-ctx.Done():
		return false
	case <-end:
	case <-d.wake:
	}
	return true
}

// sleepWake is sleepCtx that also ends early on a wake-up (a reclaim must
// not wait out a long backoff); false means ctx is done.
func (d *Daemon) sleepWake(ctx context.Context, dur time.Duration) bool {
	if ctx.Err() != nil {
		return false
	}
	if dur <= 0 {
		return true
	}
	t := time.NewTimer(dur)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
	case <-d.wake:
	}
	return true
}

// stopForRelease sends "MC " and waits up to tuning.releaseBannerTimeout for a new
// idle banner, the sign that the machine is back to idle and free for the
// next client. It reports whether the banner came. A release goes on
// without it; an apply (apply true) does not.
func (d *Daemon) stopForRelease(ctx context.Context, conn *leva.Conn, apply bool) bool {
	n := conn.Banners()
	d.stopReports(ctx, conn)
	deadline := time.NewTimer(d.tn.releaseBannerTimeout)
	defer deadline.Stop()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
wait:
	for conn.Banners() <= n && conn.Err() == nil {
		select {
		case <-tick.C:
		case <-deadline.C:
			break wait
		case <-ctx.Done(): // shutdown: no point waiting
			break wait
		}
	}
	if conn.Banners() > n {
		return true
	}
	if apply {
		slog.Warn("idle banner did not return after MC ; the apply sends nothing to the bootloader")
	} else {
		slog.Warn("idle banner did not return after MC ; releasing anyway")
	}
	return false
}
