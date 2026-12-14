package backup

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/thomasbach-dev/medewi/backup/backuptest"
)

func TestRangeString(t *testing.T) {
	for _, c := range []struct {
		r    Range
		want string
	}{
		{Range{Min: 0.2, Max: 1.0, Unit: "g"}, "0.2–1.0 g"},
		{Range{Min: 0.1, Max: 1.0, Off: "-", Unit: "bar"}, "0 (-), 0.1–1.0 bar"},
		{Range{Names: []string{"STOP", "SUSTAIN"}}, "0 STOP, 1 SUSTAIN"},
		{Range{Min: 1, Max: 4}, "1–4"},
	} {
		e := Entry{Type: "u8", Scale: 0.1}
		if c.r.Names != nil || c.r.Max == 4 {
			e.Scale = 1
		}
		if got := c.r.text(e); got != c.want {
			t.Errorf("%+v: %q, want %q", c.r, got, c.want)
		}
	}
}

// TestLayout32Ranges: each known range at, just inside and just outside
// its bounds. 0.2 g and 1.0 g are taken exactly.
func TestLayout32Ranges(t *testing.T) {
	l, _ := LayoutFor("3.2")
	type tc struct {
		path string
		in   []string
		out  []string
	}
	cases := []tc{
		{"Profiles/Limit", []string{"0.2", "0.3", "0.9", "1.0", "1", "0.2g"}, []string{"0", "0.1", "1.1", "1.5"}},
		{"Profiles/Flood/Pressure", []string{"0", "0.1", "0.2", "0.9", "1.0"}, []string{"1.1", "2.5"}},
		{"Profiles/Use", []string{"1", "2", "3", "4"}, []string{"0", "5"}},
	}
	for slot := 1; slot <= 4; slot++ {
		cases = append(cases, tc{"Profiles/Edit/" + string(rune('0'+slot)) + "/End", []string{"0", "1", "2"}, []string{"3", "255"}})
	}
	// Limit 0.5 g, so that 0 is a change.
	base := func() []byte {
		img := backuptest.Image32()
		img[limit32] = 5
		return img
	}
	for _, c := range cases {
		for _, v := range c.in {
			if _, err := l.Set(base(), c.path, v); err != nil {
				t.Errorf("Set(%s=%s): %v", c.path, v, err)
			}
		}
		for _, v := range c.out {
			img := base()
			_, err := l.Set(img, c.path, v)
			var re *RangeError
			if !errors.As(err, &re) || re.Path != c.path {
				t.Errorf("Set(%s=%s): %v, want a RangeError", c.path, v, err)
			}
			if !bytes.Equal(img, base()) {
				t.Errorf("Set(%s=%s) changed the image", c.path, v)
			}
		}
	}

	// The messages name the entry, the value, the range and its source.
	for _, c := range []struct{ path, value, want string }{
		{"Profiles/Limit", "1.5", "Profiles/Limit: 1.5 g is outside 0.2–1.0 g (menu, 2026-12-07)"},
		{"Profiles/Flood/Pressure", "1.1", "Profiles/Flood/Pressure: 1.1 bar is outside 0 (-), 0.1–1.0 bar (menu, 2026-12-07)"},
		{"Profiles/Edit/2/End", "3", "Profiles/Edit/2/End: 3 is not one of 0 STOP, 1 SUSTAIN, 2 FULL POWER (menu, 2026-12-07)"},
		{"Profiles/Use", "5", "Profiles/Use: 5 is outside 1–4 (menu, 2026-12-07)"},
	} {
		if _, err := l.Set(backuptest.Image32(), c.path, c.value); err == nil || err.Error() != c.want {
			t.Errorf("Set(%s=%s): %v\nwant %s", c.path, c.value, err, c.want)
		}
	}

	// Ranges only on these paths, and each on an entry of the layout.
	var paths []string
	for p := range l.Ranges {
		paths = append(paths, p)
		if _, ok := l.entry(zeroImage(), p); !ok {
			t.Errorf("range for %q, which has no entry", p)
		}
	}
	slices.Sort(paths)
	want := []string{
		"Profiles/Edit/1/End", "Profiles/Edit/2/End", "Profiles/Edit/3/End", "Profiles/Edit/4/End",
		"Profiles/Flood/Pressure", "Profiles/Limit", "Profiles/Use",
	}
	if !slices.Equal(paths, want) {
		t.Errorf("ranges for %q, want %q", paths, want)
	}
}

