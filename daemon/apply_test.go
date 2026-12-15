package daemon

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/fixture"
	"github.com/thomasbach-dev/medewi/leva"
	"github.com/thomasbach-dev/medewi/sim"
)

// warmUpFrame is a running warm-up on the LCD (from program/lcd_test.go).
var warmUpFrame = [4]string{"WARM-UP         ", "03m:01s", "  0%", ""}

// showFrame puts rows into the status as the latest LCD frame, taken at at.
func showFrame(d *Daemon, rows [4]string, at time.Time) {
	d.update(func(s *Status) { s.Display = &DisplaySnapshot{Rows: rows, At: at} })
}

// dumpsSent counts the MCu and MCm commands the sim received.
func dumpsSent(s *sim.Server) (mcu, mcm int) {
	r := s.Received()
	return count(r, "MCu"), count(r, "MCm")
}

func TestPlan(t *testing.T) {
	t.Parallel()
	f := applyFixture(t)
	s := applySim(t, sim.Config{})
	d, clk := applyDaemon(t, s)
	showFrame(d, [4]string{"Ready", "", "", ""}, clk.Now())
	u0, m0 := dumpsSent(s)

	a, err := d.PlanApply(reqCtx(t), []ApplySet{{Path: "Alpha/Gain", Value: "30"}}, false)
	if err != nil {
		t.Fatalf("PlanApply: %v", err)
	}
	if a.State != ApplyPlanned || len(a.ID) != 6 || a.Action != "" {
		t.Errorf("state %q, id %q, action %q", a.State, a.ID, a.Action)
	}
	for _, c := range a.ID {
		if !strings.ContainsRune("abcdefghjkmnpqrstuvwxyz23456789", c) {
			t.Errorf("id %q holds %q", a.ID, c)
		}
	}
	want := []ApplyChange{{Path: "Alpha/Gain", Old: "12.5%", New: "30.0%", OldMenu: "12.5%", NewMenu: "30.0%"}}
	if !slices.Equal(a.Changes, want) {
		t.Errorf("changes %+v, want %+v", a.Changes, want)
	}
	if want := clk.Now().Add(15 * time.Minute); !a.Expires.Equal(want) {
		t.Errorf("expires %v, want %v", a.Expires, want)
	}
	if a.Power != PowerActive || a.Firmware != "3.2" || a.Blind {
		t.Errorf("power %q, firmware %q, blind %v", a.Power, a.Firmware, a.Blind)
	}
	if u, m := dumpsSent(s); u != u0+1 || m != m0+1 {
		t.Errorf("dumps sent: MCu %d, MCm %d; want %d, %d", u, m, u0+1, m0+1)
	}
	if !slices.Equal(s.Image(), f.Image) {
		t.Error("the sim's image changed")
	}
	assertOnlyAllowed(t, s, "MCu", "MCm")

	got, ok := d.Apply()
	if !ok || got.ID != a.ID || !slices.Equal(got.Changes, a.Changes) {
		t.Errorf("Apply() = %+v, %v", got, ok)
	}
	mcu, mcm, fw, ok := d.ApplyBackup(a.ID)
	if !ok || fw != "3.2" || !slices.Equal(mcu, f.MCu) || !slices.Equal(mcm, f.MCm) {
		t.Errorf("ApplyBackup: ok %v, firmware %q, MCu %d lines, MCm %d lines", ok, fw, len(mcu), len(mcm))
	}
	if _, _, _, ok := d.ApplyBackup("nosuch"); ok {
		t.Error("ApplyBackup of an unknown id is ok")
	}
}

func TestPlanNoSets(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	d, _ := applyDaemon(t, s)
	a, err := d.PlanApply(reqCtx(t), nil, false)
	if err != nil {
		t.Fatalf("PlanApply: %v", err)
	}
	if a.State != ApplyPlanned || len(a.Changes) != 0 {
		t.Errorf("state %q, changes %+v", a.State, a.Changes)
	}
	if !a.Blind {
		t.Error("not blind without a frame")
	}
}

