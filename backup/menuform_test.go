package backup

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/thomasbach-dev/medewi/backup/backuptest"
)

// encodeBefore is Encode as it was before the menu's forms: Entry.Encode
// with the old time form. Entry.Encode is unchanged for every other type.
func encodeBefore(e Entry, value string) (uint32, error) {
	if e.Type == "mmss16" {
		return encodeMMSSBefore(strings.TrimSpace(value))
	}
	return e.Encode(value)
}

// formCorpus is a set of values to try on every entry: each kind of
// value the encoders take or refuse, near misses included.
func formCorpus() []string {
	c := []string{
		"", " ", "0", "1", "2", "3", "4", "255", "-1", "-5°", "1.5", "0.0", "0.1", "1.0", "93.3", "93.3°", "3.3b",
		"-", " - ", "-°", "-b", "-s", "-ml/s", "--", "- 1", "-.", "-0",
		"STOP", "stop", "Stop", "SUSTAIN", "sustain", "SUSTAINED", "FULL POWER", "full power", "Full Power",
		"FULL  POWER", "FULLPOWER", "FULL_POWER", " SUSTAIN ", "STOP1", "1 STOP",
		"BUZZER", "buzzer", "LED", "led", "BUZZ+LED", "buzz+led", "BUZZ + LED", "BUZZ", "LEDS", "OFF", "off", "Off", "on", "ON", " on ", "onn", "/",
		"PID", "pid", "40%", "100%", "101%", "110.0°", "105.5C", "0°", "88°", "88", "180°", "181",
		"4.7ML/S", "abc", "1e1", "0x10",
		"2.5s", "2.5", "90s", "5999s", "5999.5s", "6000s",
	}
	return append(c, timeCorpus()...)
}

// TestOldFormsUnchanged: on every settable entry of the 3.2 layout, every
// value Encode took before gives the same raw value, and every value it
// refused is still refused, but for the menu's forms: "-" where the
// layout lists it in Unset, a word of the entry, a time with tenths in
// minutes and seconds.
func TestOldFormsUnchanged(t *testing.T) {
	l, _ := LayoutFor("3.2")
	img := fullImage32()
	seen := map[string]bool{}
	var newForms int
	for _, e := range l.At(img) {
		if e.MCuPath == "" || e.Confidence == "guess" || e.Offset+e.Width() <= l.Checksum.From || e.Offset >= l.Checksum.To {
			continue
		}
		key := fmt.Sprintf("%s|%v|%d|%s", e.Type, e.Scale, e.Sub, e.MCuPath)
		if seen[key] {
			continue
		}
		seen[key] = true
		_, v, _ := e.Decode(img)
		for _, s := range append(formCorpus(), e.Format(v)) {
			before, errBefore := encodeBefore(e, s)
			now, errNow := l.encode(e, s)
			switch {
			case errBefore == nil && (errNow != nil || now != before):
				t.Errorf("%s: %q gave %d, now %d, %v", e.MCuPath, s, before, now, errNow)
			case errBefore != nil && errNow == nil:
				isNew := l.Unset[e.MCuPath] && IsUnset(strings.TrimSpace(s)) ||
					slices.ContainsFunc(l.words(e.MCuPath), func(w string) bool { return w != "" && strings.EqualFold(w, strings.TrimSpace(s)) }) ||
					e.Type == "mmss16" && tenthsTime(s)
				if !isNew {
					t.Errorf("%s: %q was refused, now %d", e.MCuPath, s, now)
				}
				newForms++
			}
		}
	}
	if newForms == 0 {
		t.Error("no new form was taken")
	}
}

