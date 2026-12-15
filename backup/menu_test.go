package backup

import (
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/thomasbach-dev/medewi/backup/backuptest"
)

// The menu's form of raw values: what the settings file writes (Form)
// and the plan shows (Text).
func TestLayout32Menu(t *testing.T) {
	l, _ := LayoutFor("3.2")
	for _, c := range []struct {
		path      string
		raw       uint32
		form      string
		text      string // with the unit "u"
		wantPlain bool
	}{
		{"Profiles/Execute PI", 1, "on", "on", false},
		{"Profiles/Execute PI", 0, "off", "off", false},
		{"PID 1/Ramp&Soak/Warm-Up/Enabled", 1, "on", "on", false},
		{"Profiles/Drop ends PI", 2, "", "", false},
		{"Profiles/Edit/1/End", 1, "SUSTAIN", "SUSTAIN (1)", false},
		{"Profiles/Edit/1/End", 2, "FULL POWER", "FULL POWER (2)", false},
		{"Profiles/Edit/1/End", 3, "3", "3u", true},
		{"Warm-Up/Signal", 3, "BUZZ+LED", "BUZZ+LED (3)", false},
		{"Warm-Up/Signal", 0, "0", "0u", true},
		{"Profiles/Flood/Pressure", 0, "-", "-", false},
		{"Profiles/Flood/Pressure", 7, "0.7", "0.7u", true},
		{"Profiles/Edit/1/PID 1", 0, "-", "-", false},
		{"Profiles/Edit/1/PID 2", 0, "-", "-", false},
		{"PID 1/SP User 2", 0, "-", "-", false},
		{"PID 1/SP User 2", 922, "92.2", "92.2u", true},
		{"Profiles/Flood/PumpPwr", 0, "0", "0u", true},
		{"Profiles/Edit/1/Edit PI.../1/Time", 0, "-", "-", false},
		{"Profiles/Edit/1/Edit PI.../1/Time", 34, "3.3", "3.3u", true},
		{"Warm-Up/End", 25, "00m:02.5s", "00m:02.5s", false},
		{"Warm-Up/End", 20, "00m:02s", "00m:02s", false},
		{"Warm-Up/1/PumpPwr", 88, "88°", "88°", false},
		{"PID 1/Ramp&Soak/Warm-Up/1/Target", 0, "-", "-", false},
		{"PID 1/Ramp&Soak/Warm-Up/1/Target", 1, "PID", "PID", false},
		{"Eco/Eco", 45, "45", "45u", true},
	} {
		e, ok := l.entry(zeroImage(), c.path)
		if !ok {
			t.Fatalf("no entry for %s", c.path)
		}
		m := l.Menu(e, c.raw)
		if m.Form != c.form || m.Text("u") != c.text || m.Plain != c.wantPlain {
			t.Errorf("%s raw %d: %+v, text %q; want %q, %q, plain %v", c.path, c.raw, m, m.Text("u"), c.form, c.text, c.wantPlain)
		}
	}
	// Below its Sub, not 0: no form.
	e, _ := l.entry(zeroImage(), "Profiles/Edit/1/Edit PI.../1/Pump")
	if m := l.Menu(e, 5); m != (MenuValue{}) {
		t.Errorf("Pump raw 5: %+v", m)
	}
}

// TestMenuEncodesBack: for every settable entry, on the full synthetic
// image and on random ones, Set takes the menu's form back to the raw
// value, but for the kinds of raw value listed in want.
func TestMenuEncodesBack(t *testing.T) {
	l, _ := LayoutFor("3.2")
	kinds := map[string]int{}
	check := func(img []byte) {
		for _, e := range l.At(img) {
			if e.MCuPath == "" || e.Confidence == "guess" || e.Offset+e.Width() <= l.Checksum.From || e.Offset >= l.Checksum.To {
				continue
			}
			raw, _, _ := e.Decode(img)
			m := l.Menu(e, raw)
			if got, err := l.encode(e, m.Form); m.Form != "" && err == nil && got == raw {
				kinds["encodes back"]++
				continue
			}
			kind := ""
			switch {
			case m.Form == "" && e.Sub > 0 && raw < e.Sub && raw != 0:
				kind = "Sub entry below its Sub, not 0: no form"
			case m.Form == "" && l.Switches[e.MCuPath] && raw > 1:
				kind = "switch at another value than 0 or 1: no form"
			case e.Type == "mmss16" && raw > mmssMax*10:
				kind = "mmss16 past 99m:59s"
			case e.Type == "angle8" && raw > 180:
				kind = "angle8 past 180°"
			default:
				t.Errorf("%s: raw %d, menu %+v", e.MCuPath, raw, m)
				continue
			}
			kinds[kind]++
		}
	}
	check(fullImage32())
	if len(kinds) != 1 {
		t.Errorf("full image: %v", kinds)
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
		"Sub entry below its Sub, not 0: no form",
		"angle8 past 180°",
		"encodes back",
		"mmss16 past 99m:59s",
		"switch at another value than 0 or 1: no form",
	}
	if !slices.Equal(got, want) {
		t.Errorf("kinds:\n%q\nwant\n%q", got, want)
	}
	for _, k := range got {
		t.Logf("%d %s", kinds[k], k)
	}
}
