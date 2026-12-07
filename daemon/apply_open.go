package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/bootloader"
	"github.com/thomasbach-dev/medewi/leva"
	"github.com/thomasbach-dev/medewi/restore"
)

// ErrNoOpenApply refuses a retry, rollback or close without an open apply.
var ErrNoOpenApply = errors.New("daemon: no apply is open")

// RetryApply sends the new image of the open apply with this id again
// (spec, "An open apply"). It returns once the record is stored as
// running; the rest runs in the daemon, as after a confirm. A failed
// retry leaves the apply open with the same id. Errors: ErrNoOpenApply,
// ErrNoPlan (another id), ErrApplyRunning, the refusals of refuseApply,
// ErrApplyStore.
func (d *Daemon) RetryApply(ctx context.Context, id string) error {
	return d.again(ctx, id, false)
}

// RollbackApply sends the old image of the open apply with this id. It
// checks the MCm against the old image and has no MCu step; verified, it
// closes with ResultRolledBack. Otherwise as RetryApply.
func (d *Daemon) RollbackApply(ctx context.Context, id string) error {
	return d.again(ctx, id, true)
}

// again runs a retry or rollback on the worker, so no other request can
// send between its checks and the hold.
func (d *Daemon) again(ctx context.Context, id string, rollback bool) error {
	var rerr error
	err := d.do(ctx, func(ctx context.Context, conn *leva.Conn) {
		rerr = d.resend(ctx, conn, id, rollback)
	})
	if err != nil {
		return err
	}
	return rerr
}

