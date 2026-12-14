// Package shotphase finds where a shot's pre-infusion ends: the first
// report of the shot segment, from the stored profile and the report
// stream together. It is pure, no I/O.
//
// The rule. The profile's clock starts when Pressure SP is first set
// (the flood pressure is reached), so its start lies between the last
// report with Pressure SP masked and the first with it set. Pre-infusion
// lasts until the clock reaches the time of the last pre-infusion point.
// A skip ([NEXT]) moves the clock to the next point after it; from then
// on the clock is known to the line timing. A report the clock places
// before the end is pre-infusion, one it places after is the shot; for a
// report the clock cannot place, Pressure SP decides: the value the
// pre-infusion points give there against the value the shot points give.
// Where that does not decide, or the stream does not follow the profile,
// there is no boundary, and the reason says why.
package shotphase

import (
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/thomasbach-dev/medewi/backup"
)

const (
	// Slack is the timing error of a logged line (s): a report or notice
	// is stamped when it arrives, a little after the firmware acted.
	Slack = 0.1
	// Tol is how far a Pressure SP may lie from the profile's value (bar).
	Tol = 0.1
	// NextWindow is how soon after a skip a report must come to show where
	// it went (s).
	NextWindow = 0.5
)

// Sample is one report of a shot: T in seconds since its first report,
// SP the Pressure SP, nil when masked.
type Sample struct {
	T  float64
	SP *float64
}

type pt struct{ t, bar float64 }

// Plan is a profile in the form the boundary rule uses.
type Plan struct {
	pi    []pt    // pre-infusion points; none without pre-infusion
	tpi   float64 // the pre-infusion's length on the profile's clock
	shot  []pt    // nil: what the shot segment's start looks like is unknown
	flood float64
}

// NewPlan checks that the boundary of p, with the machine-wide settings
// sh, follows from the clock and Pressure SP alone; the error says what
// does not.
func NewPlan(p backup.Profile, sh backup.Shared) (Plan, error) {
	switch {
	case !sh.ExecuteShot:
		return Plan{}, errors.New("execute shot is off")
	case sh.ExecutePI && sh.DropEndsPI:
		return Plan{}, errors.New("drop ends PI is on: the scale can end pre-infusion without a mark in the log")
	case sh.ExecutePI && (p.PIRepeat != 0 || p.PIWaitS != 0):
		return Plan{}, errors.New("the profile's pre-infusion repeat or wait is set: not modelled")
	case p.ResizePIBar != 0 || p.ResizeSBar != 0:
		return Plan{}, errors.New("the profile's resize is set: not modelled")
	}
	pl := Plan{flood: sh.FloodBar}
	if sh.ExecutePI {
		for i, q := range p.PI {
			if q.TimeS == nil || q.Bar == nil {
				return Plan{}, fmt.Errorf("pre-infusion point %d has no time or no pressure", i+1)
			}
			if i > 0 && *q.TimeS < pl.pi[i-1].t {
				return Plan{}, fmt.Errorf("pre-infusion point %d lies before point %d", i+1, i)
			}
			pl.pi = append(pl.pi, pt{*q.TimeS, *q.Bar})
		}
		if len(pl.pi) > 0 {
			pl.tpi = pl.pi[len(pl.pi)-1].t
		}
	}
	pl.shot = shotPoints(p.Shot)
	if len(pl.pi) > 0 && pl.shot != nil && pl.shot[0].bar < pl.pi[len(pl.pi)-1].bar {
		pl.shot = nil // the firmware stitches a lower shot start to the pre-infusion
	}
	return pl, nil
}

// shotPoints returns the shot points when all are set, in order and the
// first at 0 s; else nil.
func shotPoints(ps []backup.Point) []pt {
	var out []pt
	for i, q := range ps {
		if q.TimeS == nil || q.Bar == nil || i == 0 && *q.TimeS != 0 || i > 0 && *q.TimeS < out[i-1].t {
			return nil
		}
		out = append(out, pt{*q.TimeS, *q.Bar})
	}
	return out
}

// value is the interpolated setpoint of ps at x; false before the first
// point and after the last.
func value(ps []pt, x float64) (float64, bool) {
	for i := len(ps) - 1; i >= 0; i-- {
		if ps[i].t > x {
			continue
		}
		if i == len(ps)-1 {
			return ps[i].bar, x == ps[i].t
		}
		a, b := ps[i], ps[i+1]
		return a.bar + (b.bar-a.bar)*(x-a.t)/(b.t-a.t), true
	}
	return 0, false
}

// span is a range of setpoints; ok is false when it is unknown.
type span struct {
	lo, hi float64
	ok     bool
}

func (s span) fits(v float64) bool { return s.ok && v >= s.lo-Tol-1e-9 && v <= s.hi+Tol+1e-9 }

// rangeOf is the range of ps over [x0, x1]; unknown where ps is, and
// below the flood pressure, whose setpoints the firmware replaces.
func (pl Plan) rangeOf(ps []pt, x0, x1 float64) span {
	if ps == nil {
		return span{}
	}
	var vs []float64
	for _, x := range []float64{x0, x1} {
		v, ok := value(ps, x)
		if !ok {
			return span{}
		}
		vs = append(vs, v)
	}
	for _, q := range ps {
		if q.t > x0 && q.t < x1 {
			vs = append(vs, q.bar)
		}
	}
	s := span{slices.Min(vs), slices.Max(vs), true}
	if s.lo < pl.flood {
		return span{}
	}
	return s
}

