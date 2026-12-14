package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/bootloader"
	"github.com/thomasbach-dev/medewi/leva"
	"github.com/thomasbach-dev/medewi/restore"
	"github.com/thomasbach-dev/medewi/store"
	"github.com/thomasbach-dev/medewi/xmodem"
)

// The refusals of a confirm, beside those of the plan.
var (
	ErrPlanStale  = errors.New("daemon: the settings changed since the plan; make a new plan")
	ErrApplyStore = errors.New("daemon: the apply could not be saved")
	// ErrApplyNotStarted: the confirm's own checks failed after the plan's
	// refusals passed (the newest MCm, the edit); nothing was sent.
	ErrApplyNotStarted = errors.New("daemon: the apply was not started")
)

// errApplying is the cancel cause of a session ended by an apply.
var errApplying = errors.New("daemon: session ended by an apply")

// ErrNoBootloader refuses a transfer without a bootloader address.
var ErrNoBootloader = errors.New("daemon: no bootloader address; give medewid --bootloader HOST:PORT (or MEDEWID_BOOTLOADER_ADDR)")

// The closing lines of an apply, for people.
const (
	msgApplied        = "applied and verified"
	msgFinding        = "applied, with a finding"
	msgUnchecked      = "applied; the settings as the machine shows them were not checked"
	msgRolledBack     = "rolled back and verified"
	msgResetUnchanged = "not applied: the controller was reset, the settings are unchanged"
)

// Why a run sent nothing (notSent).
const (
	whyNotIdle  = "the machine did not go idle"
	whyStopped  = "medewid stopped"
	whyNotSaved = "the record could not be saved before the transfer"
)

// stepEntering is the step stored, with the marker Apply.Entered, before
// the first byte goes to the bootloader. Its words may change.
const stepEntering = "session ended, entering the bootloader"

// stepEnteredBefore is stepEntering as medewid stored it before
// Apply.Entered: such a record counts as entered by this step's text.
// Never change it.
const stepEnteredBefore = "session ended, entering the bootloader"

// applyDoc is the record's Doc in the store: the Apply and what the
// record keeps beside it (the images are columns of their own).
type applyDoc struct {
	Apply Apply
	Sets  []ApplySet
	MCu   rawLines
	MCm   rawLines
}

// rawLines are dump lines as the machine sent them. In JSON each line is
// its bytes (base64): as a string, the MCu's Latin-1 bytes (the degree
// sign) would turn into U+FFFD.
type rawLines []string

func (r rawLines) MarshalJSON() ([]byte, error) {
	b := make([][]byte, len(r))
	for i, l := range r {
		b[i] = []byte(l)
	}
	return json.Marshal(b)
}

func (r *rawLines) UnmarshalJSON(p []byte) error {
	var b [][]byte
	if err := json.Unmarshal(p, &b); err != nil {
		return err
	}
	*r = make(rawLines, len(b))
	for i, l := range b {
		(*r)[i] = string(l)
	}
	return nil
}

// applyRun is one transfer and the checks after it: an apply, a retry
// (img = e.img) or a rollback (img = e.old).
type applyRun struct {
	e   *applyEntry // the record; its Apply changes under d.ap.mu only
	img []byte      // the image to send
	// prior is the image the machine holds after a "reset only"; nil when
	// that is not known (then a reset only leaves the record open).
	prior []byte
	// rollback: a good MCm closes the record rolled back, with no MCu
	// step; else the MCu is checked against the plan's.
	rollback bool
	power    PowerState // put back after the transfer; "" for nothing (a restart)
	h        *sessionHandle
	l        backup.Layout
}

// applyRunning reports whether the record is running.
func (d *Daemon) applyRunning() bool {
	d.ap.mu.Lock()
	defer d.ap.mu.Unlock()
	return d.ap.rec != nil && d.ap.rec.State == ApplyRunning
}

