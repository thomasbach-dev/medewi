package daemon

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/bootloader"
	"github.com/thomasbach-dev/medewi/leva"
	"github.com/thomasbach-dev/medewi/program"
)

// ApplyState is the state of an apply (spec, "States").
type ApplyState string

// The states of an apply. A plan is "planned" and lives in memory only.
const (
	ApplyPlanned ApplyState = "planned"
	ApplyRunning ApplyState = "running"
	ApplyOpen    ApplyState = "open"
	ApplyClosed  ApplyState = "closed"
)

// ApplySet is one requested setting.
type ApplySet struct{ Path, Value string }

// ApplyChange is one line of a plan.
type ApplyChange struct {
	Path, Old, New string // as the MCu prints them
	// OldMenu and NewMenu are the old and the new value as the menu
	// shows them, formed from the image's bytes by backup.Layout.Menu:
	// "-", a word with its number ("SUSTAIN (1)"), on or off, a time with
	// tenths, a number with Old's unit. For people only: the bytes and
	// AlreadySet are decided from raw values, and the read-back compares
	// the MCu with Old and names New. Both "" where the MCu shows a word
	// the layout does not know (Word), and in a record from before them.
	OldMenu, NewMenu string
	AlreadySet       bool // Old equals New: no change
	// Word: the MCu shows the setting as a word (Old), and New is the
	// number stored for it; the word for New is not known.
	Word bool
	// OutOfRange: New lies outside the range the menu offers; this is
	// that range with its source. Only in a plan with AllowOutOfRange.
	OutOfRange string
}

// ApplyStep is one step of a running apply, for people.
type ApplyStep struct {
	At   time.Time
	Text string
}

// Apply is the plan or the record of the current or last apply.
type Apply struct {
	ID       string
	State    ApplyState
	Action   string // "apply", "retry", "rollback"; "" for a plan
	Firmware string
	Changes  []ApplyChange
	// AllowOutOfRange: the plan was made with the override; its changes
	// may lie outside their range (ApplyChange.OutOfRange).
	AllowOutOfRange bool
	Power           PowerState // when the plan was made; a record: at the confirm, retry or rollback
	Blind           bool       // no LCD frame younger than 30 s
	Expires         time.Time  // planned only
	Steps           []ApplyStep
	// Result is "" while planned or running, and for open the reason.
	// Closed: one of the Result* constants.
	Result   string
	Message  string   // one line for people
	Findings []string // MCu findings
	Advice   string   // open: "rollback" after a refused transfer, else ""
	// FirstOpen is the result of the first time the apply went open, its
	// first reason; a retry or rollback keeps it. "" while it never was
	// open. A record stored before this field takes its result here when
	// it is read open.
	FirstOpen string
	// Entered is set in the same write as the step stepEntering, before
	// the first byte goes to the bootloader, and cleared with the steps
	// when a retry or rollback starts. A running record with it may have
	// sent bytes: the start-up resumes it (loadApply). Not in the API.
	Entered bool
}

// The results of a closed apply.
const (
	ResultApplied          = "applied"           // applied and verified
	ResultAppliedFinding   = "applied-finding"   // MCm right, MCu shows another value
	ResultAppliedUnchecked = "applied-unchecked" // MCm right, MCu damaged twice
	ResultNotApplied       = "not-applied"       // nothing sent, or reset only and unchanged
	ResultRolledBack       = "rolled-back"
	ResultClosedByHand     = "closed-by-hand"
)

// Apply refusals. Each means nothing was sent to the bootloader; a plan
// refused after its dumps sent only MCu and MCm.
var (
	ErrApplyRunning   = errors.New("daemon: an apply is running")
	ErrApplyOpen      = errors.New("daemon: an apply is open; see: medewictl settings apply --status")
	ErrProgramRunning = errors.New("daemon: a program is running")
	ErrNoLayout       = errors.New("daemon: no layout for this firmware")
	ErrApplyInvalid   = errors.New("daemon: the plan cannot be made") // wraps Set's text, a duplicate path, a damaged backup
	ErrNoPlan         = errors.New("daemon: no such plan")            // wrong id, ran out, replaced
)

// ApplyStatus is the apply in Status: only a running, open or closed
// one, never a plan.
type ApplyStatus struct {
	ID      string
	State   ApplyState
	Message string
}

