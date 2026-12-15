package backup

import (
	"bytes"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/thomasbach-dev/medewi/backup/backuptest"
)

// settable32 lists the paths of the 3.2 layout an apply can set, each
// once: an entry with a path, not a guess, with a byte in the checksum
// region.
func settable32(t *testing.T, img []byte) []string {
	t.Helper()
	l, _ := LayoutFor("3.2")
	var out []string
	for _, e := range l.At(img) {
		if e.MCuPath == "" || e.Confidence == "guess" || e.Offset+e.Width() <= l.Checksum.From ||
			e.Offset >= l.Checksum.To || slices.Contains(out, e.MCuPath) {
			continue
		}
		out = append(out, e.MCuPath)
	}
	return out
}

// fullImage32 is Image32 with a value in every settable entry, chosen per
// type so that each kind of value turns up: unset entries with a Sub,
// times with and without tenths, every kind of Ramp & Soak target, words
// stored as numbers, switches on and off, scaled values.
func fullImage32() []byte {
	l, _ := LayoutFor("3.2")
	img := backuptest.Image32()
	for i, e := range l.At(img) {
		if e.MCuPath == "" || e.Offset+e.Width() <= l.Checksum.From || e.Offset >= l.Checksum.To {
			continue
		}
		var raw uint32
		switch {
		case l.Switches[e.MCuPath]:
			raw = uint32(i % 2)
		case e.Type == "mmss16":
			raw = []uint32{0, 25, 2100, 59990, 1}[i%5]
		case e.Type == "target16":
			raw = []uint32{0, 1, 42, 102, 1203, 103}[i%6]
		case e.Type == "angle8":
			raw = []uint32{0, 88, 180}[i%3]
		case e.Sub > 0:
			raw = []uint32{0, e.Sub, e.Sub + 33}[i%3]
		case e.Width() == 1:
			raw = uint32(i*7) % 256
		default:
			raw = uint32(i*131) % 65536
		}
		for b := 0; b < e.Width(); b++ {
			img[e.Offset+b] = byte(raw >> (8 * b))
		}
	}
	return img
}

// roundTrips sets every value of the form into a copy of img and
// reports each one that does not leave the image as it was.
func roundTrips(t *testing.T, l Layout, img []byte, vals []FormValue) {
	t.Helper()
	all := slices.Clone(img)
	for _, v := range vals {
		one := slices.Clone(img)
		if _, err := l.Set(one, v.Path, v.Value); err != nil {
			t.Errorf("Set(%q, %q): %v", v.Path, v.Value, err)
			continue
		}
		if !bytes.Equal(one, img) {
			t.Errorf("Set(%q, %q) changed the image", v.Path, v.Value)
		}
		_, _ = l.Set(all, v.Path, v.Value)
	}
	if !bytes.Equal(all, img) {
		t.Error("the whole form changed the image")
	}
	if err := l.CheckOrder(img, all); err != nil {
		t.Errorf("CheckOrder: %v", err)
	}
}

func TestApplyFormRoundTrip(t *testing.T) {
	l, _ := LayoutFor("3.2")
	img := fullImage32()
	vals, notes := l.ApplyForm(nil, img, "")
	if len(notes) != 0 {
		t.Errorf("notes: %q", notes)
	}
	want := settable32(t, img)
	var got []string
	for _, v := range vals {
		got = append(got, v.Path)
	}
	if !slices.Equal(got, want) {
		t.Errorf("paths %d, want %d:\n%q\n%q", len(got), len(want), got, want)
	}
	t.Logf("%d settable paths", len(vals))
	roundTrips(t, l, img, vals)
	byPath := map[string]string{}
	for _, v := range vals {
		byPath[v.Path] = v.Value
	}
	// A sample of the kinds of value.
	for path, kinds := range map[string][]string{
		"Warm-Up/1/Time":                    {"00m:00s", "00m:02.5s", "03m:30s", "99m:59s", "00m:00.1s"},
		"PID 1/Ramp&Soak/Warm-Up/1/Target":  {"-", "PID", "40%", "100%", "110.0°", "0.0°"},
		"Profiles/Edit/1/Edit PI.../1/Time": {"-", "0.0", "3.3"},
		"Warm-Up/1/PumpPwr":                 {"0°", "88°", "180°"},
	} {
		if v, ok := byPath[path]; !ok || !slices.Contains(kinds, v) {
			t.Errorf("%s = %q, want one of %q", path, v, kinds)
		}
	}
}