// ConfirmApply starts the plan with this id (spec, "Confirm"). It
// returns once the record is stored as running; the rest runs in the
// daemon. Errors: ErrNoPlan, ErrPlanStale, the refusals, ErrApplyRunning,
// ErrApplyOpen, ErrApplyStore.
func (d *Daemon) ConfirmApply(ctx context.Context, id string) error {
	var rerr error
	err := d.do(ctx, func(ctx context.Context, conn *leva.Conn) {
		rerr = d.confirm(ctx, conn, id)
	})
	if err != nil {
		return err
	}
	return rerr
}

// confirm runs on the worker, so no other request can send between its
// checks and the hold.
func (d *Daemon) confirm(ctx context.Context, conn *leva.Conn, id string) error {
	d.ap.mu.Lock()
	var state ApplyState
	if d.ap.rec != nil {
		state = d.ap.rec.State
	}
	p := d.livePlan()
	d.ap.mu.Unlock()
	switch {
	case state == ApplyRunning:
		return ErrApplyRunning
	case state == ApplyOpen:
		return ErrApplyOpen
	case p == nil || p.ID != id:
		return ErrNoPlan
	}
	if err := d.refuseApply(conn, d.Status()); err != nil {
		return err
	}
	if d.cfg.BootloaderAddr == "" {
		return ErrNoBootloader
	}
	l, ok := d.tn.layoutFor(p.Firmware)
	if !ok {
		return fmt.Errorf("%w %q; medewid cannot change settings there", ErrNoLayout, p.Firmware)
	}
	lines, err := d.dumpTwice(ctx, conn, "MCm")
	if err != nil {
		if ctx.Err() != nil {
			return err
		}
		return notStartedErr(err)
	}
	newest := backup.ParseMCm(lines).Image
	if n := len(newest); n != bootloader.ImageSize {
		return fmt.Errorf("%w: the MCm dump holds %d bytes, want %d; nothing was sent", ErrApplyNotStarted, n, bootloader.ImageSize)
	}
	if c := restore.CompareLayout(p.old, newest, l, true); !c.Identical && !c.OnlyCounters {
		return ErrPlanStale
	}
	img, _, err := edit(l, backup.ParseMCu(p.mcu), newest, p.sets, p.AllowOutOfRange)
	if err != nil {
		return notStartedErr(err)
	}
	if err := ctx.Err(); err != nil {
		return err // the caller gave up: nothing is stored
	}

	// releaseMu: a Release cannot come between the last check and the
	// hold, and none can start while the record is running.
	d.releaseMu.Lock()
	defer d.releaseMu.Unlock()
	st := d.Status()
	if err := d.refuseApply(conn, st); err != nil {
		return err
	}
	e := &applyEntry{
		Apply: Apply{
			ID:              p.ID,
			State:           ApplyRunning,
			Action:          "apply",
			Firmware:        p.Firmware,
			Changes:         slices.Clone(p.Changes),
			AllowOutOfRange: p.AllowOutOfRange,
			Power:           st.Power,
			Blind:           p.Blind,
		},
		sets: p.sets,
		mcu:  p.mcu,
		mcm:  p.mcm,
		old:  newest,
		img:  img,
	}
	if err := d.saveApply(e, e.Apply); err != nil {
		return fmt.Errorf("%w: %w", ErrApplyStore, err)
	}
	d.showApply(e.Apply)
	d.ap.mu.Lock()
	d.ap.plan, d.ap.rec = nil, e
	d.ap.mu.Unlock()
	slog.Info("apply confirmed", "id", e.ID, "changes", len(e.Changes), "power", e.Power)
	d.startRun(&applyRun{
		e:     e,
		img:   img,
		prior: newest,
		power: st.Power,
		h:     d.hold(),
		l:     l,
	})
	return nil
}

// notStartedErr words a confirm's own failure after the plan's refusals
// passed: the apply was not started and nothing was sent.
func notStartedErr(err error) error {
	return fmt.Errorf("%w: %w; nothing was sent", ErrApplyNotStarted, err)
}

