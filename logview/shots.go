package logview

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/brew"
	"github.com/thomasbach-dev/medewi/leva"
	"github.com/thomasbach-dev/medewi/shotphase"
)

const (
	// PhaseWindow is the span at each end of the main phase over which
	// flow and pressure are averaged (s): it evens out single samples and
	// the lag of the flow estimate.
	PhaseWindow = 2.0
	// phaseWindowMin is how many values such a window needs: half of what
	// 2 s of reports at about 4/s give.
	phaseWindowMin = 4
	// ReadyGap is the longest pause in the reports across which a
	// [READY] still counts: a longer one may hide eco, standby or a
	// power-off.
	ReadyGap = 60 * time.Second
)

// The report fields shots reads by name, as the vendor XML exports them.
const (
	fieldSelected = "Selected profile"
	fieldSlot     = "Profile %d"
)

// Shot sums up one shot. A nil number is unknown: the data do not
// support it.
type Shot struct {
	Run     Run
	Profile string // the label of the profile the reports name; "" when they name none
	// PIS is the run time of the first report of the shot segment, PIGapS
	// the time since the report before it, PIML the volume at it.
	PIS, PIGapS, PIML *float64
	Skips             []float64 // run times of the [NEXT] notices
	// MainS is the main phase's length; the flow and pressure are means
	// over its first and last PhaseWindow.
	MainS                        *float64
	FlowStart, FlowEnd, FlowRise *float64
	BarStart, BarEnd             *float64
	TempStart, TempEnd           *float64 // first and last report of the shot
	Ready                        string   // "yes", "no", "" when unknown
	ReadyS                       *float64 // time from the [READY] to the shot's first report
	Notes                        []string // why columns are empty
}

// ReadyTracker follows the machine's READY over an input: set by a
// [READY] notice, cleared by a report out of mode PID (eco, cold,
// standby, ...), unknown after a pause in the reports longer than
// ReadyGap or a report whose mode does not decode. The zero value is
// unknown, having seen nothing.
type ReadyTracker struct {
	state   string // "yes", "no", "" unknown
	why     string // why it is unknown
	at      time.Duration
	last    time.Duration
	tl      int
	seen    bool // a report was seen
	touched bool
}

// Touched reports whether an entry decided the state: a [READY], a
// report that clears it, or a gap. Before that the state is unknown
// for want of input.
func (r *ReadyTracker) Touched() bool { return r.touched }

// Entry follows e.
func (r *ReadyTracker) Entry(e *Entry) {
	t, tl := PointOf(e).at(), timeline(e.HasWall, e.Source)
	switch {
	case e.Kind == KindNotice && string(e.Raw) == "[READY]":
		r.state, r.at, r.why, r.touched = "yes", t, "", true
	case e.Kind == KindReport:
		if r.seen && (tl != r.tl || t-r.last > ReadyGap) {
			r.state, r.touched = "", true
			r.why = "a gap of " + seconds(t-r.last) + " s in the reports before the shot"
			if tl != r.tl {
				r.why = "the input before the shot is another capture"
			}
		}
		r.seen, r.tl, r.last = true, tl, t
		if e.Record == nil {
			return // a damaged line says nothing about the mode
		}
		if pumpByte(e) == '?' {
			r.state, r.why, r.touched = "no", "", true
			return
		}
		v, ok := FieldOf(e, "mode")
		switch {
		case !ok || v.Str == nil:
			r.state, r.why, r.touched = "", "a report without a readable mode", true
		case strings.TrimSpace(*v.Str) != "PID":
			r.state, r.why, r.touched = "no", "", true
		}
	}
}

// result is the state at t: yes with the time since the [READY], no, or
// unknown with why.
func (r *ReadyTracker) result(t time.Duration) (state string, since *float64, why string) {
	switch {
	case r.state == "yes":
		s := (t - r.at).Seconds()
		return "yes", &s, ""
	case r.state == "no":
		return "no", nil, ""
	case !r.touched:
		return "", nil, "no [READY] or mode change in the input"
	}
	return "", nil, r.why
}

// shotData is what Shots collects of one shot.
type shotData struct {
	samples  []brew.Sample
	ts       []float64
	nexts    []float64
	label    string
	slots    [4]*string
	ready    string
	readyS   *float64
	readyWhy string
}

// Shots sums up the shots of an input, entry by entry, as RunStats does:
// a second pass after the RunFinder.
type Shots struct {
	runs    []Run
	sel     *Selector
	data    map[*Run]*shotData
	machine *backup.Machine
	ready   *ReadyTracker
}

// NewShots returns Shots for the runs of kind shot among runs (as
// RunFinder.Runs returns them). m is the settings the shots ran with, nil
// when not given; ready is the READY state before the input, nil for
// none known.
func NewShots(runs []Run, m *backup.Machine, ready *ReadyTracker) *Shots {
	s := &Shots{machine: m, ready: ready, data: map[*Run]*shotData{}}
	if s.ready == nil {
		s.ready = &ReadyTracker{}
	}
	var ns []int
	for _, r := range runs {
		if r.Kind == RunShot {
			s.runs = append(s.runs, r)
			ns = append(ns, r.N)
		}
	}
	s.sel = NewSelector(s.runs, Selection{Runs: ns})
	for i := range s.runs {
		s.data[&s.runs[i]] = &shotData{}
	}
	return s
}