// applyEntry is a plan or a record with what it keeps beside the Apply.
type applyEntry struct {
	Apply
	sets     []ApplySet
	mcu, mcm []string // the dumps as the machine sent them
	old, img []byte   // the image of the dumps, and the edited one
}

// applyState holds the plan and the record; mu guards both.
type applyState struct {
	mu   sync.Mutex
	plan *applyEntry // nil if none
	rec  *applyEntry // the current or last record; nil if none
}

// livePlan returns the plan unless it ran out (tuning.now past Expires),
// which drops it. Call with d.ap.mu held.
func (d *Daemon) livePlan() *applyEntry {
	p := d.ap.plan
	if p != nil && d.tn.now().After(p.Expires) {
		d.ap.plan, p = nil, nil
	}
	return p
}

// PlanApply makes a plan (spec, "Plan"). It replaces an earlier plan.
// It refuses, sending nothing: a path named twice (ErrApplyInvalid), the
// refusals of refuseApply, a running or open apply (ErrApplyRunning,
// ErrApplyOpen) and a firmware without a layout (ErrNoLayout). Then it
// takes MCu and MCm and refuses a damaged backup or a set that
// backup.Layout.Set refuses (ErrApplyInvalid), a value outside its range
// too unless allowOutOfRange. A refused plan leaves an earlier one as it
// was.
func (d *Daemon) PlanApply(ctx context.Context, sets []ApplySet, allowOutOfRange bool) (Apply, error) {
	seen := make(map[string]bool, len(sets))
	for _, s := range sets {
		if seen[s.Path] {
			return Apply{}, fmt.Errorf("%w: the path %q is named twice; name each path once", ErrApplyInvalid, s.Path)
		}
		seen[s.Path] = true
	}
	var (
		p    *applyEntry
		rerr error
	)
	// Kept on the worker, so plans are kept in the order they were made.
	// A caller that gave up gets no plan, and the earlier one stays.
	err := d.do(ctx, func(ctx context.Context, conn *leva.Conn) {
		p, rerr = d.plan(ctx, conn, slices.Clone(sets), allowOutOfRange)
		if rerr == nil && ctx.Err() != nil {
			rerr = ctx.Err()
		}
		if rerr == nil {
			d.ap.mu.Lock()
			d.ap.plan = p
			d.ap.mu.Unlock()
		}
	})
	if err == nil {
		err = rerr
	}
	if err != nil {
		return Apply{}, err
	}
	slog.Info("apply planned", "id", p.ID, "changes", len(p.Changes))
	return p.clone(), nil
}

// plan runs on the worker: the refusals, the backup, the edit.
func (d *Daemon) plan(ctx context.Context, conn *leva.Conn, sets []ApplySet, allowOutOfRange bool) (*applyEntry, error) {
	st, l, mcu, mcm, b, err := d.planBackup(ctx, conn)
	if err != nil {
		return nil, err
	}
	img, changes, err := edit(l, b.MCu, b.MCm.Image, sets, allowOutOfRange)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrApplyInvalid, err)
	}
	now := d.tn.now()
	return &applyEntry{
		Apply: Apply{
			ID:              d.tn.newID(),
			State:           ApplyPlanned,
			Firmware:        st.Firmware,
			Changes:         changes,
			AllowOutOfRange: allowOutOfRange,
			Power:           st.Power,
			Blind:           d.freshFrame(st) == nil,
			Expires:         now.Add(d.tn.planTTL),
		},
		sets: sets,
		mcu:  mcu,
		mcm:  mcm,
		old:  b.MCm.Image,
		img:  img,
	}, nil
}

// planBackup runs on the worker: the refusals of a plan and its backup.
// An open apply is refused first, whatever the connection.
func (d *Daemon) planBackup(ctx context.Context, conn *leva.Conn) (st Status, l backup.Layout, mcu, mcm []string, b *backup.Backup, err error) {
	d.ap.mu.Lock()
	rec := d.ap.rec
	var state ApplyState
	if rec != nil {
		state = rec.State
	}
	d.ap.mu.Unlock()
	switch state {
	case ApplyRunning:
		return st, l, nil, nil, nil, ErrApplyRunning
	case ApplyOpen:
		return st, l, nil, nil, nil, ErrApplyOpen
	}
	st = d.Status()
	if err := d.refuseApply(conn, st); err != nil {
		return st, l, nil, nil, nil, err
	}
	l, ok := d.tn.layoutFor(st.Firmware)
	if !ok {
		return st, l, nil, nil, nil, fmt.Errorf("%w %q; medewid cannot change settings there", ErrNoLayout, st.Firmware)
	}
	mcu, mcm, b, err = d.takeBackup(ctx, conn, l)
	return st, l, mcu, mcm, b, err
}