// hold sets the apply's hold and ends the running session with the
// cause errApplying. From here the worker runs no request, no session
// starts and the reconnect loop does not dial, until unhold. It returns
// the session's handle (nil if none was up).
func (d *Daemon) hold() *sessionHandle {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.applyHold = true
	h := d.sess
	if h != nil {
		h.cancel(errApplying)
	}
	return h
}

// unhold clears the hold and wakes the reconnect loop.
func (d *Daemon) unhold() {
	d.mu.Lock()
	d.applyHold = false
	d.mu.Unlock()
	d.signalWake()
}

// startRun runs a in its own goroutine; Run waits for it. Call it from
// the worker, with the hold set.
func (d *Daemon) startRun(a *applyRun) {
	d.applyWG.Add(1)
	go func() {
		defer d.applyWG.Done()
		d.runApply(a)
	}()
}

// runApply is the body shared with retry and rollback: the end of the
// session, the transfer of a.img, then the checks (spec, "The transfer"
// and "After the transfer"). It is called with the hold set and clears
// it. If Run's ctx ends after the transfer started, the record stays
// running for the start-up to finish.
func (d *Daemon) runApply(a *applyRun) {
	ctx := d.runCtx
	banner := false
	if a.h != nil {
		<-a.h.done
		banner = a.h.banner != nil && *a.h.banner
	}
	if !banner || ctx.Err() != nil {
		d.unhold()
		why := whyNotIdle
		if ctx.Err() != nil { // a stop ended the session: its banner says nothing
			why = whyStopped
		}
		d.notSent(a.e, why)
		return
	}
	// The start-up reads a running record without the marker as "nothing
	// was sent": without it in the store, nothing is sent, and neither
	// the marker nor the step is kept in memory either.
	slog.Info("apply", "id", a.e.ID, "step", stepEntering)
	if err := d.commitEntry(a.e, func(x *Apply) {
		x.Entered = true
		x.Steps = append(x.Steps, ApplyStep{At: d.tn.now(), Text: stepEntering})
	}); err != nil {
		d.unhold()
		d.notSent(a.e, whyNotSaved)
		return
	}
	// Not cut by Run's end: a stop waits for the session (SessionLimit).
	res := restore.Send(context.WithoutCancel(ctx), d.cfg.BootloaderAddr, a.img, a.e.Firmware, d.tn.restoreOpts)
	if res.Outcome == bootloader.Sent {
		d.stepClearing(a, fmt.Sprintf("sent %d blocks", res.Blocks))
	}
	if ctx.Err() != nil {
		slog.Warn("medewid stops after a transfer; the apply stays running", "id", a.e.ID, "outcome", res.Outcome)
		return
	}
	expect, what := a.img, "the image sent"
	switch res.Outcome {
	case bootloader.NotStarted:
		d.unhold()
		d.notSent(a.e, notStarted(res, a.e.Firmware))
		return
	case bootloader.Partial:
		d.unhold()
		reason, advice := partial(res.Err)
		_ = d.updateEntry(a.e, func(x *Apply) { x.Advice = advice })
		d.endEntry(a.e, ApplyOpen, reason, reason)
		return
	case bootloader.ResetOnly:
		d.stepClearing(a, "reset only: the controller was reset, nothing was written")
		expect, what = a.prior, "the old image"
	}
	start := d.tn.now()
	d.unhold()
	d.afterTransfer(ctx, a, start, expect, what, res.Outcome == bootloader.ResetOnly)
}