// Entry takes e: every entry follows READY; a shot's reports and [NEXT]
// notices are kept.
func (s *Shots) Entry(e *Entry) {
	s.ready.Entry(e)
	if len(s.runs) == 0 || e.Kind != KindReport && e.Kind != KindNotice {
		return
	}
	row, ok := s.sel.Select(e)
	if !ok || row.Run == nil {
		return
	}
	d := s.data[row.Run]
	t := row.RunT.Seconds()
	if e.Kind == KindNotice {
		if string(e.Raw) == "[NEXT]" {
			d.nexts = append(d.nexts, t)
		}
		return
	}
	if e.Record == nil {
		return
	}
	if len(d.samples) == 0 {
		d.ready, d.readyS, d.readyWhy = s.ready.result(PointOf(e).at())
		d.label = recordLabel(*e.Record, fieldSelected)
		for k := range d.slots {
			if _, ok := e.Record.Field(fmt.Sprintf(fieldSlot, k+1)); ok {
				l := recordLabel(*e.Record, fmt.Sprintf(fieldSlot, k+1))
				d.slots[k] = &l
			}
		}
	}
	d.samples = append(d.samples, brew.SampleFrom(*e.Record, e.Raw, time.Time{}))
	d.ts = append(d.ts, t)
}

// recordLabel is a profile label of rec, decoded as a backup's label is;
// "" when the spec lacks the field, it is masked or empty.
func recordLabel(rec leva.Record, name string) string {
	f, ok := rec.Field(name)
	if !ok {
		return ""
	}
	l := backup.Label([]byte(f.Raw))
	if strings.Trim(l, "?") == "" {
		return ""
	}
	return l
}

// Shots returns the summaries, in run order.
func (s *Shots) Shots() []Shot {
	out := make([]Shot, 0, len(s.runs))
	for i := range s.runs {
		out = append(out, s.summary(&s.runs[i]))
	}
	return out
}

func (s *Shots) summary(r *Run) Shot {
	d := s.data[r]
	sh := Shot{Run: *r, Profile: d.label, Skips: d.nexts, Ready: d.ready, ReadyS: d.readyS}
	if d.readyWhy != "" {
		sh.Notes = append(sh.Notes, "ready: "+d.readyWhy)
	}
	n := len(d.samples)
	if n == 0 {
		sh.Notes = append(sh.Notes, "no decoded report in the shot")
		return sh
	}
	sh.TempStart = d.samples[0].Temp
	if !r.Truncated {
		sh.TempEnd = d.samples[n-1].Temp
	} else {
		sh.Notes = append(sh.Notes, "the shot is cut: no end values")
	}
	if s.machine == nil {
		return sh
	}
	b, why := s.boundary(d)
	if why != "" {
		sh.Notes = append(sh.Notes, why)
		return sh
	}
	tb := d.ts[b]
	sh.PIS = &tb
	gap := round3(tb - d.ts[b-1])
	sh.PIGapS = &gap
	if v0, v := d.samples[0].Volume, d.samples[b].Volume; v0 != nil && v != nil && *v >= *v0 {
		sh.PIML = v
	}
	tl := d.ts[n-1]
	if tl-tb < PhaseWindow {
		sh.Notes = append(sh.Notes, fmt.Sprintf("main phase shorter than %g s: no flow or pressure", PhaseWindow))
		if !r.Truncated {
			m := round3(tl - tb)
			sh.MainS = &m
		}
		return sh
	}
	in := func(lo, hi float64) func(float64) bool {
		return func(t float64) bool { return t >= lo && t < hi }
	}
	start := in(tb, tb+PhaseWindow)
	sh.FlowStart = d.mean(start, func(x brew.Sample) *float64 { return x.Flow })
	sh.BarStart = d.mean(start, func(x brew.Sample) *float64 { return x.Pressure })
	if r.Truncated {
		return sh
	}
	m := round3(tl - tb)
	sh.MainS = &m
	end := func(t float64) bool { return t > tl-PhaseWindow && t <= tl }
	sh.FlowEnd = d.mean(end, func(x brew.Sample) *float64 { return x.Flow })
	sh.BarEnd = d.mean(end, func(x brew.Sample) *float64 { return x.Pressure })
	if sh.FlowStart != nil && sh.FlowEnd != nil {
		v := round3(*sh.FlowEnd - *sh.FlowStart)
		sh.FlowRise = &v
	}
	return sh
}

// boundary finds the first report of the shot segment with the settings;
// why says why there is none.
func (s *Shots) boundary(d *shotData) (int, string) {
	m := s.machine
	if m.InUse < 1 || m.InUse > len(m.Slots) {
		return -1, "the backup has no profile in use"
	}
	slot := m.Slots[m.InUse-1]
	switch {
	case d.label == "":
		return -1, "the reports name no profile"
	case d.label != slot.Label:
		return -1, fmt.Sprintf("the shot ran profile %q; the backup's profile in use is %q (slot %d)", d.label, slot.Label, m.InUse)
	}
	for k, l := range d.slots {
		if l != nil && *l != m.Slots[k].Label {
			return -1, fmt.Sprintf("profile slot %d is %q in the reports, %q in the backup", k+1, *l, m.Slots[k].Label)
		}
	}
	pl, err := shotphase.NewPlan(slot.Profile, m.Shared)
	if err != nil {
		return -1, err.Error()
	}
	smp := make([]shotphase.Sample, len(d.samples))
	for i, x := range d.samples {
		smp[i] = shotphase.Sample{T: d.ts[i], SP: x.PressureSP}
	}
	return pl.Boundary(smp, d.nexts)
}

// mean is the mean of the values get gives for the samples at times keep
// holds; nil with fewer than phaseWindowMin values.
func (d *shotData) mean(keep func(float64) bool, get func(brew.Sample) *float64) *float64 {
	sum, n := 0.0, 0
	for i, x := range d.samples {
		if v := get(x); v != nil && keep(d.ts[i]) {
			sum += *v
			n++
		}
	}
	if n < phaseWindowMin {
		return nil
	}
	v := round3(sum / float64(n))
	return &v
}

func round3(v float64) float64 { return math.Round(v*1000) / 1000 }