// resend is again's work on the worker. It sends the stored image as it
// is: there is no "settings changed" check, the machine's image is the
// doubtful one.
func (d *Daemon) resend(ctx context.Context, conn *leva.Conn, id string, rollback bool) error {
	d.ap.mu.Lock()
	e := d.ap.rec
	var state ApplyState
	if e != nil {
		state = e.State
	}
	d.ap.mu.Unlock()
	switch {
	case state == ApplyRunning:
		return ErrApplyRunning
	case state != ApplyOpen:
		return ErrNoOpenApply
	case e.ID != id:
		return fmt.Errorf("%w: the open apply has another id", ErrNoPlan)
	}
	if err := d.refuseApply(conn, d.Status()); err != nil {
		return err
	}
	if d.cfg.BootloaderAddr == "" {
		return ErrNoBootloader
	}
	l, ok := d.tn.layoutFor(e.Firmware)
	if !ok {
		return fmt.Errorf("%w %q; medewid cannot change settings there", ErrNoLayout, e.Firmware)
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	// As in confirm: no Release between the last check and the hold.
	d.releaseMu.Lock()
	defer d.releaseMu.Unlock()
	st := d.Status()
	if err := d.refuseApply(conn, st); err != nil {
		return err
	}
	action, img, verified, step := "retry", e.img, ResultApplied, "retry: sending the new image again"
	if rollback {
		action, img, verified, step = "rollback", e.old, ResultRolledBack, "rollback: sending the old image"
	}
	d.ap.mu.Lock()
	next := e.clone()
	d.ap.mu.Unlock()
	if next.Message != "" {
		step += "; it was open: " + next.Message
	}
	next.State, next.Action, next.Power = ApplyRunning, action, st.Power
	// The advice stays until bytes may reach the bootloader (runApply):
	// a retry that sends nothing leaves the apply as open as it was.
	next.Result, next.Message, next.Findings = "", "", nil
	next.Steps = []ApplyStep{{At: d.tn.now(), Text: step}}
	// Stored first: a failed write leaves the apply open and sends nothing.
	if err := d.saveApply(e, next); err != nil {
		return fmt.Errorf("%w: %w", ErrApplyStore, err)
	}
	d.showApply(next)
	d.ap.mu.Lock()
	e.Apply = next
	d.ap.mu.Unlock()
	slog.Info("apply "+action, "id", e.ID, "power", st.Power)
	d.startRun(&applyRun{
		e:         e,
		img:       img,
		prior:     nil, // after a reset only, what the machine holds is not known
		expectMCu: !rollback,
		power:     st.Power,
		verified:  verified,
		h:         d.hold(),
		l:         l,
	})
	return nil
}

// CloseApply closes the open apply without a restore. If medewid is
// connected it reads MCm once and says in the Message what the machine
// holds: "the machine holds the old settings", "… the new settings",
// "… neither: N rows differ from the old image"; else "not read: …". It
// closes in every case, with ResultClosedByHand, once the record is
// stored. Errors: ErrNoOpenApply, ErrApplyRunning, ErrApplyStore (the
// record could not be stored; the apply stays open) and the caller's ctx
// (then nothing is closed).
func (d *Daemon) CloseApply(ctx context.Context) (Apply, error) {
	var (
		out  Apply
		rerr error
	)
	err := d.do(ctx, func(ctx context.Context, conn *leva.Conn) {
		out, rerr = d.closeOpen(ctx, conn)
	})
	if err != nil {
		return Apply{}, err
	}
	return out, rerr
}

// closeOpen is CloseApply's work on the worker.
func (d *Daemon) closeOpen(ctx context.Context, conn *leva.Conn) (Apply, error) {
	d.ap.mu.Lock()
	e := d.ap.rec
	var state ApplyState
	if e != nil {
		state = e.State
	}
	d.ap.mu.Unlock()
	switch state {
	case ApplyRunning:
		return Apply{}, ErrApplyRunning
	case ApplyOpen:
	default:
		return Apply{}, ErrNoOpenApply
	}
	line := d.holds(ctx, conn, e)
	if err := ctx.Err(); err != nil {
		return Apply{}, err // the caller gave up: it would not learn the line
	}
	slog.Info("apply closed by hand", "id", e.ID, "message", line)
	if err := d.commitEntry(e, func(x *Apply) {
		x.State, x.Result, x.Message, x.Advice = ApplyClosed, ResultClosedByHand, line, ""
		x.Steps = append(x.Steps, ApplyStep{At: d.tn.now(), Text: line})
	}); err != nil {
		return Apply{}, fmt.Errorf("%w: %w; the apply is still open", ErrApplyStore, err)
	}
	d.ap.mu.Lock()
	defer d.ap.mu.Unlock()
	return e.clone(), nil
}

// holds reads MCm once and says what the machine holds against e's old
// and new image, or why it was not read.
func (d *Daemon) holds(ctx context.Context, conn *leva.Conn, e *applyEntry) string {
	st := d.Status()
	if err := d.refuse(conn, st, false); err != nil {
		switch {
		case errors.Is(err, ErrReleased):
			return "not read: the machine is released"
		case errors.Is(err, ErrBrewOpen):
			return "not read: a brew is open"
		case conn != nil && st.Connected: // refuse: no report yet
			return "not read: medewid has no report from the machine yet"
		}
		return "not read: medewid is not connected"
	}
	lines, err := conn.CommandOpts(ctx, "MCm", d.tn.dumpFirstLine, d.tn.dumpIdleGap)
	if err != nil {
		return "not read: the MCm dump failed: " + err.Error()
	}
	m := backup.ParseMCm(lines)
	switch {
	case len(m.Problems) > 0:
		return "not read: the MCm dump is damaged: " + problemText(m.Problems[0])
	case len(m.Image) != bootloader.ImageSize:
		return fmt.Sprintf("not read: the MCm dump holds %d bytes, want %d", len(m.Image), bootloader.ImageSize)
	}
	l, ok := d.tn.layoutFor(e.Firmware)
	good := func(c restore.Comparison) bool { return c.Identical || c.OnlyCounters }
	old := restore.CompareLayout(e.old, m.Image, l, ok)
	switch {
	case good(old):
		return "the machine holds the old settings"
	case good(restore.CompareLayout(e.img, m.Image, l, ok)):
		return "the machine holds the new settings"
	}
	return fmt.Sprintf("the machine holds neither: %s from the old image", rowsDiffer(len(old.Rows)))
}

// loadApply reads the apply record at start (spec, "Restart and stop").
// An open or closed record is kept as it is. A running record without
// the step before the transfer sent nothing (notSentEntry): an apply is
// closed "not applied", a retry or rollback goes back to open.
// A running record with it is kept running and returned: the start-up
// reads MCm once the first session reports (resume). Nothing goes to the
// bootloader here.
func (d *Daemon) loadApply(ctx context.Context) (*applyRun, error) {
	rec, ok, err := d.cfg.Store.Apply(ctx)
	if err != nil || !ok {
		return nil, err
	}
	var doc applyDoc
	if err := json.Unmarshal(rec.Doc, &doc); err != nil {
		return nil, fmt.Errorf("the record's document: %w", err)
	}
	e := &applyEntry{Apply: doc.Apply, sets: doc.Sets, mcu: doc.MCu, mcm: doc.MCm, old: rec.OldImage, img: rec.NewImage}
	e.State = ApplyState(rec.State)
	if e.State == ApplyOpen && e.FirstOpen == "" {
		e.FirstOpen = e.Result // a record from before FirstOpen
	}
	d.ap.mu.Lock()
	d.ap.rec = e
	d.ap.mu.Unlock()
	d.showApply(e.Apply)
	slog.Info("apply record", "id", e.ID, "state", e.State, "message", e.Message)
	if e.State != ApplyRunning {
		return nil, nil
	}
	if !slices.ContainsFunc(e.Steps, func(s ApplyStep) bool { return s.Text == stepEntering }) {
		d.notSentEntry(e, whyStopped)
		return nil, nil
	}
	l, ok := d.tn.layoutFor(e.Firmware)
	if !ok {
		reason := fmt.Sprintf("after a restart: no layout for firmware %q; the MCm was not checked", e.Firmware)
		d.endEntry(e, ApplyOpen, reason, reason)
		return nil, nil
	}
	rollback := e.Action == "rollback"
	a := &applyRun{e: e, img: e.img, expectMCu: !rollback, verified: ResultApplied, l: l}
	if rollback {
		a.img, a.verified = e.old, ResultRolledBack
	}
	return a, nil
}

// resume finishes a record that was running when medewid went away: it
// waits for the first session's reports (at most tuning.backWait from
// start), reads MCm and goes on from the compare against the image that
// was sent, without the power step. Start it with startResume.
func (d *Daemon) resume(a *applyRun, start time.Time) {
	ctx := d.runCtx
	// The transfer may have started: an earlier advice no longer holds.
	d.stepClearing(a, "medewid started again during the transfer; reading what the machine holds")
	d.afterTransfer(ctx, a, start, a.img, "the image sent", false)
}

// startResume runs resume in its own goroutine; Run waits for it. Call
// it once the worker runs and before the first dial: the wait for the
// machine counts from here.
func (d *Daemon) startResume(a *applyRun) {
	start := d.tn.now()
	d.applyWG.Add(1)
	go func() {
		defer d.applyWG.Done()
		d.resume(a, start)
	}()
}