// afterTransfer waits for the machine (at most tuning.backWait from
// start), puts the power back, reads MCm, compares it with expect (nil:
// not known, the record stays open) and, if it is good, closes the
// record: not applied after a reset only, rolled back after a rollback,
// else with the MCu step. Anything else leaves the record open. If Run's ctx ends,
// the record stays running for the start-up.
func (d *Daemon) afterTransfer(ctx context.Context, a *applyRun, start time.Time, expect []byte, what string, resetOnly bool) {
	if !d.waitBack(ctx, start) {
		if ctx.Err() == nil {
			reason := "the machine did not come back within " + waitText(d.tn.backWait)
			d.endEntry(a.e, ApplyOpen, reason, reason)
		}
		return
	}
	d.applyStep(a, "machine is back")
	d.powerBack(ctx, a)
	img, err := d.readImage(ctx)
	switch {
	case ctx.Err() != nil:
		return
	case err != nil:
		reason := "MCm: no whole dump (" + err.Error() + ")"
		d.endEntry(a.e, ApplyOpen, reason, reason)
		return
	case expect == nil:
		reason := "reset only: nothing was written; what the machine held before is not known"
		d.endEntry(a.e, ApplyOpen, reason, reason)
		return
	}
	switch c := restore.CompareLayout(expect, img, a.l, true); {
	case c.Identical:
		d.applyStep(a, "MCm: identical to "+what)
	case c.OnlyCounters:
		d.applyStep(a, "MCm: only counters of the state block differ from "+what)
	default:
		reason := fmt.Sprintf("MCm: %s from %s", rowsDiffer(len(c.Rows)), what)
		d.endEntry(a.e, ApplyOpen, reason, reason)
		return
	}
	d.readAfterApply(a, img)
	switch {
	case resetOnly:
		d.endEntry(a.e, ApplyClosed, ResultNotApplied, msgResetUnchanged)
	case a.rollback:
		d.endEntry(a.e, ApplyClosed, ResultRolledBack, msgRolledBack)
	default:
		d.checkMCu(ctx, a, img)
	}
}

// rowsDiffer is "1 row differs" or "N rows differ".
func rowsDiffer(n int) string {
	if n == 1 {
		return "1 row differs"
	}
	return fmt.Sprintf("%d rows differ", n)
}

// notStarted says why a session sent nothing.
func notStarted(res restore.Result, firmware string) string {
	var de *restore.DialError
	switch {
	case errors.As(res.Err, &de):
		return "the bootloader port did not answer: " + de.Err.Error()
	case errors.Is(res.Err, bootloader.ErrBusy):
		return "another client holds the machine"
	case errors.Is(res.Err, bootloader.ErrFirmware):
		seen := res.Seen
		if seen == "" {
			seen = "unknown"
		}
		return fmt.Sprintf("the machine runs firmware %s, the plan is for %s", seen, firmware)
	case errors.Is(res.Err, bootloader.ErrNoBanner):
		return "no banner on the bootloader port"
	case res.Err != nil:
		return res.Err.Error()
	}
	return "no reason given"
}

// waitText words a wait's limit for people: in minutes when it is a whole
// number of them, else in seconds, rounded up.
func waitText(d time.Duration) string {
	n, unit := int64(d/time.Minute), "minute"
	if d%time.Minute != 0 {
		n, unit = int64((d+time.Second-1)/time.Second), "second"
	}
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s", n, unit)
}

// partial is the reason of a partly written transfer and the advice: a
// transfer the bootloader refused advises the rollback. A refusal after
// the last block, or an end of transfer with no answer, says that all
// blocks were sent.
func partial(err error) (reason, advice string) {
	var te *xmodem.TransferError
	if !errors.As(err, &te) {
		return fmt.Sprintf("partly written: the transfer was cut (%v)", err), ""
	}
	where := fmt.Sprintf("after block %d of %d", te.Acked, te.Blocks)
	if te.Acked == 0 {
		where = "before the first block was acknowledged"
	}
	allSent := te.Blocks > 0 && te.Acked == te.Blocks
	switch {
	case errors.Is(err, xmodem.ErrCancelled) && allSent:
		return fmt.Sprintf("the bootloader refused the image at its end: all %d blocks were sent, "+
			"and the image may be stored whole", te.Blocks), "rollback"
	case errors.Is(err, xmodem.ErrCancelled):
		return "partly written: the bootloader refused the image " + where, "rollback"
	case allSent:
		return fmt.Sprintf("the end of the transfer was not acknowledged: all %d blocks were sent, "+
			"and the image may be stored whole", te.Blocks), ""
	}
	return "partly written: the transfer was cut " + where, ""
}