func TestPlanAlreadySet(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	d, _ := applyDaemon(t, s)
	a, err := d.PlanApply(reqCtx(t), []ApplySet{
		{Path: "Alpha/Level", Value: "3"},
		{Path: "Alpha/Gain", Value: "12.5"},
	}, false)
	if err != nil {
		t.Fatalf("PlanApply: %v", err)
	}
	want := []ApplyChange{
		{Path: "Alpha/Level", Old: "3", New: "3", OldMenu: "3", NewMenu: "3", AlreadySet: true},
		{Path: "Alpha/Gain", Old: "12.5%", New: "12.5%", OldMenu: "12.5%", NewMenu: "12.5%", AlreadySet: true},
	}
	if !slices.Equal(a.Changes, want) {
		t.Errorf("changes %+v, want %+v", a.Changes, want)
	}
}

// An entry that was unset ("-°") keeps its unit in the plan's New.
func TestPlanUnsetUnit(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	d, _ := applyDaemon(t, s)
	a, err := d.PlanApply(reqCtx(t), []ApplySet{{Path: "Alpha/Temp", Value: "92"}}, false)
	if err != nil {
		t.Fatalf("PlanApply: %v", err)
	}
	want := []ApplyChange{{Path: "Alpha/Temp", Old: "-°", New: "92°", OldMenu: "-", NewMenu: "92°"}}
	if !slices.Equal(a.Changes, want) {
		t.Errorf("changes %+v, want %+v", a.Changes, want)
	}
}

// TestPlanDumpRetry: a damaged MCu reply is asked for once more.
func TestPlanDumpRetry(t *testing.T) {
	t.Parallel()
	var n atomic.Int32
	n.Store(1)
	s := applySim(t, sim.Config{MCuLines: damagedMCu(&n, applyMCuLines)})
	d, _ := applyDaemon(t, s)
	if _, err := d.PlanApply(reqCtx(t), []ApplySet{{Path: "Alpha/Level", Value: "4"}}, false); err != nil {
		t.Fatalf("PlanApply: %v", err)
	}
	if u, m := dumpsSent(s); u != 2 || m != 1 {
		t.Errorf("dumps sent: MCu %d, MCm %d; want 2, 1", u, m)
	}
}