// The menu's forms and the raw values they stand for.
func TestLayout32MenuForms(t *testing.T) {
	l, _ := LayoutFor("3.2")
	for _, c := range []struct {
		path string
		in   []string
		want uint32
	}{
		// Unset: the menu shows raw 0 as "-", with its unit ("-°").
		{"Profiles/Flood/Pressure", []string{"-", " - ", "-b", "-bar"}, 0},
		{"Profiles/Edit/1/PID 1", []string{"-", "-°"}, 0},
		{"Profiles/Edit/4/PID 1", []string{"-", "-°"}, 0},
		{"Profiles/Edit/2/PID 2", []string{"-", "-°"}, 0},
		{"Profiles/Edit/1/Resize PI", []string{"-", "-b"}, 0},
		{"Profiles/Edit/3/Resize S", []string{"-"}, 0},
		{"Profiles/Edit/4/Track", []string{"-", "-ml/s"}, 0},
		{"Profiles/Edit/1/Cue", []string{"-", "-s"}, 0},
		{"Profiles/Edit/2/Edit PI.../Wait", []string{"-"}, 0},
		{"Profiles/Edit/4/Edit PI.../Repeat", []string{"-"}, 0},
		{"PID 1/SP User 1", []string{"-", "-°"}, 0},
		{"PID 1/SP User 3", []string{"-"}, 0},
		{"Warm-Up/Vent/Duration", []string{"-", "-s"}, 0},
		// End: 0 STOP, 1 SUSTAIN, 2 FULL POWER; any case.
		{"Profiles/Edit/1/End", []string{"STOP", "stop", "Stop", " STOP "}, 0},
		{"Profiles/Edit/2/End", []string{"SUSTAIN", "sustain"}, 1},
		{"Profiles/Edit/4/End", []string{"FULL POWER", "full power", "Full Power"}, 2},
		// Switches: 1 on, 0 off; any case.
		{"Profiles/Execute PI", []string{"on", "ON", "On", " on ", "1"}, 1},
		{"Profiles/Execute PI", []string{"off", "OFF", "Off", "0"}, 0},
		{"Profiles/Execute shot", []string{"on"}, 1},
		{"Profiles/Execute shot", []string{"off"}, 0},
		{"Profiles/Drop ends PI", []string{"on"}, 1},
		{"Profiles/Drop ends PI", []string{"off"}, 0},
		{"PID 1/Ramp&Soak/Warm-Up/Enabled", []string{"on"}, 1},
		{"PID 1/Ramp&Soak/Warm-Up/Enabled", []string{"off"}, 0},
		// Warm-Up/Signal: 1 BUZZER, 2 LED, 3 BUZZ+LED.
		{"Warm-Up/Signal", []string{"BUZZER", "buzzer"}, 1},
		{"Warm-Up/Signal", []string{"LED", "led"}, 2},
		{"Warm-Up/Signal", []string{"BUZZ+LED", "buzz+led"}, 3},
	} {
		e, ok := l.entry(zeroImage(), c.path)
		if !ok {
			t.Fatalf("no entry for %s", c.path)
		}
		for _, in := range c.in {
			if got, err := l.encode(e, in); err != nil || got != c.want {
				t.Errorf("%s = %q: %d, %v; want %d", c.path, in, got, err, c.want)
			}
		}
	}

	// Near misses and forms an entry does not know are refused; an entry
	// with words names them.
	for _, c := range []struct{ path, in, want string }{
		{"Profiles/Edit/1/End", "SUSTAINED", `"SUSTAINED" is no value: want a number or one of STOP, SUSTAIN, FULL POWER`},
		{"Profiles/Edit/1/End", "FULLPOWER", `one of STOP, SUSTAIN, FULL POWER`},
		{"Profiles/Edit/1/End", "FULL  POWER", `one of STOP, SUSTAIN, FULL POWER`},
		{"Profiles/Edit/1/End", "-", `one of STOP, SUSTAIN, FULL POWER`},
		{"Warm-Up/Signal", "BUZZ + LED", `"BUZZ + LED" is no value: want a number or one of BUZZER, LED, BUZZ+LED`},
		{"Warm-Up/Signal", "STOP", `one of BUZZER, LED, BUZZ+LED`},
		{"Warm-Up/Signal", "", `one of BUZZER, LED, BUZZ+LED`},
		{"Profiles/Edit/1/PID 1", "-5°", "negative"},
		{"Profiles/Edit/1/PID 1", "STOP", "not a number"},
		{"Profiles/Flood/PumpPwr", "-", "not known"},
		{"PID 1/Eco", "-", "not known"},
		{"Profiles/Flood/Pressure", "-1", "negative"},
		{"Profiles/Execute PI", "/", `"/" is no value: want a number or one of off, on (any case)`},
		{"Profiles/Execute PI", "-", `one of off, on`},
		{"Profiles/Drop ends PI", "yes", `one of off, on`},
		{"PID 1/Ramp&Soak/Warm-Up/Enabled", "onn", `one of off, on`},
		{"Eco/Eco", "-", "not known"},
	} {
		e, _ := l.entry(zeroImage(), c.path)
		if got, err := l.encode(e, c.in); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s = %q: %d, %v; want an error with %q", c.path, c.in, got, err, c.want)
		}
	}
}