// waitBack waits until a session reports again, at most tuning.backWait
// from start on tuning.now. Only a session after the hold can report:
// the one the hold ended reset Reporting before its handle closed.
func (d *Daemon) waitBack(ctx context.Context, start time.Time) bool {
	deadline := start.Add(d.tn.backWait)
	t := time.NewTicker(pollConn)
	defer t.Stop()
	for {
		if d.Status().Reporting {
			return true
		}
		if !d.tn.now().Before(deadline) {
			slog.Warn("the machine did not come back after the transfer", "within", d.tn.backWait)
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
		}
	}
}

// powerBack puts the noted power state back with the power switch's
// code. A failed switch does not fail the apply.
func (d *Daemon) powerBack(ctx context.Context, a *applyRun) {
	switch a.power {
	case PowerEco, PowerStandby:
	case PowerCold:
		d.applyStep(a, "power: cold mode was lost")
		return
	default:
		return
	}
	want := a.power
	got := d.Status().Power
	var perr error
	err := d.doApply(ctx, func(ctx context.Context, conn *leva.Conn) {
		got, perr = d.setPower(ctx, conn, want, powerCmd[want])
	})
	if ctx.Err() != nil {
		return
	}
	if err == nil {
		err = perr
	}
	if err == nil && got == want {
		d.applyStep(a, "power: back to "+string(want))
		return
	}
	slog.Warn("the apply could not put the power back", "want", want, "got", got, "err", err)
	d.applyStep(a, "power: still "+string(d.Status().Power))
}

// readImage takes MCm on the worker, up to dumpTries times, and returns
// the image of the first whole dump of bootloader.ImageSize bytes. An
// error of the worker itself (Run's end, the caller's ctx) ends it at
// once, without the second try: then no request can run at all, and the
// record stays running for the start-up to finish.
func (d *Daemon) readImage(ctx context.Context) ([]byte, error) {
	var (
		img  []byte
		last error
	)
	for try := 1; try <= dumpTries && img == nil; try++ {
		err := d.doApply(ctx, func(ctx context.Context, conn *leva.Conn) {
			if err := d.refuse(conn, d.Status(), false); err != nil {
				last = err
				return
			}
			lines, _, err := d.dumpCmd(ctx, conn, "MCm")
			if err != nil {
				last = err
				return
			}
			m := backup.ParseMCm(lines)
			switch {
			case len(m.Problems) > 0:
				last = errors.New(problemText(m.Problems[0]))
			case len(m.Image) != bootloader.ImageSize:
				last = fmt.Errorf("%d bytes, want %d", len(m.Image), bootloader.ImageSize)
			default:
				img = m.Image
			}
		})
		if err != nil {
			return nil, err
		}
		if img == nil {
			slog.Warn("the apply's MCm failed", "try", try, "err", last)
		}
	}
	if img == nil {
		return nil, last
	}
	return img, nil
}

