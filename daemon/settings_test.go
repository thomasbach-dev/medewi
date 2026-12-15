package daemon

import (
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/fixture"
	"github.com/thomasbach-dev/medewi/sim"
)

func TestSettings(t *testing.T) {
	t.Parallel()
	f := applyFixture(t)
	s := applySim(t, sim.Config{})
	d, _ := applyDaemon(t, s)
	u0, m0 := dumpsSent(s)

	vals, notes, err := d.Settings(reqCtx(t), "")
	if err != nil {
		t.Fatalf("Settings: %v", err)
	}
	// The menu's order; Guess is a guess; Mode is a word, written as its
	// number; Temp is unset.
	want := []backup.FormValue{
		{Path: "Alpha/Level", Value: "3"},
		{Path: "Alpha/Gain", Value: "12.5"},
		{Path: "Alpha/Mode", Value: "1"},
		{Path: "Alpha/Temp", Value: "-"},
	}
	if !slices.Equal(vals, want) || len(notes) != 0 {
		t.Errorf("Settings = %+v, %q; want %+v", vals, notes, want)
	}
	if u, m := dumpsSent(s); u != u0+1 || m != m0+1 {
		t.Errorf("dumps sent: MCu %d, MCm %d; want %d, %d", u, m, u0+1, m0+1)
	}
	assertOnlyAllowed(t, s, "MCu", "MCm")
	if _, ok := d.Apply(); ok {
		t.Error("Settings left a plan")
	}
	if !slices.Equal(s.Image(), f.Image) {
		t.Error("the sim's image changed")
	}

	vals, _, err = d.Settings(reqCtx(t), "Alpha/G")
	if err != nil || !slices.Equal(vals, []backup.FormValue{{Path: "Alpha/Gain", Value: "12.5"}}) {
		t.Errorf("Settings(Alpha/G) = %+v, %v", vals, err)
	}
}

// The file Settings gives, planned as it is, changes nothing; with one
// value edited, exactly that setting changes.
func TestSettingsRoundTrip(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	d, _ := applyDaemon(t, s)
	vals, _, err := d.Settings(reqCtx(t), "")
	if err != nil {
		t.Fatalf("Settings: %v", err)
	}
	sets := func(edit map[string]string) []ApplySet {
		var out []ApplySet
		for _, v := range vals {
			val := v.Value
			if e, ok := edit[v.Path]; ok {
				val = e
			}
			out = append(out, ApplySet{Path: v.Path, Value: val})
		}
		return out
	}
	a, err := d.PlanApply(reqCtx(t), sets(nil), false)
	if err != nil {
		t.Fatalf("PlanApply: %v", err)
	}
	if len(a.Changes) != len(vals) {
		t.Errorf("%d changes, want %d", len(a.Changes), len(vals))
	}
	for _, c := range a.Changes {
		if !c.AlreadySet {
			t.Errorf("unedited %+v is a change", c)
		}
	}
	a, err = d.PlanApply(reqCtx(t), sets(map[string]string{"Alpha/Gain": "30.0"}), false)
	if err != nil {
		t.Fatalf("PlanApply: %v", err)
	}
	for _, c := range a.Changes {
		if c.AlreadySet != (c.Path != "Alpha/Gain") {
			t.Errorf("edited: %+v", c)
		}
	}
}

func TestSettingsRefusals(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		cfg     func() sim.Config
		tune    func(*tuning)
		prepare func(t *testing.T, d *Daemon, clk *testClock)
		wantErr error
		mcu     int
	}{
		{
			name: "released",
			prepare: func(t *testing.T, d *Daemon, _ *testClock) {
				if _, err := d.Release(reqCtx(t), time.Now().Add(time.Hour)); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: ErrReleased,
		},
		{
			name: "brew open",
			cfg:  func() sim.Config { return sim.Config{Stream: stream(pumpLines(20)...)} },
			prepare: func(t *testing.T, d *Daemon, _ *testClock) {
				waitFor(t, "brew open", func() bool { return d.Status().BrewOpen })
			},
			wantErr: ErrBrewOpen,
		},
		{
			name: "program running",
			prepare: func(_ *testing.T, d *Daemon, clk *testClock) {
				showFrame(d, warmUpFrame, clk.Now())
			},
			wantErr: ErrProgramRunning,
		},
		{
			name:    "no layout",
			tune:    func(k *tuning) { k.layoutFor = func(string) (backup.Layout, bool) { return backup.Layout{}, false } },
			wantErr: ErrNoLayout,
		},
		{
			name: "damaged MCu twice",
			cfg: func() sim.Config {
				var n atomic.Int32
				n.Store(2)
				return sim.Config{MCuLines: damagedMCu(&n, applyMCuLines)}
			},
			wantErr: ErrIncompleteDump,
			mcu:     2,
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
			d, clk := applyDaemon(t, s, tune...)
			if tc.prepare != nil {
				tc.prepare(t, d, clk)
			}
			_, _, err := d.Settings(reqCtx(t), "")
			if !errors.Is(err, tc.wantErr) {
				t.Errorf("error %v, want %v", err, tc.wantErr)
			}
			if errors.Is(err, ErrApplyInvalid) {
				t.Errorf("error %v speaks of a plan", err)
			}
			if u, _ := dumpsSent(s); u != tc.mcu {
				t.Errorf("MCu sent %d, want %d", u, tc.mcu)
			}
		})
	}
}

func TestSettingsApplyOpen(t *testing.T) {
	t.Parallel()
	o := openApply(t, sim.Config{})
	u0, _ := dumpsSent(o.s)
	if _, _, err := o.d.Settings(reqCtx(t), ""); !errors.Is(err, ErrApplyOpen) {
		t.Errorf("Settings: %v, want ErrApplyOpen", err)
	}
	if u, _ := dumpsSent(o.s); u != u0 {
		t.Errorf("MCu sent %d times", u-u0)
	}
}

// The dumps of Settings stay out of the raw log, like every dump.
func TestRawLogSettingsDumpsNeverLogged(t *testing.T) {
	t.Parallel()
	f := applyFixture(t)
	s := applySim(t, sim.Config{})
	_, rl, dir := rawDaemonConfig(t, s.Addr().String())
	e := runApplyDaemon(t, s, func(c *Config) { c.Raw = rl })
	waitFor(t, "a report line", func() bool { st := e.d.Status(); return st.Reporting && st.SpecOK })
	if _, _, err := e.d.Settings(reqCtx(t), ""); err != nil {
		t.Fatalf("Settings: %v", err)
	}
	e.stop()
	reports := 0
	for _, ev := range readRaw(t, rl, dir) {
		if ev.Dir != fixture.RX {
			continue
		}
		got := string(ev.Data)
		for _, secret := range append(slices.Clone(f.MCu[1:len(f.MCu)-1]), f.MCm...) {
			if strings.Contains(got, strings.TrimSpace(secret)) {
				t.Errorf("dump line leaked into the raw log: %q", got)
			}
		}
		if strings.HasPrefix(got, "{") {
			reports++
		}
	}
	if reports == 0 {
		t.Error("no report lines logged")
	}
}