// Apply returns the plan if there is one, else the current or last record.
func (d *Daemon) Apply() (Apply, bool) {
	d.ap.mu.Lock()
	defer d.ap.mu.Unlock()
	if p := d.livePlan(); p != nil {
		return p.clone(), true
	}
	if r := d.ap.rec; r != nil {
		return r.clone(), true
	}
	return Apply{}, false
}

// ApplyBackup returns the dumps of the plan or record with this id.
func (d *Daemon) ApplyBackup(id string) (mcu, mcm []string, firmware string, ok bool) {
	d.ap.mu.Lock()
	defer d.ap.mu.Unlock()
	for _, e := range []*applyEntry{d.livePlan(), d.ap.rec} {
		if e != nil && e.ID == id {
			return slices.Clone(e.mcu), slices.Clone(e.mcm), e.Firmware, true
		}
	}
	return nil, nil, "", false
}

// clone returns a copy of the Apply that shares no memory with e.
func (e *applyEntry) clone() Apply {
	a := e.Apply
	a.Changes = slices.Clone(a.Changes)
	a.Steps = slices.Clone(a.Steps)
	a.Findings = slices.Clone(a.Findings)
	return a
}

// freshFrame returns the LCD frame of st if it is younger than
// tuning.frameMaxAge by tuning.now, else nil.
func (d *Daemon) freshFrame(st Status) *DisplaySnapshot {
	if f := st.Display; f != nil && d.tn.now().Sub(f.At) < d.tn.frameMaxAge {
		return f
	}
	return nil
}

// refuseApply runs the refusals of a plan, confirm, retry or rollback:
// refuse(conn, st, false), whose last check is the open brew, with a spec
// mismatch (ErrSpecMismatch: MC? named another XML) checked after
// released and disconnected and before "no report yet"; a spec check
// that has not finished is "no report yet" (ErrDisconnected). Then the
// program check on st.Display when it is younger than frameMaxAge.
func (d *Daemon) refuseApply(conn *leva.Conn, st Status) error {
	if st.ReleasedUntil == nil && conn != nil && st.Connected && st.SpecMismatch {
		return ErrSpecMismatch
	}
	if err := d.refuse(conn, st, false); err != nil {
		return err
	}
	if f := d.freshFrame(st); f != nil {
		if kind, ok := program.Running(f.Rows); ok {
			return fmt.Errorf("%w: the display shows %s; wait until it ends", ErrProgramRunning, kind)
		}
	}
	return nil
}

// dumpTries is how often takeBackup asks for each dump.
const dumpTries = 2

// takeBackup dumps MCu and MCm on the worker and checks them with
// backup.Backup.Problems and the layout. Two tries per dump. A dump
// damaged twice, a backup with a problem, or an image that is not
// bootloader.ImageSize bytes is ErrApplyInvalid with the first problem.
func (d *Daemon) takeBackup(ctx context.Context, conn *leva.Conn, l backup.Layout) (mcu, mcm []string, b *backup.Backup, err error) {
	if mcu, err = d.dumpTwice(ctx, conn, "MCu"); err != nil {
		return nil, nil, nil, planDumpErr(err)
	}
	if mcm, err = d.dumpTwice(ctx, conn, "MCm"); err != nil {
		return nil, nil, nil, planDumpErr(err)
	}
	b = &backup.Backup{MCu: backup.ParseMCu(mcu), MCm: backup.ParseMCm(mcm)}
	if ps := b.Problems(l, true); len(ps) > 0 {
		return nil, nil, nil, fmt.Errorf("%w: the backup is damaged: %s", ErrApplyInvalid, problemText(ps[0]))
	}
	if n := len(b.MCm.Image); n != bootloader.ImageSize {
		return nil, nil, nil, fmt.Errorf("%w: the MCm dump holds %d bytes, want %d", ErrApplyInvalid, n, bootloader.ImageSize)
	}
	return mcu, mcm, b, nil
}