// checkMCu takes MCu (two tries) and compares it with the plan's: each
// changed path must show the new value, nothing else may differ.
func (d *Daemon) checkMCu(ctx context.Context, a *applyRun, img []byte) {
	var (
		lines []string
		derr  error
	)
	err := d.doApply(ctx, func(ctx context.Context, conn *leva.Conn) {
		if derr = d.refuse(conn, d.Status(), false); derr == nil {
			lines, derr = d.dumpTwice(ctx, conn, "MCu")
		}
	})
	if ctx.Err() != nil {
		return
	}
	if err == nil {
		err = derr
	}
	if err != nil {
		slog.Warn("the apply's MCu failed", "err", err)
		d.applyStep(a, "MCu: no whole dump; not checked")
		d.endEntry(a.e, ApplyClosed, ResultAppliedUnchecked, msgUnchecked)
		return
	}
	after := backup.ParseMCu(lines)
	findings := mcuFindings(a.l, a.e.Changes, backup.ParseMCu(a.e.mcu), after, img)
	if len(findings) > 0 {
		for _, f := range findings {
			d.applyStep(a, "MCu: "+f)
		}
		_ = d.updateEntry(a.e, func(x *Apply) { x.Findings = findings })
		d.endEntry(a.e, ApplyClosed, ResultAppliedFinding, msgFinding)
		return
	}
	var shown []string
	for _, c := range a.e.Changes {
		if !c.AlreadySet {
			shown = append(shown, c.Path+" shows "+mcuShows(after, c.Path))
		}
	}
	if len(shown) == 0 {
		d.applyStep(a, "MCu: nothing changed")
	} else {
		d.applyStep(a, "MCu: "+strings.Join(shown, ", ")+"; nothing else changed")
	}
	d.endEntry(a.e, ApplyClosed, ResultApplied, msgApplied)
}

// mcuFindings compares the MCu after the transfer with the plan's. Every
// changed path is a finding when the new MCu lacks it or still shows the
// value the plan's MCu showed (the image changed, the MCu did not; this
// also covers values CrossCheck skips, such as "-°" and words). Where
// the layout compares the entry, a backup.CrossCheck problem of the new
// MCu against img is a finding too (a wrong number). The MCu's words are
// never compared with the asked value as text. Every other setting that
// differs is a finding as well, but for a PID 1/Setpoint that img
// predicts (setpointExpected). Each names path, asked and shown; one
// line per path.
func mcuFindings(l backup.Layout, changes []ApplyChange, before, after *backup.MCu, img []byte) []string {
	changed := map[string]ApplyChange{}
	for _, c := range changes {
		if !c.AlreadySet {
			changed[c.Path] = c
		}
	}
	var out []string
	seen := map[string]bool{}
	add := func(path, f string) {
		if !seen[path] {
			seen[path] = true
			out = append(out, f)
		}
	}
	for _, c := range changes {
		if c.AlreadySet {
			continue
		}
		now, inAfter := after.Lookup(c.Path)
		was, inBefore := before.Lookup(c.Path)
		switch {
		case !inAfter:
			add(c.Path, fmt.Sprintf("%s: asked %s, not shown", c.Path, c.New))
		case inBefore && strings.TrimSpace(was.Value) == strings.TrimSpace(now.Value):
			add(c.Path, fmt.Sprintf("%s: asked %s, still shows %s", c.Path, c.New, strings.TrimSpace(now.Value)))
		}
	}
	for _, p := range backup.CrossCheck(after, &backup.MCm{Image: img}, l) {
		for _, s := range after.Settings {
			if c, ok := changed[s.Path]; ok && s.Line == p.Line {
				add(s.Path, fmt.Sprintf("%s: asked %s, shown %s", s.Path, c.New, mcuShows(after, s.Path)))
			}
		}
	}
	for _, c := range backup.Diff(&backup.Backup{MCu: before}, &backup.Backup{MCu: after}, l, true) {
		if _, ok := changed[c.Key]; !ok && c.Section == "setting" && !setpointExpected(l, img, c) {
			add(c.Key, fmt.Sprintf("%s: asked no change (%s), shown %s", c.Key, c.A, c.B))
		}
	}
	return out
}

