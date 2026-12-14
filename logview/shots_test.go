package logview

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/brew"
)

// shotXML is a spec with the fields shots reads; names and offsets are
// invented.
const shotXML = `<cfg version="4"><values>
<value at="4" len="3" type="string">1:%</value>
<value at="7" len="6" export="Temperature PID1" type="float" unit="C"></value>
<value at="13" len="5" export="Pressure" type="float" unit="bar"></value>
<value at="19" len="5" export="Pressure SP" type="float" unit="bar"></value>
<value at="25" len="5" export="Volume" type="float" unit="ml"></value>
<value at="31" len="5" export="Flow rate" type="float" unit="ml/s"></value>
<value at="40" len="9" export="Selected profile" type="string"></value>
<value at="50" len="9" export="Profile 1" type="string"></value>
<value at="60" len="9" export="Profile 2" type="string"></value>
</values></cfg>
`

// shotRep is one synthetic report.
type shotRep struct {
	pump          byte
	mode          string
	temp, bar     float64
	sp            string // "" masks Pressure SP
	vol, flow     float64
	label, p1, p2 string
}

func (r shotRep) bytes() []byte {
	b := bytes.Repeat([]byte(" "), 289)
	b[0], b[288] = '{', '}'
	b[2] = r.pump
	copy(b[4:], r.mode)
	copy(b[7:], fmt.Sprintf("%6.2f", r.temp))
	copy(b[13:], fmt.Sprintf("%5.2f", r.bar))
	sp := "?????"
	if r.sp != "" {
		sp = fmt.Sprintf("%5s", r.sp)
	}
	copy(b[19:], sp)
	copy(b[25:], fmt.Sprintf("%5.0f", r.vol))
	copy(b[31:], fmt.Sprintf("%5.2f", r.flow))
	copy(b[40:], fmt.Sprintf("%9s", r.label))
	copy(b[50:], fmt.Sprintf("%9s", r.p1))
	copy(b[60:], fmt.Sprintf("%9s", r.p2))
	return b
}

// shotLog builds a capture: reports and notices at offsets in ms.
type shotLog struct {
	b  strings.Builder
	ms int
}

func (l *shotLog) line(ms int, data []byte) {
	fmt.Fprintf(&l.b, "{\"t\":%d,\"dir\":\"rx\",\"data\":%q}\n", ms, base64.StdEncoding.EncodeToString(append(data, '\r', '\n')))
	l.ms = ms
}

func (l *shotLog) ready() { l.line(l.ms+100, []byte("[READY]")) }

// idle adds n reports 250 ms apart in mode (pump - , or ? for STB).
func (l *shotLog) idle(n int, mode string) {
	for range n {
		r := shotRep{pump: '-', mode: mode, temp: 93, label: "TEST A", p1: "TEST A", p2: "TEST B"}
		if mode == "STB" {
			r.pump = '?'
		}
		l.line(l.ms+250, r.bytes())
	}
}

// shotSpec is a synthetic shot: the profile starts at start s, the
// pre-infusion ramps 1 -> 1.5 -> 2 bar at 0, 3 and 6 s, the shot segment
// from 9 bar falls to 6 over 10 s; skips are at the given times. Flow is
// 2 ml/s before the shot segment, then rises from 4 by 0.1 ml/s per
// second; volume counts the flow.
type shotSpec struct {
	start, end float64
	nexts      []float64
	label      string
	drop       [2]float64 // reports left out in [drop[0], drop[1])
	noSP       bool       // a flush
}

// shotProfile is the profile shotSpec plays.
func shotProfile() backup.Profile {
	p := func(t, b float64) backup.Point { return backup.Point{TimeS: &t, Bar: &b} }
	return backup.Profile{PI: []backup.Point{p(0, 1), p(3, 1.5), p(6, 2)}, Shot: []backup.Point{p(0, 9), p(10, 6)}, End: "stop"}
}