// TestApplyFormRandom: on random images, every value written round-trips
// and every settable path is either written or named in a note.
func TestApplyFormRandom(t *testing.T) {
	l, _ := LayoutFor("3.2")
	for seed := range uint64(50) {
		r := rand.New(rand.NewPCG(seed, 108))
		img := backuptest.Image32()
		for i := l.Checksum.From; i < l.Checksum.To; i++ {
			img[i] = byte(r.IntN(256))
		}
		vals, notes := l.ApplyForm(nil, img, "")
		roundTrips(t, l, img, vals)
		for _, p := range settable32(t, img) {
			listed := slices.ContainsFunc(vals, func(v FormValue) bool { return v.Path == p })
			noted := slices.ContainsFunc(notes, func(n string) bool { return strings.HasPrefix(n, p+":") })
			if listed == noted {
				t.Errorf("seed %d: %s listed %v, noted %v", seed, p, listed, noted)
			}
		}
	}
}

func TestApplyFormLeftOut(t *testing.T) {
	l, _ := LayoutFor("3.2")
	img := backuptest.Image32()
	pump := profileBase32 + slotPI32 + 2 // slot 1, PI point 1 pressure: Sub 181
	img[pump] = 5
	img[warmUpFlush32+4] = 200                        // flush 1 pump power: no phase angle
	img[warmUpEnd32], img[warmUpEnd32+1] = 0xFF, 0xFF // longer than 99m:59s
	vals, notes := l.ApplyForm(nil, img, "")
	for _, p := range []string{"Profiles/Edit/1/Edit PI.../1/Pump", "Warm-Up/1/PumpPwr", "Warm-Up/End"} {
		if slices.ContainsFunc(vals, func(v FormValue) bool { return v.Path == p }) {
			t.Errorf("%s is listed", p)
		}
		if !slices.ContainsFunc(notes, func(n string) bool { return strings.HasPrefix(n, p+": ") }) {
			t.Errorf("no note for %s in %q", p, notes)
		}
	}
	if len(notes) != 3 {
		t.Errorf("notes %q, want 3", notes)
	}
}

// Entries outside the checksum region (the state block's setpoints),
// guesses and entries without a path are not listed; a path two entries
// share is listed once, with the value of the entry Set writes.
func TestApplyFormSelection(t *testing.T) {
	l, _ := LayoutFor("3.2")
	img := backuptest.Image32()
	img[profileBase32+slotTrackFlow32] = 35
	img[profileBase32+slotTrackS32] = 45
	vals, _ := l.ApplyForm(nil, img, "")
	for _, v := range vals {
		if strings.HasPrefix(v.Path, "PID 1/Setpoint") || strings.HasPrefix(v.Path, "PID 2/Setpoint") {
			t.Errorf("state block entry %s listed", v.Path)
		}
	}
	var track []string
	for _, v := range vals {
		if v.Path == "Profiles/Edit/1/Track" {
			track = append(track, v.Value)
		}
	}
	if !slices.Equal(track, []string{"3.5"}) {
		t.Errorf("Track: %q, want [3.5] (the flow)", track)
	}
}

// A value already outside its range is listed, and applying it again is
// no change, which the range check lets through.
func TestApplyFormOutOfRange(t *testing.T) {
	l, _ := LayoutFor("3.2")
	img := backuptest.Image32()
	img[limit32] = 50 // 5.0 g, the menu offers 0.2-1.0
	img[inUse32] = 0  // not a slot
	vals, notes := l.ApplyForm(nil, img, "Profiles/")
	if len(notes) != 0 {
		t.Errorf("notes %q", notes)
	}
	want := map[string]string{"Profiles/Limit": "5.0", "Profiles/Use": "0"}
	for _, v := range vals {
		if w, ok := want[v.Path]; ok {
			if v.Value != w {
				t.Errorf("%s = %q, want %q", v.Path, v.Value, w)
			}
			delete(want, v.Path)
		}
		if !strings.HasPrefix(v.Path, "Profiles/") {
			t.Errorf("%s does not start with the prefix", v.Path)
		}
	}
	if len(want) != 0 {
		t.Errorf("not listed: %v", want)
	}
	roundTrips(t, l, img, vals)
}