// zeroImage is an empty 4 KiB image.
func zeroImage() []byte { return make([]byte, 4096) }

func TestSetWithAllowOutOfRange(t *testing.T) {
	l, _ := LayoutFor("3.2")
	img := backuptest.Image32()
	e, out, err := l.SetWith(img, "Profiles/Limit", "1.5", true)
	if err != nil || out == nil || e.MCuPath != "Profiles/Limit" {
		t.Fatalf("SetWith: %+v, %v, %v", e, out, err)
	}
	if !strings.Contains(out.Error(), "1.5 g is outside 0.2–1.0 g") || out.Text() != "0.2–1.0 g (menu, 2026-12-07)" {
		t.Errorf("out: %q, text %q", out.Error(), out.Text())
	}
	if img[limit32] != 15 {
		t.Errorf("limit raw %d, want 15", img[limit32])
	}
	want := backuptest.Image32()
	want[limit32] = 15
	want[checksum32.Offset] ^= 15
	if !bytes.Equal(img, want) {
		t.Error("the image differs in more than the entry and the checksum")
	}

	// In range: no RangeError.
	if _, out, err := l.SetWith(backuptest.Image32(), "Profiles/Limit", "0.5", true); err != nil || out != nil {
		t.Errorf("in range: %v, %v", out, err)
	}
	// Without the override it is refused.
	if _, out, err := l.SetWith(backuptest.Image32(), "Profiles/Limit", "1.5", false); err == nil || out != nil {
		t.Errorf("no override: %v, %v", out, err)
	}
	// The override covers the range only.
	for _, c := range []struct{ path, value string }{
		{"Profiles/Limit", "x"},          // no number
		{"Profiles/Limit", "0.15"},       // no multiple of the scale
		{"Profiles/Limit", "26"},         // does not fit u8
		{"Profiles/Nope", "1"},           // no entry
		{"PID 1/Setpoint", "90"},         // state block: no entry the edit may take
		{"Profiles/Flood/Pressure", "-"}, // "-" is not known for this entry
	} {
		img := backuptest.Image32()
		if _, _, err := l.SetWith(img, c.path, c.value, true); err == nil {
			t.Errorf("SetWith(%s=%s, allow): no error", c.path, c.value)
		}
		if !bytes.Equal(img, backuptest.Image32()) {
			t.Errorf("SetWith(%s=%s, allow) changed the image", c.path, c.value)
		}
	}
}

// TestSetOtherEntryOutOfRange: a value already out of range is no
// refusal of a set of another entry.
func TestSetOtherEntryOutOfRange(t *testing.T) {
	l, _ := LayoutFor("3.2")
	img := backuptest.Image32()
	img[limit32] = 30 // 3.0 g, which the menu does not offer
	if _, err := l.Set(img, "Profiles/Use", "2"); err != nil {
		t.Errorf("Set of another entry: %v", err)
	}
}

func TestLayoutRangeNoRange(t *testing.T) {
	l, _ := LayoutFor("3.2")
	if _, ok := l.Range("Eco/Eco"); ok {
		t.Error("Eco/Eco has a range")
	}
	if r, ok := l.Range("Profiles/Limit"); !ok || r.Source != "menu, 2026-12-07" {
		t.Errorf("Profiles/Limit: %+v, %v", r, ok)
	}
}

// TestSetAlreadyOutOfRange: a set that leaves the entry's bytes as they
// are is no range refusal; one that changes them to another value
// outside the range is.
func TestSetAlreadyOutOfRange(t *testing.T) {
	l, _ := LayoutFor("3.2")
	src := backuptest.Image32()
	src[limit32] = 30 // 3.0 g
	img := bytes.Clone(src)
	if _, out, err := l.SetWith(img, "Profiles/Limit", "3.0", false); err != nil || out != nil {
		t.Errorf("same value: %v, %v", out, err)
	}
	if !bytes.Equal(img, src) {
		t.Error("the image changed")
	}
	var re *RangeError
	if _, err := l.Set(img, "Profiles/Limit", "2.0"); !errors.As(err, &re) {
		t.Errorf("another value outside: %v", err)
	}
	if !bytes.Equal(img, src) {
		t.Error("the image changed")
	}
}