// shotMachine is a settings backup holding shotProfile in slot 1, in use.
func shotMachine() *backup.Machine {
	m := &backup.Machine{InUse: 1, Shared: backup.Shared{ExecutePI: true, ExecuteShot: true, FloodBar: 0.7}}
	m.Slots[0] = backup.Slot{Label: "TEST A", Profile: shotProfile()}
	m.Slots[1] = backup.Slot{Label: "TEST B", Empty: true}
	m.Slots[2] = backup.Slot{Empty: true}
	m.Slots[3] = backup.Slot{Empty: true}
	return m
}

// shot adds the reports of s, 250 ms apart from the next slot on, and
// its skips as [NEXT] notices.
func (l *shotLog) shot(s shotSpec) {
	t0 := l.ms + 250
	s0, k, vol := s.start, 0, 0.0
	piT := []float64{0, 3, 6}
	label := s.label
	if label == "" {
		label = "TEST A"
	}
	for i := 0; float64(i)*0.25 <= s.end+1e-9; i++ {
		tt := float64(i) * 0.25
		for k < len(s.nexts) && s.nexts[k] < tt {
			c := s.nexts[k] - s0
			for _, q := range piT {
				if q > c {
					s0 = s.nexts[k] - q
					break
				}
			}
			l.line(t0+int(s.nexts[k]*1000), []byte("[NEXT]"))
			k++
		}
		r := shotRep{pump: '*', mode: "PID", temp: 93 - tt/10, label: label, p1: "TEST A", p2: "TEST B"}
		c := tt - s0
		r.flow = 2
		switch {
		case s.noSP || tt < s.start:
			r.bar = 0.3
		case c < 6:
			r.sp = fmt.Sprintf("%.2f", 1+c/6)
			r.bar = 1 + c/6
		default:
			r.sp = fmt.Sprintf("%.2f", 9-0.3*(c-6))
			r.bar = 8
			r.flow = 4 + 0.1*(c-6)
		}
		if i > 0 {
			vol += r.flow * 0.25
		}
		r.vol = vol
		if tt >= s.drop[0] && tt < s.drop[1] {
			continue
		}
		l.line(t0+i*250, r.bytes())
	}
}