// dumpError is a dump that failed on every try. Its text is the reason
// only ("the MCu dump is damaged: …"); the caller words the refusal.
type dumpError struct {
	text    string
	damaged bool  // the reply came, with a problem
	err     error // the command's error, if it failed
}

func (e *dumpError) Error() string { return e.text }

func (e *dumpError) Unwrap() error { return e.err }

// planDumpErr words a failed dump of a plan: a damaged one is
// ErrApplyInvalid, a failed command a plain error.
func planDumpErr(err error) error {
	var de *dumpError
	switch {
	case !errors.As(err, &de):
		return err // ctx's error
	case de.damaged:
		return fmt.Errorf("%w: %w", ErrApplyInvalid, err)
	}
	return fmt.Errorf("daemon: %w", err)
}

// dumpTwice runs cmd with the dump timings until its reply has no
// problem, at most dumpTries times. The lines are as the machine sent
// them. A failure is a *dumpError, or ctx's error.
func (d *Daemon) dumpTwice(ctx context.Context, conn *leva.Conn, cmd string) ([]string, error) {
	var last error
	for try := 1; try <= dumpTries; try++ {
		lines, ps, err := d.dumpCmd(ctx, conn, cmd)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		switch {
		case err != nil:
			last = &dumpError{text: fmt.Sprintf("the %s dump failed: %v", cmd, err), err: err}
		case len(ps) > 0:
			last = &dumpError{text: fmt.Sprintf("the %s dump is damaged: %s", cmd, problemText(ps[0])), damaged: true}
		default:
			return lines, nil
		}
		slog.Warn("dump failed", "cmd", cmd, "try", try, "err", last)
	}
	return nil, last
}

// dumpCmd runs the dump cmd (MCu or MCm) with the dump timings and
// checks the reply (backup.CheckDump). A reply with a problem may be a
// dump cut by a pause longer than the idle gap that still runs, and a
// command sent into a running dump restarted the controller once
// (docs/machine-behaviour.md). So after one, dumpCmd waits until no
// command output came for the dump idle gap (tuning.waitQuiet) before
// it returns: the next command, a second try or any other, goes out on
// a quiet line. The idle banner cannot tell: it is silent while the
// report stream runs, as it always does here. A failed command needs no
// wait: leva.Conn drains after an aborted one by itself. err is the
// command's, or the wait's.
func (d *Daemon) dumpCmd(ctx context.Context, conn *leva.Conn, cmd string) (lines []string, ps []backup.Problem, err error) {
	lines, err = conn.CommandOpts(ctx, cmd, d.tn.dumpFirstLine, d.tn.dumpIdleGap)
	if err != nil {
		return lines, nil, err
	}
	if ps = backup.CheckDump(cmd, lines); len(ps) > 0 {
		if werr := d.tn.waitQuiet(ctx, conn, d.tn.dumpIdleGap); werr != nil {
			return lines, ps, fmt.Errorf("waiting for quiet after a damaged %s dump: %w", cmd, werr)
		}
	}
	return lines, ps, nil
}

// problemText is a backup problem for people: "MCu line 3: …".
func problemText(p backup.Problem) string {
	if p.Line > 0 {
		return fmt.Sprintf("%s line %d: %s", p.Kind, p.Line, p.Text)
	}
	return fmt.Sprintf("%s: %s", p.Kind, p.Text)
}