// Set takes the menu's forms like their numbers: the same bytes, the
// same range check (a *RangeError or none) and the same refusals.
func TestLayout32MenuFormsLikeNumbers(t *testing.T) {
	l, _ := LayoutFor("3.2")
	base := backuptest.Image32()
	base[floodPressure32] = 7                         // 0.7 bar
	base[profileBase32+slotEnd32] = 2                 // slot 1: FULL POWER
	base[profileBase32+3*profileSize32+slotEnd32] = 0 // slot 4: STOP
	base[profileBase32+slotPID1C32] = 0xa5            // slot 1: 93.3°
	base[profileBase32+slotPID1C32+1] = 0x03          //
	base[warmUpSignal32] = 3                          // BUZZ+LED
	for _, c := range []struct{ path, form, number string }{
		{"Profiles/Flood/Pressure", "-", "0"},
		{"Profiles/Flood/Pressure", "-b", "0.0"},
		{"Profiles/Edit/1/PID 1", "-°", "0.0"},
		{"Profiles/Edit/1/End", "STOP", "0"},
		{"Profiles/Edit/1/End", "sustain", "1"},
		{"Profiles/Edit/4/End", "FULL POWER", "2"},
		{"Profiles/Edit/1/End", "FULL POWER", "2"}, // no change
		{"Profiles/Edit/1/PID 2", "-°", "0.0"},
		{"Profiles/Edit/1/Track", "-", "0.0"},
		{"PID 1/SP User 2", "-", "0"},
		{"Warm-Up/Vent/Duration", "-", "0.0"},
		{"Warm-Up/Signal", "BUZZER", "1"},
		{"Warm-Up/Signal", "LED", "2"},
		{"Profiles/Execute PI", "off", "0"},
		{"Profiles/Execute shot", "OFF", "0"},
		{"Profiles/Drop ends PI", "on", "1"},
		{"PID 1/Ramp&Soak/Warm-Up/Enabled", "Off", "0"},
	} {
		for _, allow := range []bool{false, true} {
			a, b := slices.Clone(base), slices.Clone(base)
			ea, outA, errA := l.SetWith(a, c.path, c.form, allow)
			eb, outB, errB := l.SetWith(b, c.path, c.number, allow)
			if errA != nil || errB != nil {
				t.Errorf("%s: %q: %v; %q: %v", c.path, c.form, errA, c.number, errB)
			}
			if !bytes.Equal(a, b) || ea != eb || (outA == nil) != (outB == nil) {
				t.Errorf("%s: %q and %q differ", c.path, c.form, c.number)
			}
		}
	}
	// Out of range alike: the flood pressure's 0 is "-", in its range.
	img := slices.Clone(base)
	if _, out, err := l.SetWith(img, "Profiles/Flood/Pressure", "-", false); err != nil || out != nil || img[floodPressure32] != 0 {
		t.Errorf("flood pressure -: %v, %v, raw %d", out, err, img[floodPressure32])
	}
}

// TestLayout32FormTables: the layout's Unset and Words lie on entries of
// the layout that can store them, and agree with its ranges.
func TestLayout32FormTables(t *testing.T) {
	l, _ := LayoutFor("3.2")
	var unset []string
	for p := range l.Unset {
		unset = append(unset, p)
		e, ok := l.entry(zeroImage(), p)
		if !ok || e.Sub != 0 || e.OwnUnit() {
			t.Errorf("Unset %q: entry %+v, found %v; want one without a Sub, not typed", p, e, ok)
		}
	}
	slices.Sort(unset)
	want := []string{"PID 1/SP User 1", "PID 1/SP User 2", "PID 1/SP User 3", "Profiles/Flood/Pressure", "Warm-Up/Vent/Duration"}
	for slot := 1; slot <= profileSlots; slot++ {
		for _, f := range []string{"Edit PI.../Repeat", "Edit PI.../Wait", "Resize PI", "Resize S", "Track", "Cue", "PID 1", "PID 2"} {
			want = append(want, fmt.Sprintf("Profiles/Edit/%d/%s", slot, f))
		}
	}
	slices.Sort(want)
	if !slices.Equal(unset, want) {
		t.Errorf("Unset %q, want %q", unset, want)
	}
	for p, r := range l.Ranges {
		if r.Off == "-" && !l.Unset[p] {
			t.Errorf("range of %q has Off %q, but Unset lacks it", p, r.Off)
		}
	}
	for p, ws := range l.Words {
		e, ok := l.entry(zeroImage(), p)
		if !ok || e.Scale != 1 || e.Sub != 0 || e.OwnUnit() {
			t.Errorf("Words %q: entry %+v, found %v", p, e, ok)
		}
		if r, ok := l.Ranges[p]; ok && r.Names != nil {
			t.Errorf("Words %q: its range has Names already", p)
		}
		if len(ws) > 1<<(8*e.Width()) {
			t.Errorf("Words %q: %d words", p, len(ws))
		}
	}
	var switches []string
	for p := range l.Switches {
		switches = append(switches, p)
		e, ok := l.entry(zeroImage(), p)
		if !ok || e.Type != "u8" || e.Scale != 1 || e.Sub != 0 {
			t.Errorf("Switches %q: entry %+v, found %v; want a u8 without Scale and Sub", p, e, ok)
		}
		if l.Words[p] != nil || l.Unset[p] {
			t.Errorf("Switches %q: in Words or Unset too", p)
		}
		if _, ok := l.Ranges[p]; ok {
			t.Errorf("Switches %q: has a range", p)
		}
		if got := l.words(p); !slices.Equal(got, []string{"off", "on"}) {
			t.Errorf("Switches %q: words %q", p, got)
		}
	}
	slices.Sort(switches)
	wantSwitches := []string{"PID 1/Ramp&Soak/Warm-Up/Enabled", "Profiles/Drop ends PI", "Profiles/Execute PI", "Profiles/Execute shot"}
	if !slices.Equal(switches, wantSwitches) {
		t.Errorf("Switches %q, want %q", switches, wantSwitches)
	}
	if got := l.words("Warm-Up/Signal"); !slices.Equal(got, []string{"", "BUZZER", "LED", "BUZZ+LED"}) {
		t.Errorf("Warm-Up/Signal words %q", got)
	}
	if got := l.words("Profiles/Edit/3/End"); !slices.Equal(got, []string{"STOP", "SUSTAIN", "FULL POWER"}) {
		t.Errorf("End words %q", got)
	}
}