func TestPlanRefusals(t *testing.T) {
	t.Parallel()
	damaged := func() []string {
		lines := applyMCuLines(applyImage())
		lines[1] = lines[1][:8]
		return lines
	}
	firstProblem := backup.ParseMCu(damaged()).Problems[0].Text
	for _, tc := range []struct {
		name    string
		cfg     func() sim.Config
		tune    func(*tuning)
		noWait  bool // the daemon never sees a report: prepare waits
		prepare func(t *testing.T, s *sim.Server, d *Daemon, clk *testClock)
		sets    []ApplySet
		wantErr error
		text    string // in the error
		blind   bool   // no error, a blind plan
		mcu     int    // MCu sent (MCm: one if MCu went well and dumps were taken)
		mcm     int
	}{
		{
			name: "released",
			prepare: func(t *testing.T, _ *sim.Server, d *Daemon, _ *testClock) {
				if _, err := d.Release(reqCtx(t), time.Now().Add(time.Hour)); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: ErrReleased,
		},
		{
			name: "disconnected",
			prepare: func(t *testing.T, s *sim.Server, d *Daemon, _ *testClock) {
				if err := s.Stop(); err != nil {
					t.Fatal(err)
				}
				waitFor(t, "disconnected", func() bool { return !d.Status().Connected })
			},
			wantErr: ErrDisconnected,
		},
		{
			name: "spec mismatch",
			cfg: func() sim.Config {
				return sim.Config{Responses: map[string][]string{"MC?": {"XML=other"}}}
			},
			noWait: true,
			prepare: func(t *testing.T, _ *sim.Server, d *Daemon, _ *testClock) {
				waitSpecMismatch(t, d)
			},
			wantErr: ErrSpecMismatch,
		},
		{
			// Connected, MC? not answered yet: not a mismatch.
			name: "spec check not finished",
			cfg: func() sim.Config {
				return sim.Config{Responses: map[string][]string{"MC?": {}}}
			},
			tune:   mcqUnanswered,
			noWait: true,
			prepare: func(t *testing.T, s *sim.Server, d *Daemon, _ *testClock) {
				waitSpecPending(t, s, d)
			},
			wantErr: ErrDisconnected,
		},
		{
			name:   "no report yet",
			cfg:    func() sim.Config { return sim.Config{Stream: []fixture.Event{}} },
			noWait: true,
			prepare: func(t *testing.T, _ *sim.Server, d *Daemon, _ *testClock) {
				waitSpecOK(t, d)
			},
			wantErr: ErrDisconnected,
		},
		{
			name: "brew open",
			cfg:  func() sim.Config { return sim.Config{Stream: stream(pumpLines(20)...)} },
			prepare: func(t *testing.T, _ *sim.Server, d *Daemon, _ *testClock) {
				waitFor(t, "brew open", func() bool { return d.Status().BrewOpen })
			},
			wantErr: ErrBrewOpen,
		},
		{
			name: "program running",
			prepare: func(_ *testing.T, _ *sim.Server, d *Daemon, clk *testClock) {
				showFrame(d, warmUpFrame, clk.Now())
				clk.Advance(29 * time.Second)
			},
			wantErr: ErrProgramRunning,
			text:    "warm-up",
		},
		{
			name: "program frame too old",
			prepare: func(_ *testing.T, _ *sim.Server, d *Daemon, clk *testClock) {
				showFrame(d, warmUpFrame, clk.Now())
				clk.Advance(31 * time.Second)
			},
			blind: true,
			mcu:   1, mcm: 1,
		},
		{
			name:    "unknown path",
			sets:    []ApplySet{{Path: "Alpha/Nope", Value: "1"}},
			wantErr: ErrApplyInvalid,
			text:    `no EEPROM entry for the path "Alpha/Nope"`,
			mcu:     1, mcm: 1,
		},
		{
			name:    "guess",
			sets:    []ApplySet{{Path: "Alpha/Guess", Value: "1"}},
			wantErr: ErrApplyInvalid,
			text:    "Alpha/Guess: the entry at 0x0014 is a guess",
			mcu:     1, mcm: 1,
		},
		{
			name:    "not a multiple of the scale",
			sets:    []ApplySet{{Path: "Alpha/Gain", Value: "12.55"}},
			wantErr: ErrApplyInvalid,
			text:    "Alpha/Gain: 12.55 is not a multiple of 0.1",
			mcu:     1, mcm: 1,
		},
		{
			name:    "a path twice",
			sets:    []ApplySet{{Path: "Alpha/Level", Value: "4"}, {Path: "Alpha/Gain", Value: "1"}, {Path: "Alpha/Level", Value: "5"}},
			wantErr: ErrApplyInvalid,
			text:    `"Alpha/Level"`,
		},
		{
			name:    "no layout",
			tune:    func(k *tuning) { k.layoutFor = func(string) (backup.Layout, bool) { return backup.Layout{}, false } },
			wantErr: ErrNoLayout,
			text:    "3.2",
		},
		{
			name: "damaged MCu twice",
			cfg: func() sim.Config {
				var n atomic.Int32
				n.Store(2)
				return sim.Config{MCuLines: damagedMCu(&n, applyMCuLines)}
			},
			wantErr: ErrApplyInvalid,
			text:    firstProblem,
			mcu:     2,
		},
		{
			name: "a short MCm",
			cfg: func() sim.Config {
				short := applyMCmLines(applyImage())[:128]
				mcu := applyMCuLines(applyImage())
				return sim.Config{
					Responses: map[string][]string{"MCm": append(short, ":00000001F")},
					// The sim's image is erased then: print the fixture's MCu.
					MCuLines: func([]byte) []string { return slices.Clone(mcu) },
				}
			},
			wantErr: ErrApplyInvalid,
			text:    "2048 bytes",
			mcu:     1, mcm: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := sim.Config{}
			if tc.cfg != nil {
				cfg = tc.cfg()
			}
			s := applySim(t, cfg)
			var tune []func(*tuning)
			if tc.tune != nil {
				tune = append(tune, tc.tune)
			}
			start := applyDaemon
			if tc.noWait {
				start = startApplyDaemon
			}
			d, clk := start(t, s, tune...)
			if tc.prepare != nil {
				tc.prepare(t, s, d, clk)
			}
			sets := tc.sets
			if sets == nil {
				sets = []ApplySet{{Path: "Alpha/Level", Value: "4"}}
			}
			a, err := d.PlanApply(reqCtx(t), sets, false)
			switch {
			case tc.wantErr == nil:
				if err != nil || a.State != ApplyPlanned || a.Blind != tc.blind {
					t.Errorf("PlanApply = %+v, %v; want a plan, blind %v", a, err, tc.blind)
				}
			case !errors.Is(err, tc.wantErr) || !strings.Contains(err.Error(), tc.text):
				t.Errorf("error %v, want %v with %q", err, tc.wantErr, tc.text)
			default:
				if _, ok := d.Apply(); ok {
					t.Error("a refused plan is kept")
				}
			}
			if u, m := dumpsSent(s); u != tc.mcu || m != tc.mcm {
				t.Errorf("dumps sent: MCu %d, MCm %d; want %d, %d", u, m, tc.mcu, tc.mcm)
			}
		})
	}
}