// The order is the MCu's menu; paths the MCu lacks come after, in the
// image's order.
func TestApplyFormOrder(t *testing.T) {
	l, _ := LayoutFor("3.2")
	img := backuptest.Image32()
	vals, _ := l.ApplyForm(nil, img, "Eco/")
	if len(vals) != 2 || vals[0].Path != "Eco/Eco" || vals[1].Path != "Eco/Standby" {
		t.Errorf("without MCu: %+v", vals)
	}
	u := ParseMCu([]string{
		backuptest.Cell(0, "Eco..."),
		backuptest.Cell(1, "Standby     90"),
		backuptest.Cell(1, "Eco         45"),
		backuptest.Cell(0, "Cancel"),
	})
	vals, _ = l.ApplyForm(u, img, "Eco/")
	if len(vals) != 2 || vals[0].Path != "Eco/Standby" || vals[1].Path != "Eco/Eco" {
		t.Errorf("with MCu: %+v", vals)
	}
	vals, _ = l.ApplyForm(u, img, "")
	if vals[0].Path != "Eco/Standby" || vals[1].Path != "Eco/Eco" {
		t.Errorf("with MCu, all: %+v", vals[:2])
	}
}

func TestWriteApplyForm(t *testing.T) {
	for _, c := range []struct {
		vals []FormValue
		want string
	}{
		{nil, "{}\n"},
		{
			[]FormValue{{"PID 1/Ramp&Soak/Warm-Up/1/Target", "110.0°"}, {"Eco/Eco", "45"}, {`a"b`, "<1>"}},
			"{\n  \"PID 1/Ramp&Soak/Warm-Up/1/Target\": \"110.0°\",\n  \"Eco/Eco\": \"45\",\n  \"a\\\"b\": \"<1>\"\n}\n",
		},
	} {
		var b bytes.Buffer
		if err := WriteApplyForm(&b, c.vals); err != nil {
			t.Fatal(err)
		}
		if b.String() != c.want {
			t.Errorf("got\n%s\nwant\n%s", b.String(), c.want)
		}
	}
}

// The settings file writes the menu's forms: times as the menu with
// tenths, words, "-" where the menu shows it, on and off for switches.
// A switch at another value than 0 or 1 is left out with a note.
func TestApplyFormMenuForms(t *testing.T) {
	l, _ := LayoutFor("3.2")
	img := backuptest.Image32()
	img[warmUpEnd32] = 25                                 // 2.5 s
	img[warmUpFlush32], img[warmUpFlush32+1] = 0x35, 0x08 // 03m:30.1s
	img[warmUpFlush32+2] = 20                             // 2 s
	img[warmUpSignal32] = 2                               // LED
	img[profileBase32+slotEnd32] = 1                      // slot 1: SUSTAIN
	img[executePI32] = 1
	img[executeShot32] = 0
	img[dropEndsPI32] = 2 // no switch value
	vals, notes := l.ApplyForm(nil, img, "")
	want := map[string]string{
		"Warm-Up/End": "00m:02.5s", "Warm-Up/1/Time": "03m:30.1s", "Warm-Up/1/Duration": "00m:02s",
		"Warm-Up/Signal": "LED", "Profiles/Edit/1/End": "SUSTAIN",
		"Profiles/Execute PI": "on", "Profiles/Execute shot": "off", "PID 1/Ramp&Soak/Warm-Up/Enabled": "off",
		"Profiles/Edit/1/PID 2": "-", "Profiles/Edit/1/Track": "-", "PID 1/SP User 2": "-", "Warm-Up/Vent/Duration": "-",
		"Profiles/Flood/PumpPwr": "0",
	}
	for _, v := range vals {
		if w, ok := want[v.Path]; ok {
			if v.Value != w {
				t.Errorf("%s = %q, want %q", v.Path, v.Value, w)
			}
			delete(want, v.Path)
		}
	}
	if len(want) != 0 {
		t.Errorf("not listed: %v", want)
	}
	if slices.ContainsFunc(vals, func(v FormValue) bool { return v.Path == "Profiles/Drop ends PI" }) {
		t.Error("Drop ends PI at raw 2 is listed")
	}
	if !slices.Equal(notes, []string{"Profiles/Drop ends PI: raw 2 at 0x04fc is no value the menu sets; left out"}) {
		t.Errorf("notes %q", notes)
	}
	roundTrips(t, l, img, vals)
}
