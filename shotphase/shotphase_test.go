package shotphase

import (
	"strings"
	"testing"

	"github.com/thomasbach-dev/medewi/backup"
)

func f(v float64) *float64 { return &v }

func pts(tb ...float64) []backup.Point {
	var out []backup.Point
	for i := 0; i+1 < len(tb); i += 2 {
		out = append(out, backup.Point{TimeS: f(tb[i]), Bar: f(tb[i+1])})
	}
	return out
}

// shared is the machine-wide part of a plain setup: both segments on,
// flood 0.7 bar.
var shared = backup.Shared{ExecutePI: true, ExecuteShot: true, FloodBar: 0.7}

// ramp is a profile with a pre-infusion ramp of three points and a shot
// segment starting at 9 bar.
func ramp() backup.Profile {
	return backup.Profile{PI: pts(0, 1, 3, 1.5, 6, 2), Shot: pts(0, 9, 10, 6), End: "stop"}
}

// sim plays the profile as the firmware does: the flood until start
// (Pressure SP masked), then the profile's clock; a skip moves the clock
// to the next point. Reports every 0.25 s from 0 to end; drop leaves
// out the reports in [drop[0], drop[1]).
func sim(t *testing.T, p backup.Profile, start float64, nexts []float64, end float64, drop ...float64) []Sample {
	t.Helper()
	var times []float64
	for _, q := range p.PI {
		times = append(times, *q.TimeS)
	}
	tpi := times[len(times)-1]
	value := func(ps []backup.Point, x float64) float64 {
		for i := len(ps) - 1; i >= 0; i-- {
			if *ps[i].TimeS <= x {
				if i == len(ps)-1 {
					return *ps[i].Bar
				}
				a, b := ps[i], ps[i+1]
				return *a.Bar + (*b.Bar-*a.Bar)*(x-*a.TimeS)/(*b.TimeS-*a.TimeS)
			}
		}
		return *ps[0].Bar
	}
	s0, k := start, 0
	var out []Sample
	for i := 0; float64(i)*0.25 <= end+1e-9; i++ {
		tt := float64(i) * 0.25
		for k < len(nexts) && nexts[k] < tt {
			c := nexts[k] - s0
			for _, q := range times {
				if q > c {
					s0 = nexts[k] - q
					break
				}
			}
			k++
		}
		if len(drop) == 2 && tt >= drop[0] && tt < drop[1] {
			continue
		}
		smp := Sample{T: tt}
		if c := tt - s0; tt >= start {
			if c < tpi {
				smp.SP = f(value(p.PI, c))
			} else {
				smp.SP = f(value(p.Shot, c-tpi))
			}
		}
		out = append(out, smp)
	}
	return out
}

func mustPlan(t *testing.T, p backup.Profile, sh backup.Shared) Plan {
	t.Helper()
	pl, err := NewPlan(p, sh)
	if err != nil {
		t.Fatal(err)
	}
	return pl
}

func TestBoundaryPlain(t *testing.T) {
	s := sim(t, ramp(), 1.1, nil, 20)
	i, why := mustPlan(t, ramp(), shared).Boundary(s, nil)
	// The shot segment starts at 1.1 + 6 = 7.1 s: the report at 7.25.
	if why != "" || s[i].T != 7.25 {
		t.Fatalf("boundary %d (%v), %q", i, s[i].T, why)
	}
}

func TestBoundaryOneSkip(t *testing.T) {
	// At 2.6 s the clock is 1.5: the skip goes to the 3 s point, 1.5 s
	// ahead, so the shot segment starts at 5.6 s.
	s := sim(t, ramp(), 1.1, []float64{2.6}, 20)
	i, why := mustPlan(t, ramp(), shared).Boundary(s, []float64{2.6})
	if why != "" || s[i].T != 5.75 {
		t.Fatalf("boundary %v, %q", s[max(i, 0)].T, why)
	}
}

func TestBoundaryTwoSkips(t *testing.T) {
	// The second skip, at clock 3.5, goes to the 6 s point: the end of
	// pre-infusion, so the next report is the first of the shot.
	nexts := []float64{2.6, 3.1}
	s := sim(t, ramp(), 1.1, nexts, 20)
	i, why := mustPlan(t, ramp(), shared).Boundary(s, nexts)
	if why != "" || s[i].T != 3.25 {
		t.Fatalf("boundary %v, %q", s[max(i, 0)].T, why)
	}
}