// piRange and shotRange are the setpoints of each segment while the
// clock lies in [lo, hi].
func (pl Plan) piRange(lo, hi float64) span { return pl.rangeOf(pl.pi, lo, math.Min(hi, pl.tpi)) }

func (pl Plan) shotRange(lo, hi float64) span {
	return pl.rangeOf(pl.shot, math.Max(lo-pl.tpi, 0), hi-pl.tpi)
}

// expect is the setpoint at clock x.
func (pl Plan) expect(x float64) span {
	if x < pl.tpi {
		return pl.rangeOf(pl.pi, x, x)
	}
	return pl.rangeOf(pl.shot, x-pl.tpi, x-pl.tpi)
}

// Boundary returns the index in s of the first report of the shot
// segment, or -1 and why there is none. s are the shot's reports in
// order, nexts the times of its [NEXT] notices, both on the same clock.
func (pl Plan) Boundary(s []Sample, nexts []float64) (int, string) {
	i0 := slices.IndexFunc(s, func(x Sample) bool { return x.SP != nil })
	switch {
	case i0 < 0:
		return -1, "the shot ended before the profile started"
	case i0 == 0:
		return -1, "the profile started before the first report"
	}
	for _, n := range nexts {
		if n < s[i0].T {
			return -1, fmt.Sprintf("a skip at %.2f s, before the profile started", n)
		}
	}
	if pl.tpi == 0 {
		return i0, ""
	}
	// The profile's start lies in [sLo, sHi]; the clock at t in
	// [t-sHi, t-sLo].
	sLo, sHi := s[i0-1].T-Slack, s[i0].T+Slack
	j, lastPI := 0, -1
	var piLo, piHi float64
	for i := i0; i < len(s); i++ {
		for j < len(nexts) && nexts[j] < s[i].T {
			n := nexts[j]
			j++
			lone := j == len(nexts) || nexts[j] >= s[i].T
			q, why := pl.target(n, n-sHi, n-sLo, s[i], lone)
			if why != "" {
				return -1, why
			}
			sLo, sHi = n-q-Slack, n-q+Slack
		}
		lo, hi := s[i].T-sHi, s[i].T-sLo
		pi := hi < pl.tpi
		if !pi && lo < pl.tpi {
			// The clock cannot place it: Pressure SP decides.
			if s[i].SP == nil {
				return -1, fmt.Sprintf("Pressure SP is masked at %.2f s, at the end of pre-infusion", s[i].T)
			}
			sp := *s[i].SP
			pr, sr := pl.piRange(lo, hi), pl.shotRange(lo, hi)
			inPI, inShot := pr.fits(sp), sr.fits(sp)
			switch {
			case inPI && sr.ok && !inShot:
				pi = true
			case inShot && !inPI, pr.ok && !inPI && !sr.ok:
				// the shot: its setpoint, or one pre-infusion cannot give
			case inPI && inShot:
				return -1, fmt.Sprintf("cannot tell the boundary at %.2f s: both segments' setpoints fit", s[i].T)
			case pr.ok && sr.ok:
				return -1, fmt.Sprintf("Pressure SP at %.2f s does not follow the profile", s[i].T)
			default:
				return -1, fmt.Sprintf("cannot tell the boundary at %.2f s: the profile's setpoints there are not known", s[i].T)
			}
		}
		if pi {
			lastPI, piLo, piHi = i, lo, hi
			continue
		}
		if sp := s[i].SP; sp != nil && pl.shotRange(lo, hi).ok && !pl.shotRange(lo, hi).fits(*sp) {
			return -1, fmt.Sprintf("Pressure SP at %.2f s does not follow the profile's shot segment", s[i].T)
		}
		if lastPI >= 0 {
			if sp := s[lastPI].SP; sp != nil && pl.piRange(piLo, piHi).ok && !pl.piRange(piLo, piHi).fits(*sp) {
				return -1, fmt.Sprintf("Pressure SP at %.2f s does not follow the profile's pre-infusion", s[lastPI].T)
			}
		}
		return i, ""
	}
	return -1, "the shot ended in pre-infusion"
}

// target returns the point a skip at n went to, the clock then lying in
// [lo, hi]; after is the first report after it, lone false when another
// skip comes before that report.
func (pl Plan) target(n, lo, hi float64, after Sample, lone bool) (float64, string) {
	if hi >= pl.tpi {
		return 0, fmt.Sprintf("a skip at %.2f s, at the end of pre-infusion: cannot tell the segment", n)
	}
	var cands []float64
	for _, q := range pl.pi {
		if q.t > lo && !slices.Contains(cands, q.t) {
			cands = append(cands, q.t)
			if q.t > hi {
				break
			}
		}
	}
	if len(cands) == 1 {
		return cands[0], ""
	}
	why := fmt.Sprintf("cannot tell which point the skip at %.2f s went to", n)
	dt := after.T - n
	if !lone || after.SP == nil || dt > NextWindow {
		return 0, why
	}
	var hits []float64
	for _, q := range cands {
		if pl.expect(q + dt).fits(*after.SP) {
			hits = append(hits, q)
		}
	}
	if len(hits) != 1 {
		return 0, why
	}
	return hits[0], ""
}