// edit applies sets to a copy of img and returns it with the change list.
// With allowOutOfRange a value outside its range is taken and its change
// marked (ApplyChange.OutOfRange); without, Set refuses it.
// The changes come in the order of the MCu's menu (the paths' lines in u);
// a path u lacks comes last, by path. Old is the MCu's value; New is the
// edited entry formatted with the old value's unit (a typed entry's own
// text form, see backup.Entry.OwnUnit). A set Layout.Set refuses, and an
// edit Layout.CheckOrder refuses (a table left in another order than the
// firmware keeps), return that error as is: the plan words it as
// ErrApplyInvalid, the confirm as ErrApplyNotStarted.
func edit(l backup.Layout, u *backup.MCu, img []byte, sets []ApplySet, allowOutOfRange bool) (out []byte, changes []ApplyChange, err error) {
	out = slices.Clone(img)
	changes = make([]ApplyChange, 0, len(sets))
	for _, s := range sets {
		e, outside, err := l.SetWith(out, s.Path, s.Value, allowOutOfRange)
		if err != nil {
			return nil, nil, err
		}
		var outOfRange string
		if outside != nil {
			outOfRange = outside.Text()
		}
		var old string
		if set, ok := u.Lookup(s.Path); ok {
			old = set.Value
		}
		end := e.Offset + e.Width()
		word := !e.OwnUnit() && isWord(old)
		oldMenu, newMenu := menuShown(l, e, img, out, old, word)
		changes = append(changes, ApplyChange{
			Path:       s.Path,
			Old:        old,
			New:        printed(e, out, old),
			OldMenu:    oldMenu,
			NewMenu:    newMenu,
			AlreadySet: bytes.Equal(img[e.Offset:end], out[e.Offset:end]),
			Word:       word,
			OutOfRange: outOfRange,
		})
	}
	if err := l.CheckOrder(img, out); err != nil {
		return nil, nil, err
	}
	line := func(path string) int {
		if set, ok := u.Lookup(path); ok {
			return set.Line
		}
		return math.MaxInt
	}
	slices.SortStableFunc(changes, func(a, b ApplyChange) int {
		return cmp.Or(cmp.Compare(line(a.Path), line(b.Path)), cmp.Compare(a.Path, b.Path))
	})
	return out, changes, nil
}

// isWord reports whether an MCu value is a word: shown, not a number,
// and not "not set" ("-", "-°").
func isWord(v string) bool {
	v = strings.TrimSpace(v)
	if _, _, ok := backup.SplitNumber(v); ok || v == "" || strings.HasPrefix(v, "-") {
		return false
	}
	return true
}

// menuShown is the entry's value in img and in out as the menu shows it
// (backup.Layout.Menu), a number with the unit of old. Both are "" when
// old is a word (word) the layout has no word for.
func menuShown(l backup.Layout, e backup.Entry, img, out []byte, old string, word bool) (oldMenu, newMenu string) {
	rawOld, _, _ := e.Decode(img)
	rawNew, _, _ := e.Decode(out)
	mo, mn := l.Menu(e, rawOld), l.Menu(e, rawNew)
	if word && mn.Plain {
		return "", ""
	}
	unit := unitOf(old)
	return mo.Text(unit), mn.Text(unit)
}

// unitOf is the unit of an MCu value: after its number, or after the "-"
// of a value that is not set ("-°").
func unitOf(old string) string {
	_, unit, ok := backup.SplitNumber(old)
	if rest, unset := strings.CutPrefix(strings.TrimSpace(old), "-"); !ok && unset {
		unit = strings.TrimSpace(rest)
	}
	return unit
}

// printed is the entry's value in img as the MCu prints it: formatted by
// the entry with the unit of old, or "-" when it is not set. An old value
// that was not set ("-°") gives its unit too. A typed entry prints its own
// text form, unit included: old may show another unit (a pump power as a
// flow rate).
func printed(e backup.Entry, img []byte, old string) string {
	_, v, _ := e.Decode(img)
	if math.IsNaN(v) {
		return "-"
	}
	if e.OwnUnit() {
		return e.Format(v)
	}
	return e.Format(v) + unitOf(old)
}

// ApplyIDAlphabet is the alphabet of a plan's id: lower-case letters and
// digits without the ones easy to mistake (i, l, o, 0, 1).
const ApplyIDAlphabet = "abcdefghjkmnpqrstuvwxyz23456789"

// ApplyIDLen is the length of a plan's id.
const ApplyIDLen = 6

// newApplyID returns a short random id that is easy to type, from
// crypto/rand. Bytes of 248 and above are dropped (248 = 8 x 31), so
// every character of the alphabet is equally likely.
func newApplyID() string {
	limit := byte(256 / len(ApplyIDAlphabet) * len(ApplyIDAlphabet))
	id := make([]byte, 0, ApplyIDLen)
	var buf [16]byte
	for len(id) < ApplyIDLen {
		_, _ = rand.Read(buf[:]) // never fails (crypto/rand.Read)
		for _, b := range buf {
			if b < limit && len(id) < ApplyIDLen {
				id = append(id, ApplyIDAlphabet[int(b)%len(ApplyIDAlphabet)])
			}
		}
	}
	return string(id)
}