// A skip just before a point: the clock cannot tell whether it went to
// that point or the next; the first report after it can.
func TestBoundarySkipNearPoint(t *testing.T) {
	p := backup.Profile{PI: pts(0, 1, 3, 1.5, 6, 1.8, 8, 2), Shot: pts(0, 9, 10, 6)}
	// The profile starts at 1.1; at 7.05 the clock is 5.95, 50 ms before
	// the 6 s point: the skip goes to it (1.8 bar), the shot starts at 9.1.
	nexts := []float64{7.05}
	s := sim(t, p, 1.1, nexts, 20)
	i, why := mustPlan(t, p, shared).Boundary(s, nexts)
	if why != "" || s[i].T != 9.25 {
		t.Fatalf("boundary %v, %q", s[max(i, 0)].T, why)
	}
}

func TestBoundaryEndsInPI(t *testing.T) {
	s := sim(t, ramp(), 1.1, nil, 5)
	i, why := mustPlan(t, ramp(), shared).Boundary(s, nil)
	if i >= 0 || why != "the shot ended in pre-infusion" {
		t.Fatalf("%d %q", i, why)
	}
}

// Reports missing at the boundary: the first report after the gap is the
// first one of the shot segment.
func TestBoundaryGap(t *testing.T) {
	s := sim(t, ramp(), 1.1, nil, 20, 6.9, 7.6)
	i, why := mustPlan(t, ramp(), shared).Boundary(s, nil)
	if why != "" || s[i].T != 7.75 || s[i-1].T != 6.75 {
		t.Fatalf("boundary %v, %q", s[max(i, 0)].T, why)
	}
}

// The last pre-infusion point at the shot's first pressure: a report the
// clock cannot place fits both segments.
func TestBoundaryEqualPressures(t *testing.T) {
	p := backup.Profile{PI: pts(0, 1, 6, 9), Shot: pts(0, 9, 10, 6)}
	s := sim(t, p, 1.1, nil, 20)
	i, why := mustPlan(t, p, shared).Boundary(s, nil)
	if i >= 0 || !strings.Contains(why, "cannot tell") {
		t.Fatalf("%d %q", i, why)
	}
}

// A stream that does not follow the profile: the backup is not the one
// the shot ran with.
func TestBoundaryProfileDiffers(t *testing.T) {
	ran := backup.Profile{PI: pts(0, 1, 3, 1.5, 6, 2), Shot: pts(0, 6, 10, 6)}
	s := sim(t, ran, 1.1, nil, 20)
	i, why := mustPlan(t, ramp(), shared).Boundary(s, nil)
	if i >= 0 || !strings.Contains(why, "does not follow the profile") {
		t.Fatalf("%d %q", i, why)
	}
}

func TestBoundaryStart(t *testing.T) {
	pl := mustPlan(t, ramp(), shared)
	all := sim(t, ramp(), 0, nil, 10)
	if _, why := pl.Boundary(all, nil); why != "the profile started before the first report" {
		t.Errorf("%q", why)
	}
	none := sim(t, ramp(), 30, nil, 10)
	if _, why := pl.Boundary(none, nil); why != "the shot ended before the profile started" {
		t.Errorf("%q", why)
	}
	s := sim(t, ramp(), 1.1, nil, 20)
	if _, why := pl.Boundary(s, []float64{0.6}); !strings.Contains(why, "before the profile started") {
		t.Errorf("skip in the flood: %q", why)
	}
}

// Without pre-infusion the shot segment starts with the profile.
func TestBoundaryNoPI(t *testing.T) {
	sh := shared
	sh.ExecutePI = false
	s := sim(t, backup.Profile{PI: pts(0, 9), Shot: pts(0, 9, 10, 6)}, 1.1, nil, 20)
	i, why := mustPlan(t, ramp(), sh).Boundary(s, nil)
	if why != "" || s[i].T != 1.25 {
		t.Fatalf("boundary %v, %q", s[max(i, 0)].T, why)
	}
}

func TestNewPlanRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		p    func(*backup.Profile)
		sh   func(*backup.Shared)
		want string
	}{
		"shot off": {sh: func(s *backup.Shared) { s.ExecuteShot = false }, want: "execute shot is off"},
		"drop":     {sh: func(s *backup.Shared) { s.DropEndsPI = true }, want: "drop ends PI"},
		"repeat":   {p: func(p *backup.Profile) { p.PIRepeat = 2 }, want: "repeat"},
		"wait":     {p: func(p *backup.Profile) { p.PIWaitS = 1 }, want: "wait"},
		"resize":   {p: func(p *backup.Profile) { p.ResizeSBar = 8 }, want: "resize"},
		"unset":    {p: func(p *backup.Profile) { p.PI[1].Bar = nil }, want: "point 2"},
		"order":    {p: func(p *backup.Profile) { p.PI[2].TimeS = f(1) }, want: "point 3"},
	} {
		p, sh := ramp(), shared
		if tc.p != nil {
			tc.p(&p)
		}
		if tc.sh != nil {
			tc.sh(&sh)
		}
		if _, err := NewPlan(p, sh); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}