// setpointExpected reports whether c, a change of PID 1/Setpoint the plan
// did not ask for, is what img predicts: the menu shows the setpoint
// without a number ("°") while the profile in use has its own PID 1
// setpoint that differs from it (docs/machine-behaviour.md, "A profile's
// own setpoint"). A blank after is expected when img predicts it; a
// blank before and img's number after when img does not. PID 2 was not
// seen doing the same.
func setpointExpected(l backup.Layout, img []byte, c backup.Change) bool {
	if c.Key != "PID 1/Setpoint" {
		return false
	}
	m, err := l.Machine(img)
	if err != nil || m.SetpointC == nil || m.InUse == 0 {
		return false
	}
	own := m.Slots[m.InUse-1].Profile.PID1C
	hidden := own != nil && math.Abs(*own-*m.SetpointC) > 0.05
	blank := func(v string) bool { return strings.TrimSpace(v) == "°" }
	if hidden {
		return blank(c.B)
	}
	n, _, ok := backup.SplitNumber(strings.TrimSpace(c.B))
	if !blank(c.A) || !ok {
		return false
	}
	v, err := strconv.ParseFloat(n, 64)
	return err == nil && math.Abs(v-*m.SetpointC) < 0.05
}

// mcuShows is the value m shows for path, trimmed; "nothing" when m
// lacks the path.
func mcuShows(m *backup.MCu, path string) string {
	if s, ok := m.Lookup(path); ok {
		return strings.TrimSpace(s.Value)
	}
	return "nothing"
}

// applyStep appends a step to the record; a failed write does not stop
// the run (see updateEntry).
func (d *Daemon) applyStep(a *applyRun, text string) {
	slog.Info("apply", "id", a.e.ID, "step", text)
	_ = d.updateEntry(a.e, func(x *Apply) {
		x.Steps = append(x.Steps, ApplyStep{At: d.tn.now(), Text: text})
	})
}

// stepClearing is applyStep for a step after which the earlier advice no
// longer holds: bytes may have reached the bootloader.
func (d *Daemon) stepClearing(a *applyRun, text string) {
	slog.Info("apply", "id", a.e.ID, "step", text)
	_ = d.updateEntry(a.e, func(x *Apply) {
		x.Advice = ""
		x.Steps = append(x.Steps, ApplyStep{At: d.tn.now(), Text: text})
	})
}

// notSent ends a run of e that sent nothing to the bootloader; why says
// why. A first apply closes "not applied". A retry or rollback started
// from an open apply, whose machine may hold a partly written image: it
// goes back to open, with its id and its earlier advice.
func (d *Daemon) notSent(e *applyEntry, why string) {
	d.ap.mu.Lock()
	action := e.Action
	d.ap.mu.Unlock()
	if action != "retry" && action != "rollback" {
		d.endEntry(e, ApplyClosed, ResultNotApplied, "not applied: nothing was sent ("+why+")")
		return
	}
	reason := action + " not sent: " + why + "; the apply is still open"
	d.endEntry(e, ApplyOpen, reason, reason)
}

// endEntry ends the record e in state with result and message; the
// message is its last step.
func (d *Daemon) endEntry(e *applyEntry, state ApplyState, result, message string) {
	slog.Info("apply ended", "id", e.ID, "state", state, "result", result, "message", message)
	_ = d.updateEntry(e, func(x *Apply) {
		x.State, x.Result, x.Message = state, result, message
		if state == ApplyClosed {
			x.Advice = "" // advice is for an open apply
		}
		if state == ApplyOpen && x.FirstOpen == "" {
			x.FirstOpen = result
		}
		x.Steps = append(x.Steps, ApplyStep{At: d.tn.now(), Text: message})
	})
}

// msgUnsaved is added to the record's message while its last write
// failed.
const msgUnsaved = "the record could not be saved"

// updateEntry changes a copy of the record e with fn, stores the copy
// and only then makes it the record and shows it: what Apply() and the
// status show is never ahead of a write that worked. A failed write is
// tried once more; if it fails again it is logged, the message says
// msgUnsaved (in the record and Status.Apply), and the run goes on. Only
// the run's goroutine changes a running record; an open one changes on
// the worker only. The error is the write's, nil once it was stored. A
// change into closed counts the result in medewi_applies_total.
func (d *Daemon) updateEntry(e *applyEntry, fn func(*Apply)) error {
	return d.changeEntry(e, fn, false)
}