func TestPlanReplaces(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	d, _ := applyDaemon(t, s)
	a, err := d.PlanApply(reqCtx(t), []ApplySet{{Path: "Alpha/Level", Value: "4"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	b, err := d.PlanApply(reqCtx(t), []ApplySet{{Path: "Alpha/Level", Value: "5"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if a.ID == b.ID {
		t.Errorf("the second plan has the first one's id %q", a.ID)
	}
	if _, _, _, ok := d.ApplyBackup(a.ID); ok {
		t.Error("ApplyBackup of the replaced plan is ok")
	}
	if _, _, _, ok := d.ApplyBackup(b.ID); !ok {
		t.Error("ApplyBackup of the new plan is not ok")
	}
	if got, ok := d.Apply(); !ok || got.ID != b.ID {
		t.Errorf("Apply() = %q, %v; want %q", got.ID, ok, b.ID)
	}
}

func TestPlanExpires(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	d, clk := applyDaemon(t, s)
	a, err := d.PlanApply(reqCtx(t), []ApplySet{{Path: "Alpha/Level", Value: "4"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	clk.Advance(15 * time.Minute)
	if _, ok := d.Apply(); !ok {
		t.Error("the plan ran out early")
	}
	clk.Advance(time.Second)
	if got, ok := d.Apply(); ok {
		t.Errorf("Apply() = %+v after the plan ran out", got)
	}
	if _, _, _, ok := d.ApplyBackup(a.ID); ok {
		t.Error("ApplyBackup of a plan that ran out is ok")
	}
}

func TestPlanColdMode(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{Stream: stream(coldLines(20)...)})
	d, _ := applyDaemon(t, s)
	waitFor(t, "cold", func() bool { return d.Status().Power == PowerCold })
	a, err := d.PlanApply(reqCtx(t), []ApplySet{{Path: "Alpha/Level", Value: "4"}}, false)
	if err != nil {
		t.Fatalf("PlanApply: %v", err)
	}
	if a.Power != PowerCold {
		t.Errorf("power %q, want cold", a.Power)
	}
}

func TestStatusShowsPlanNot(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	d, _ := applyDaemon(t, s)
	if _, err := d.PlanApply(reqCtx(t), nil, false); err != nil {
		t.Fatal(err)
	}
	if st := d.Status(); st.Apply != nil {
		t.Errorf("Status().Apply = %+v for a plan", st.Apply)
	}
}

// TestStatusApplyKept: a disconnect keeps the apply in the status (an
// apply runs across the disconnect of its own transfer), and Status
// returns a copy.
func TestStatusApplyKept(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	d, _ := applyDaemon(t, s)
	d.update(func(st *Status) { st.Apply = &ApplyStatus{ID: "abc123", State: ApplyRunning, Message: "m"} })
	d.Status().Apply.Message = "changed"
	if err := s.Stop(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "disconnected", func() bool { return !d.Status().Connected })
	if got := d.Status().Apply; got == nil || *got != (ApplyStatus{ID: "abc123", State: ApplyRunning, Message: "m"}) {
		t.Errorf("Status().Apply = %+v", got)
	}
}

// cutOnce returns a sim.Config.CutReply that cuts the first reply to cmd
// after its first two lines; the rest waits for the returned gate.
func cutOnce(cmd string) (func(string) (int, <-chan struct{}), chan struct{}) {
	gate := make(chan struct{})
	n := 0
	return func(c string) (int, <-chan struct{}) {
		if c != cmd {
			return 0, nil
		}
		if n++; n > 1 {
			return 0, nil
		}
		return 2, gate
	}, gate
}

// quietHook is a tuning.waitQuiet that records each call's gap and runs
// first before the real wait.
type quietHook struct {
	mu    sync.Mutex
	gaps  []time.Duration
	first func()
}

func (q *quietHook) tune(k *tuning) {
	k.waitQuiet = func(ctx context.Context, conn *leva.Conn, gap time.Duration) error {
		q.mu.Lock()
		q.gaps = append(q.gaps, gap)
		f := q.first
		q.mu.Unlock()
		if f != nil {
			f()
		}
		return conn.WaitQuiet(ctx, gap)
	}
}

func (q *quietHook) calls() []time.Duration {
	q.mu.Lock()
	defer q.mu.Unlock()
	return slices.Clone(q.gaps)
}

// A dump cut by a pause longer than the idle gap comes back damaged. The
// second try waits for the line to be quiet for the dump's idle gap
// first, so it is not sent into the dump that still runs: the rest of
// the cut dump arrives (the hook lets the sim send it) before MCu goes
// out again. The sim counts every command that arrives in a cut reply.
func TestPlanDumpRetryWaitsForQuiet(t *testing.T) {
	t.Parallel()
	for _, cmd := range []string{"MCu", "MCm"} {
		t.Run(cmd, func(t *testing.T) {
			t.Parallel()
			cut, gate := cutOnce(cmd)
			s := applySim(t, sim.Config{CutReply: cut})
			var once sync.Once
			release := func() { once.Do(func() { close(gate) }) }
			t.Cleanup(release)
			q := &quietHook{first: func() {
				release()
				waitFor(t, "the rest of the cut dump", func() bool { return s.CutPending() == 0 })
			}}
			d, _ := applyDaemon(t, s, q.tune)
			if _, err := d.PlanApply(reqCtx(t), []ApplySet{{Path: "Alpha/Level", Value: "4"}}, false); err != nil {
				t.Fatalf("PlanApply: %v", err)
			}
			if n := s.IntoCut(); n != 0 {
				t.Errorf("%d commands went into the cut dump", n)
			}
			if got := q.calls(); len(got) != 1 || got[0] != 200*time.Millisecond {
				t.Errorf("waitQuiet calls %v, want one with the dump idle gap", got)
			}
			u, m := dumpsSent(s)
			if want := map[string][2]int{"MCu": {2, 1}, "MCm": {1, 2}}[cmd]; u != want[0] || m != want[1] {
				t.Errorf("dumps sent: MCu %d, MCm %d; want %v", u, m, want)
			}
		})
	}
}

// After the apply's transfer, a damaged MCm read-back waits for quiet
// before its second try too.
func TestApplyReadBackRetryWaitsForQuiet(t *testing.T) {
	t.Parallel()
	gate := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	t.Cleanup(release)
	var mcm atomic.Int32
	cut := func(c string) (int, <-chan struct{}) {
		// The plan's and the confirm's MCm are whole; the first read-back
		// after the transfer is cut.
		if c == "MCm" && mcm.Add(1) == 3 {
			return 2, gate
		}
		return 0, nil
	}
	s := applySim(t, sim.Config{CutReply: cut})
	q := &quietHook{}
	q.first = func() {
		release()
		waitFor(t, "the rest of the cut dump", func() bool { return s.CutPending() == 0 })
	}
	e := startApply(t, s, nil, q.tune)
	got := confirmed(t, e.d, setGain)
	if got.State != ApplyClosed || got.Result != ResultApplied {
		t.Errorf("state %q, result %q, message %q", got.State, got.Result, got.Message)
	}
	if n := s.IntoCut(); n != 0 {
		t.Errorf("%d commands went into the cut dump", n)
	}
	if calls := q.calls(); len(calls) != 1 {
		t.Errorf("waitQuiet calls %v, want one", calls)
	}
}

func TestEdit(t *testing.T) {
	t.Parallel()
	f := applyFixture(t)
	u := backup.ParseMCu(f.MCu)
	out, changes, err := edit(f.Layout, u, f.Image, []ApplySet{
		{Path: "Alpha/Level", Value: "9"},
		{Path: "Alpha/Gain", Value: "12.5"},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []ApplyChange{
		{Path: "Alpha/Level", Old: "3", New: "9", OldMenu: "3", NewMenu: "9"},
		{Path: "Alpha/Gain", Old: "12.5%", New: "12.5%", OldMenu: "12.5%", NewMenu: "12.5%", AlreadySet: true},
	}
	if !slices.Equal(changes, want) {
		t.Errorf("changes %+v, want %+v", changes, want)
	}
	if !slices.Equal(f.Image, applyImage()) {
		t.Error("edit changed its input")
	}
	img := applyImage()
	img[0x10] = 9
	img[0x0F] ^= 3 ^ 9
	if !slices.Equal(out, img) {
		t.Error("the edited image is not the old one with Level 9 and the checksum")
	}
	// The MCu of the edited image passes the backup check.
	b := backup.Backup{MCu: backup.ParseMCu(applyMCuLines(out)), MCm: backup.ParseMCm(applyMCmLines(out))}
	if ps := b.Problems(f.Layout, true); len(ps) != 0 {
		t.Errorf("problems %+v", ps)
	}
}

// A setting the MCu shows as a word gets the number stored as New, and
// Word says so; also when it is already set. A number or an unset value
// is no word.
func TestEditWord(t *testing.T) {
	t.Parallel()
	f := applyFixture(t)
	u := backup.ParseMCu(f.MCu)
	mode := f.Image[0x16]
	_, changes, err := edit(f.Layout, u, f.Image, []ApplySet{
		{Path: "Alpha/Mode", Value: "2"},
		{Path: "Alpha/Level", Value: "9"},
		{Path: "Alpha/Temp", Value: "92"},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []ApplyChange{
		{Path: "Alpha/Level", Old: "3", New: "9", OldMenu: "3", NewMenu: "9"},
		{Path: "Alpha/Mode", Old: applyModes[mode], New: "2", Word: true},
		{Path: "Alpha/Temp", Old: "-°", New: "92°", OldMenu: "-", NewMenu: "92°"},
	}
	if !slices.Equal(changes, want) {
		t.Errorf("changes %+v, want %+v", changes, want)
	}
	_, changes, err = edit(f.Layout, u, f.Image, []ApplySet{{Path: "Alpha/Mode", Value: strconv.Itoa(int(mode))}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if want := []ApplyChange{{Path: "Alpha/Mode", Old: applyModes[mode], New: strconv.Itoa(int(mode)), AlreadySet: true, Word: true}}; !slices.Equal(changes, want) {
		t.Errorf("already set: changes %+v, want %+v", changes, want)
	}
}

// typedLayout: an invented table of two records (u16 time, u16 duration,
// u8 angle) the firmware keeps sorted, and one target, all under a
// checksum at 0x0F over [0x10, 0x20).
var typedLayout = backup.Layout{
	Firmware: "t",
	Entries: []backup.Entry{
		{Offset: 0x10, Type: "mmss16", Scale: 0.1, Name: "time 1", MCuPath: "Beta/1/Time", Compare: true, Confidence: "confirmed"},
		{Offset: 0x12, Type: "mmss16", Scale: 0.1, Name: "duration 1", MCuPath: "Beta/1/Duration", Compare: true, Confidence: "confirmed"},
		{Offset: 0x14, Type: "angle8", Scale: 1, Name: "power 1", MCuPath: "Beta/1/Power", Confidence: "confirmed"},
		{Offset: 0x15, Type: "mmss16", Scale: 0.1, Name: "time 2", MCuPath: "Beta/2/Time", Compare: true, Confidence: "confirmed"},
		{Offset: 0x17, Type: "mmss16", Scale: 0.1, Name: "duration 2", MCuPath: "Beta/2/Duration", Compare: true, Confidence: "confirmed"},
		{Offset: 0x19, Type: "angle8", Scale: 1, Name: "power 2", MCuPath: "Beta/2/Power", Confidence: "confirmed"},
		{Offset: 0x1A, Type: "target16", Scale: 1, Name: "target", MCuPath: "Beta/Target", Compare: true, Confidence: "confirmed"},
	},
	Checksum: backup.Checksum{Offset: 0x0F, From: 0x10, To: 0x20},
	Ordered:  []backup.Ordered{{Name: "Beta record", Base: 0x10, Stride: 5, Count: 2, Time: 0, Active: 2, Width: 2}},
}

// typedImage: record 1 at 1:00 for 2 s, angle 40; record 2 inactive;
// the target PID.
func typedImage() []byte {
	img := make([]byte, 0x40)
	copy(img[0x10:], []byte{0x58, 0x02, 0x14, 0x00, 40})
	img[0x1A] = 1
	for _, b := range img[0x10:0x20] {
		img[0x0F] ^= b
	}
	return img
}

// A typed entry's New is its own text: the old value's unit is not
// added ("4.7ML/S" is a flow rate, the new value an angle).
func TestEditTyped(t *testing.T) {
	t.Parallel()
	u := &backup.MCu{Settings: []backup.Setting{
		{Path: "Beta/1/Time", Value: "01m:00s", Line: 1},
		{Path: "Beta/1/Power", Value: "4.7ML/S", Line: 2},
		{Path: "Beta/2/Time", Value: "00m:00s", Line: 3},
		{Path: "Beta/2/Duration", Value: "00m:00s", Line: 4},
		{Path: "Beta/Target", Value: "PID", Line: 5},
	}}
	_, changes, err := edit(typedLayout, u, typedImage(), []ApplySet{
		{Path: "Beta/1/Time", Value: "1:30"},
		{Path: "Beta/1/Power", Value: "88"},
		{Path: "Beta/2/Time", Value: "02m:00s"},
		{Path: "Beta/2/Duration", Value: "2.5s"},
		{Path: "Beta/Target", Value: "105.0°"},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []ApplyChange{
		{Path: "Beta/1/Time", Old: "01m:00s", New: "01m:30s", OldMenu: "01m:00s", NewMenu: "01m:30s"},
		{Path: "Beta/1/Power", Old: "4.7ML/S", New: "88°", OldMenu: "40°", NewMenu: "88°"},
		{Path: "Beta/2/Time", Old: "00m:00s", New: "02m:00s", OldMenu: "00m:00s", NewMenu: "02m:00s"},
		{Path: "Beta/2/Duration", Old: "00m:00s", New: "00m:02.5s", OldMenu: "00m:00s", NewMenu: "00m:02.5s"},
		{Path: "Beta/Target", Old: "PID", New: "105.0°", OldMenu: "PID", NewMenu: "105.0°"},
	}
	if !slices.Equal(changes, want) {
		t.Errorf("changes %+v, want %+v", changes, want)
	}
}

// A plan that leaves an ordered table in another order than the
// firmware keeps is refused, naming the record.
func TestEditTableOrder(t *testing.T) {
	t.Parallel()
	u := &backup.MCu{}
	for _, sets := range [][]ApplySet{
		{{Path: "Beta/2/Time", Value: "00m:30s"}, {Path: "Beta/2/Duration", Value: "1s"}}, // earlier than record 1
		{{Path: "Beta/1/Duration", Value: "0"}, {Path: "Beta/2/Time", Value: "2:00"}, {Path: "Beta/2/Duration", Value: "1s"}},
	} {
		if _, _, err := edit(typedLayout, u, typedImage(), sets, false); err == nil || !strings.Contains(err.Error(), "Beta record 2") {
			t.Errorf("%+v: %v, want an error naming Beta record 2", sets, err)
		}
	}
	// Later is fine.
	if _, _, err := edit(typedLayout, u, typedImage(), []ApplySet{
		{Path: "Beta/2/Time", Value: "2:00"}, {Path: "Beta/2/Duration", Value: "1s"},
	}, false); err != nil {
		t.Errorf("a later record: %v", err)
	}
}

func TestNewApplyID(t *testing.T) {
	t.Parallel()
	seen := map[rune]bool{}
	for range 2000 {
		id := newApplyID()
		if len(id) != 6 {
			t.Fatalf("id %q is %d long, want 6", id, len(id))
		}
		for _, c := range id {
			if !strings.ContainsRune("abcdefghjkmnpqrstuvwxyz23456789", c) {
				t.Fatalf("id %q holds %q", id, c)
			}
			seen[c] = true
		}
	}
	// 12000 draws from 31 characters: each one turns up.
	if len(seen) != 31 {
		t.Errorf("%d of 31 characters seen", len(seen))
	}
}

// TestPlanRefusedKeepsEarlier: a refused plan leaves the earlier one.
func TestPlanRefusedKeepsEarlier(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	d, _ := applyDaemon(t, s)
	a, err := d.PlanApply(reqCtx(t), []ApplySet{{Path: "Alpha/Level", Value: "4"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.PlanApply(reqCtx(t), []ApplySet{{Path: "Alpha/Nope", Value: "1"}}, false); !errors.Is(err, ErrApplyInvalid) {
		t.Fatalf("error %v, want ErrApplyInvalid", err)
	}
	if got, ok := d.Apply(); !ok || got.ID != a.ID || got.State != ApplyPlanned {
		t.Errorf("Apply() = %q %q, %v; want the plan %q", got.ID, got.State, ok, a.ID)
	}
}

// TestPlanCallerGone: a caller whose ctx ends after the backup gets the
// ctx's error and no plan; the earlier plan stays. The ctx is cancelled
// from tuning.newID, which runs after the backup and before the plan is
// kept.
func TestPlanCallerGone(t *testing.T) {
	t.Parallel()
	var cancelB atomic.Pointer[context.CancelFunc]
	s := applySim(t, sim.Config{})
	d, _ := applyDaemon(t, s, func(k *tuning) {
		k.newID = func() string {
			if c := cancelB.Load(); c != nil {
				(*c)()
			}
			return newApplyID()
		}
	})
	a, err := d.PlanApply(reqCtx(t), []ApplySet{{Path: "Alpha/Level", Value: "4"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(reqCtx(t))
	defer cancel()
	cancelB.Store(&cancel)
	if _, err := d.PlanApply(ctx, []ApplySet{{Path: "Alpha/Level", Value: "5"}}, false); !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v, want context.Canceled", err)
	}
	if got, ok := d.Apply(); !ok || got.ID != a.ID {
		t.Errorf("Apply() = %q, %v; want the first plan %q", got.ID, ok, a.ID)
	}
	if u, m := dumpsSent(s); u != 2 || m != 2 {
		t.Errorf("dumps sent: MCu %d, MCm %d; want 2, 2 (the second backup was taken)", u, m)
	}
}