// TestFormatEncodesBack: for every settable entry, on the full synthetic
// image and on random ones, Encode(Format(value)) gives the raw value
// back, but for the kinds of raw value listed in want: Format prints
// nothing for them, or a value the menu does not set.
func TestFormatEncodesBack(t *testing.T) {
	l, _ := LayoutFor("3.2")
	kinds := map[string]bool{}
	check := func(img []byte) {
		for _, e := range l.At(img) {
			if e.MCuPath == "" || e.Confidence == "guess" || e.Offset+e.Width() <= l.Checksum.From || e.Offset >= l.Checksum.To {
				continue
			}
			raw, v, _ := e.Decode(img)
			s := e.Format(v)
			got, err := l.encode(e, s)
			if err == nil && got == raw {
				continue
			}
			kind := ""
			switch {
			case e.Sub > 0 && raw == 0:
				kind = "Sub entry not set: Format prints \"\" (the menu's \"-\" encodes)"
			case e.Sub > 0 && raw < e.Sub:
				kind = "Sub entry below its Sub, not 0: no value"
			case e.Type == "mmss16" && raw > mmssMax*10:
				kind = "mmss16 past 99m:59s"
			case e.Type == "angle8" && raw > 180:
				kind = "angle8 past 180°"
			default:
				t.Errorf("%s: raw %d, Format %q: %d, %v", e.MCuPath, raw, s, got, err)
				continue
			}
			kinds[kind] = true
		}
	}
	check(fullImage32())
	for kind := range kinds {
		if !strings.HasPrefix(kind, "Sub entry not set") {
			t.Errorf("full image: %s", kind)
		}
	}
	for seed := range uint64(50) {
		r := rand.New(rand.NewPCG(seed, 2026))
		img := backuptest.Image32()
		for i := l.Checksum.From; i < l.Checksum.To; i++ {
			img[i] = byte(r.IntN(256))
		}
		check(img)
	}
	var got []string
	for k := range kinds {
		got = append(got, k)
	}
	slices.Sort(got)
	want := []string{
		"Sub entry below its Sub, not 0: no value",
		"Sub entry not set: Format prints \"\" (the menu's \"-\" encodes)",
		"angle8 past 180°",
		"mmss16 past 99m:59s",
	}
	if !slices.Equal(got, want) {
		t.Errorf("kinds that do not encode back:\n%q\nwant\n%q", got, want)
	}
	for _, k := range got {
		t.Log("does not encode back:", k)
	}
}

// Track is the path of two entries, flow and time: Set writes the flow
// (the first by offset), so "-" sets the flow to 0 and leaves the time.
func TestLayout32TrackUnset(t *testing.T) {
	l, _ := LayoutFor("3.2")
	img := backuptest.Image32()
	flow, tm := profileBase32+slotTrackFlow32, profileBase32+slotTrackS32
	img[flow], img[tm] = 35, 45
	if _, err := l.Set(img, "Profiles/Edit/1/Track", "-"); err != nil {
		t.Fatal(err)
	}
	if img[flow] != 0 || img[tm] != 45 {
		t.Errorf("flow %d, time %d; want 0, 45", img[flow], img[tm])
	}
}