// commitEntry is updateEntry for a change that must not happen unless it
// is stored: if the write fails twice, memory and status stay as they
// were and the error is returned.
func (d *Daemon) commitEntry(e *applyEntry, fn func(*Apply)) error {
	return d.changeEntry(e, fn, true)
}

// changeEntry is updateEntry (orAbandon false) and commitEntry (true).
func (d *Daemon) changeEntry(e *applyEntry, fn func(*Apply), orAbandon bool) error {
	d.ap.mu.Lock()
	next := e.clone()
	d.ap.mu.Unlock()
	was := next.State
	fn(&next)
	next.Message = withUnsaved(next.Message, false)
	err := d.saveApply(e, next)
	if err != nil {
		slog.Warn("storing the apply record failed; trying once more", "id", next.ID, "err", err)
		err = d.saveApply(e, next)
	}
	if err != nil && orAbandon {
		slog.Error("the apply record could not be saved; the change is dropped", "id", next.ID, "state", next.State, "err", err)
		return err
	}
	if err != nil {
		slog.Error("the apply record could not be saved; the store is behind", "id", next.ID, "state", next.State, "err", err)
		next.Message = withUnsaved(next.Message, true)
	}
	// The status and the metrics first, the record last: whoever sees
	// the record changed in Apply() finds them changed too.
	if was != ApplyClosed && next.State == ApplyClosed {
		d.met.applies.WithLabelValues(next.Result).Inc()
	}
	d.showApply(next)
	d.ap.mu.Lock()
	e.Apply = next
	d.ap.mu.Unlock()
	return err
}

// withUnsaved returns msg with msgUnsaved at its end (on) or without it.
func withUnsaved(msg string, on bool) string {
	msg = strings.TrimSuffix(strings.TrimSuffix(msg, msgUnsaved), "; ")
	switch {
	case !on:
		return msg
	case msg == "":
		return msgUnsaved
	}
	return msg + "; " + msgUnsaved
}

// saveApply writes e's record with x as its Apply, bounded by
// storeTimeout.
func (d *Daemon) saveApply(e *applyEntry, x Apply) error {
	doc, err := json.Marshal(applyDoc{Apply: x, Sets: e.sets, MCu: e.mcu, MCm: e.mcm})
	rec := store.ApplyRecord{
		ID:       x.ID,
		State:    string(x.State),
		OldImage: e.old,
		NewImage: e.img,
		Doc:      doc,
		Updated:  d.tn.now().UTC(),
	}
	if err != nil {
		return err
	}
	if d.cfg.Store == nil {
		return errors.New("no store")
	}
	sctx, cancel := storeCtx(context.Background())
	defer cancel()
	return d.tn.applyStoreWrite(sctx, func(ctx context.Context) error {
		return d.cfg.Store.SaveApply(ctx, rec)
	})
}

// showApply puts x into the status: its state and one line, the message
// or, while running, the last step; and sets medewi_apply_open. Call it
// before x becomes the record (see updateEntry).
func (d *Daemon) showApply(x Apply) {
	as := ApplyStatus{ID: x.ID, State: x.State, Message: x.Message}
	if as.Message == "" && len(x.Steps) > 0 {
		as.Message = x.Steps[len(x.Steps)-1].Text
	}
	d.update(func(s *Status) { s.Apply = &as })
	d.met.applyOpen.Set(b2f(as.State == ApplyOpen))
}

// applyOpen reports whether the record is open.
func (d *Daemon) applyOpen() bool {
	d.ap.mu.Lock()
	defer d.ap.mu.Unlock()
	return d.ap.rec != nil && d.ap.rec.State == ApplyOpen
}