func (l *shotLog) shots(t *testing.T, m *backup.Machine, ready *ReadyTracker) []Shot {
	t.Helper()
	dir := t.TempDir()
	xml := filepath.Join(dir, "shot.xml")
	logp := filepath.Join(dir, "log.jsonl")
	if err := os.WriteFile(xml, []byte(shotXML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logp, []byte(l.b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	cat, err := LoadCatalog(xml)
	if err != nil {
		t.Fatal(err)
	}
	ld, err := loadAll([]string{logp}, cat)
	if err != nil {
		t.Fatal(err)
	}
	runs := findRuns(ld, brew.DefaultConfig(), time.Time{}, time.Time{})
	s := NewShots(runs, m, ready)
	for i := range ld.Entries {
		s.Entry(&ld.Entries[i])
	}
	return s.Shots()
}

func pnum(p *float64) string {
	if p == nil {
		return "nil"
	}
	return FormatNum(*p)
}

func TestShotsPlain(t *testing.T) {
	var l shotLog
	l.idle(8, "PID")
	l.ready()
	l.idle(8, "PID")
	l.shot(shotSpec{start: 1.1, end: 20})
	l.idle(8, "PID")
	l.shot(shotSpec{noSP: true, end: 5}) // a flush: not listed
	l.idle(8, "PID")
	got := l.shots(t, shotMachine(), nil)
	if len(got) != 1 {
		t.Fatalf("%d shots, want 1: %+v", len(got), got)
	}
	s := got[0]
	// The shot segment starts at 7.1 s: the report at 7.25; the volume
	// there is 2 ml/s for 7 s, then 4.01 for the last quarter second.
	checks := map[string][2]string{
		"pi_s":       {pnum(s.PIS), "7.25"},
		"pi_ml":      {pnum(s.PIML), "15"},
		"pi_gap_s":   {pnum(s.PIGapS), "0.25"},
		"main_s":     {pnum(s.MainS), "12.75"},
		"flow_start": {pnum(s.FlowStart), "4.104"},
		"bar_start":  {pnum(s.BarStart), "8"},
		"temp_start": {pnum(s.TempStart), "93"},
		"temp_end":   {pnum(s.TempEnd), "91"},
		"ready":      {s.Ready, "yes"},
		"ready_s":    {pnum(s.ReadyS), "2.25"},
		"profile":    {s.Profile, "TEST A"},
	}
	for k, c := range checks {
		if c[0] != c[1] {
			t.Errorf("%s = %s, want %s", k, c[0], c[1])
		}
	}
	// The last 2 s: flow 5.115 ... 5.29.
	if s.FlowEnd == nil || *s.FlowEnd < 5.15 || *s.FlowEnd > 5.25 || s.FlowRise == nil || *s.FlowRise < 1 {
		t.Errorf("flow end %s rise %s", pnum(s.FlowEnd), pnum(s.FlowRise))
	}
	if len(s.Skips) != 0 || len(s.Notes) != 0 {
		t.Errorf("skips %v notes %v", s.Skips, s.Notes)
	}
}

func TestShotsSkips(t *testing.T) {
	var l shotLog
	l.idle(4, "PID")
	l.shot(shotSpec{start: 1.1, end: 12, nexts: []float64{2.6}})
	l.idle(24, "PID")
	l.shot(shotSpec{start: 1.1, end: 12, nexts: []float64{2.6, 3.1}})
	l.idle(4, "PID")
	got := l.shots(t, shotMachine(), nil)
	if len(got) != 2 {
		t.Fatalf("%d shots", len(got))
	}
	one, two := got[0], got[1]
	if fmt.Sprint(one.Skips) != "[2.6]" || pnum(one.PIS) != "5.75" {
		t.Errorf("one skip: skips %v pi_s %s notes %v", one.Skips, pnum(one.PIS), one.Notes)
	}
	if fmt.Sprint(two.Skips) != "[2.6 3.1]" || pnum(two.PIS) != "3.25" {
		t.Errorf("two skips: skips %v pi_s %s notes %v", two.Skips, pnum(two.PIS), two.Notes)
	}
}

func TestShotsEmptyPhases(t *testing.T) {
	for name, tc := range map[string]struct {
		spec shotSpec
		m    *backup.Machine
		note string
	}{
		"ends in PI":  {shotSpec{start: 1.1, end: 5}, shotMachine(), "the shot ended in pre-infusion"},
		"mismatch":    {shotSpec{start: 1.1, end: 20, label: "TEST B"}, shotMachine(), `the shot ran profile "TEST B"; the backup's profile in use is "TEST A" (slot 1)`},
		"no settings": {shotSpec{start: 1.1, end: 20}, nil, ""},
	} {
		var l shotLog
		l.idle(4, "PID")
		l.shot(tc.spec)
		l.idle(4, "PID")
		got := l.shots(t, tc.m, nil)
		if len(got) != 1 {
			t.Fatalf("%s: %d shots", name, len(got))
		}
		s := got[0]
		if s.PIS != nil || s.PIML != nil || s.MainS != nil || s.FlowStart != nil || s.BarEnd != nil {
			t.Errorf("%s: phase columns set: %+v", name, s)
		}
		if s.TempStart == nil || s.TempEnd == nil {
			t.Errorf("%s: temperatures empty", name)
		}
		if note := strings.Join(s.Notes, "; "); !strings.Contains(note, tc.note) || tc.note == "" && strings.Contains(note, "phase") {
			t.Errorf("%s: notes %q, want %q", name, note, tc.note)
		}
	}
}

// A gap at the boundary: pi_s is the first report after it, pi_gap_s
// says how long the gap was.
func TestShotsGap(t *testing.T) {
	var l shotLog
	l.idle(4, "PID")
	l.shot(shotSpec{start: 1.1, end: 20, drop: [2]float64{6.9, 7.6}})
	l.idle(4, "PID")
	s := l.shots(t, shotMachine(), nil)[0]
	if pnum(s.PIS) != "7.75" || pnum(s.PIGapS) != "1" {
		t.Errorf("pi_s %s gap %s notes %v", pnum(s.PIS), pnum(s.PIGapS), s.Notes)
	}
}

func TestShotsReady(t *testing.T) {
	for name, tc := range map[string]struct {
		build func(*shotLog)
		ready string
		note  string
	}{
		"none": {func(l *shotLog) { l.idle(8, "PID") }, "", "ready: no [READY] or mode change in the input"},
		"eco":  {func(l *shotLog) { l.idle(4, "PID"); l.ready(); l.idle(4, "ECO"); l.idle(4, "PID") }, "no", ""},
		"standby": {func(l *shotLog) {
			l.idle(4, "PID")
			l.ready()
			l.idle(4, "STB")
			l.idle(4, "PID")
		}, "no", ""},
		"damaged line": {func(l *shotLog) {
			l.idle(4, "PID")
			l.ready()
			l.line(l.ms+250, []byte("{ -1PID09"))
			l.idle(4, "PID")
		}, "yes", ""},
		"gap": {func(l *shotLog) {
			l.idle(4, "PID")
			l.ready()
			l.ms += 90_000
			l.idle(4, "PID")
		}, "", "ready: a gap of 90"},
	} {
		var l shotLog
		tc.build(&l)
		l.shot(shotSpec{start: 1.1, end: 10})
		l.idle(4, "PID")
		s := l.shots(t, nil, nil)[0]
		if s.Ready != tc.ready || (s.ReadyS != nil) != (tc.ready == "yes") {
			t.Errorf("%s: ready %q %s, want %q", name, s.Ready, pnum(s.ReadyS), tc.ready)
		}
		if note := strings.Join(s.Notes, "; "); !strings.Contains(note, tc.note) || tc.note == "" && note != "" {
			t.Errorf("%s: notes %q, want %q", name, note, tc.note)
		}
	}
}

// The ready state carries over from a tracker that read the input
// before.
func TestShotsReadyCarried(t *testing.T) {
	var before shotLog
	before.idle(4, "PID")
	before.ready()
	before.idle(4, "PID")
	var r ReadyTracker
	if r.Touched() {
		t.Fatal("touched before any entry")
	}
	for _, e := range before.entries(t) {
		r.Entry(&e)
	}
	if !r.Touched() {
		t.Fatal("not touched by a [READY]")
	}
	var l shotLog
	l.ms = before.ms
	l.shot(shotSpec{start: 1.1, end: 10})
	l.idle(4, "PID")
	s := l.shots(t, nil, &r)[0]
	if s.Ready != "yes" || pnum(s.ReadyS) != "1.25" {
		t.Errorf("ready %q %s, notes %v", s.Ready, pnum(s.ReadyS), s.Notes)
	}
}

// entries decodes the log.
func (l *shotLog) entries(t *testing.T) []Entry {
	t.Helper()
	dir := t.TempDir()
	xml, logp := filepath.Join(dir, "shot.xml"), filepath.Join(dir, "log.jsonl")
	_ = os.WriteFile(xml, []byte(shotXML), 0o600)
	_ = os.WriteFile(logp, []byte(l.b.String()), 0o600)
	cat, err := LoadCatalog(xml)
	if err != nil {
		t.Fatal(err)
	}
	ld, err := loadAll([]string{logp}, cat)
	if err != nil {
		t.Fatal(err)
	}
	return ld.Entries
}
