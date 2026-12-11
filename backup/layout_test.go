package backup

import (
	"fmt"
	"math"
	"strings"
	"testing"
)

// The second mapping session (2026-12-07): the rest of the profile slot and
// the machine-wide entries under Profiles.
func TestProfileEntriesMapped(t *testing.T) {
	l, _ := LayoutFor("3.2")
	at := func(off int) (Entry, bool) {
		for _, e := range l.Entries {
			if e.Offset == off {
				return e, true
			}
		}
		return Entry{}, false
	}
	decode := func(e Entry, raw ...byte) float64 {
		img := make([]byte, e.Offset+len(raw))
		copy(img[e.Offset:], raw)
		_, v, ok := e.Decode(img)
		if !ok {
			t.Fatalf("entry at %#x did not decode", e.Offset)
		}
		return v
	}
	for _, c := range []struct {
		slot int
		conf string
	}{{4, "confirmed"}, {1, "likely"}} {
		base := 0x04FF + (c.slot-1)*0x6B
		for _, in := range []int{0x59, 0x5B, 0x60, 0x62, 0x64, 0x66, 0x69} {
			e, ok := at(base + in)
			if !ok {
				t.Errorf("slot %d: no entry at in-slot %#x", c.slot, in)
				continue
			}
			if e.Confidence != c.conf {
				t.Errorf("slot %d in-slot %#x: confidence %q, want %q", c.slot, in, e.Confidence, c.conf)
			}
		}
	}
	base := 0x04FF + 3*0x6B
	for _, c := range []struct {
		in  int
		raw []byte
		v   float64
	}{{0x62, []byte{0x23}, 3.5}, {0x66, []byte{0x17}, 23}, {0x69, []byte{0xb0, 0x04}, 120.0}} {
		e, _ := at(base + c.in)
		if v := decode(e, c.raw...); math.Abs(v-c.v) > 1e-9 {
			t.Errorf("in-slot %#x decodes to %v, want %v", c.in, v, c.v)
		}
	}
	for _, off := range []int{0x04F6, 0x04F8, 0x04FA, 0x04FB, 0x04FC, 0x04FD} {
		e, ok := at(off)
		if !ok {
			t.Errorf("no machine-wide entry at %#x", off)
			continue
		}
		if e.Confidence != "confirmed" || !strings.HasPrefix(e.Name, "Profiles: ") {
			t.Errorf("entry at %#x = %q, %q", off, e.Name, e.Confidence)
		}
	}
	// Compare flags and MCu paths. The two Track entries share a path, so
	// neither is compared.
	for slot := 1; slot <= 4; slot++ {
		base := 0x04FF + (slot-1)*0x6B
		for _, c := range []struct {
			in      int
			path    string
			compare bool
		}{
			{0x59, "Resize PI", true},
			{0x5B, "Resize S", true},
			{0x62, "Track", false},
			{0x64, "Track", false},
			{0x66, "Cue", true},
			{0x69, "PID 2", true},
		} {
			e, _ := at(base + c.in)
			want := fmt.Sprintf("Profiles/Edit/%d/%s", slot, c.path)
			if e.MCuPath != want || e.Compare != c.compare {
				t.Errorf("slot %d in-slot %#x: path %q, compare %v; want %q, %v", slot, c.in, e.MCuPath, e.Compare, want, c.compare)
			}
		}
	}
	for _, c := range []struct {
		off     int
		path    string
		compare bool
	}{
		{0x04F6, "Profiles/Flood/Pressure", true},
		{0x04F8, "Profiles/Flood/PumpPwr", false},
		{0x04FA, "Profiles/Execute PI", false},
		{0x04FB, "Profiles/Execute shot", false},
		{0x04FC, "Profiles/Drop ends PI", false},
		{0x04FD, "Profiles/Limit", true},
	} {
		e, _ := at(c.off)
		if e.MCuPath != c.path || e.Compare != c.compare {
			t.Errorf("entry at %#x: path %q, compare %v; want %q, %v", c.off, e.MCuPath, e.Compare, c.path, c.compare)
		}
	}
	e, _ := at(0x04FD)
	if v := decode(e, 0x05); math.Abs(v-0.5) > 1e-9 {
		t.Errorf("limit decodes to %v, want 0.5", v)
	}
}

func TestLayout32(t *testing.T) {
	l, ok := LayoutFor("3.2")
	if !ok {
		t.Fatal("no 3.2 layout")
	}
	want := []Entry{
		{Offset: 0x0138, Type: "u16", Scale: 0.1, MCuPath: "PID 1/SP User 1", Compare: true, Confidence: "confirmed"},
		{Offset: 0x0173, Type: "u16", Scale: 0.1, MCuPath: "PID 1/Kc", Compare: true, Confidence: "confirmed"},
		{Offset: 0x0175, Type: "u16", Scale: 0.1, MCuPath: "PID 1/Ti", Compare: true, Confidence: "confirmed"},
		{Offset: 0x0177, Type: "u16", Scale: 0.1, MCuPath: "PID 1/Td", Compare: true, Confidence: "confirmed"},
		{Offset: 0x0179, Type: "u16", Scale: 0.1, MCuPath: "PID 1/WU limit", Compare: true, Confidence: "likely"},
		{Offset: 0x04F9, Type: "u8", Scale: 1, MCuPath: "Profiles/Use", Confidence: "likely"},
		// Profile slot 1 starts at 0x04FF, each slot is 0x6B bytes.
		{Offset: 0x050C, Type: "u16", Scale: 0.1, Sub: 1, MCuPath: "Profiles/Edit/1/Edit PI.../1/Time", Compare: true, Confidence: "likely"},
		{Offset: 0x0534, Type: "u16", Scale: 0.1, Sub: 1, MCuPath: "Profiles/Edit/1/Edit shot.../1/Time", Compare: true, Confidence: "likely"},
		{Offset: 0x064D, Type: "u16", Scale: 0.1, Sub: 1, MCuPath: "Profiles/Edit/4/Edit PI.../1/Time", Compare: true, Confidence: "confirmed"},
		{Offset: 0x064F, Type: "u16", Scale: 0.1, Sub: 181, MCuPath: "Profiles/Edit/4/Edit PI.../1/Pump", Compare: true, Confidence: "confirmed"},
		{Offset: 0x0675, Type: "u16", Scale: 0.1, Sub: 1, MCuPath: "Profiles/Edit/4/Edit shot.../1/Time", Compare: true, Confidence: "confirmed"},
		{Offset: 0x067F, Type: "u16", Scale: 0.1, Sub: 181, MCuPath: "Profiles/Edit/4/Edit shot.../3/Pump", Compare: true, Confidence: "confirmed"},
		{Offset: 0x0697, Type: "u16", Scale: 0.1, Sub: 181, MCuPath: "Profiles/Edit/4/Edit shot.../9/Pump", Compare: true, Confidence: "likely"},
		{Offset: 0x069D, Type: "u8", Scale: 1, MCuPath: "Profiles/Edit/4/Edit PI.../Repeat", Compare: true, Confidence: "confirmed"},
		{Offset: 0x069E, Type: "u8", Scale: 0.1, MCuPath: "Profiles/Edit/4/Edit PI.../Wait", Compare: true, Confidence: "confirmed"},
		{Offset: 0x06A0, Type: "u8", Scale: 1, MCuPath: "Profiles/Edit/4/End", Confidence: "confirmed"},
		{Offset: 0x06A7, Type: "u16", Scale: 0.1, MCuPath: "Profiles/Edit/4/PID 1", Compare: true, Confidence: "confirmed"},
		// Dose 1 starts at 0x079E, each dose is 0x11 bytes.
		{Offset: 0x07A2, Type: "u16", Scale: 0.1, MCuPath: "Doses/Ristretto/In", Compare: true, Confidence: "likely"},
		{Offset: 0x07A4, Type: "u16", Scale: 0.1, MCuPath: "Doses/Ristretto/Out", Compare: true, Confidence: "likely"},
		{Offset: 0x07A6, Type: "u16", Scale: 0.1, MCuPath: "Doses/Ristretto/Ratio 1 :", Compare: true, Confidence: "likely"},
		{Offset: 0x07C2, Type: "u16", Scale: 1, MCuPath: "Doses/Lungo/Volume", Compare: true, Confidence: "confirmed"},
		{Offset: 0x07E4, Type: "u16", Scale: 1, MCuPath: "Doses/Dbl Espresso/Volume", Compare: true, Confidence: "confirmed"},
		{Offset: 0x084A, Type: "u16", Scale: 1, MCuPath: "Doses/Americano XL/Volume", Compare: true, Confidence: "likely"},
		{Offset: 0x08AA, Type: "u16", Scale: 1, MCuPath: "Eco/Eco", Compare: true, Confidence: "confirmed"},
		{Offset: 0x08AC, Type: "u16", Scale: 1, MCuPath: "Eco/Standby", Compare: true, Confidence: "confirmed"},
	}
	byOffset := map[int]Entry{}
	end := -1
	for i, e := range l.Entries {
		byOffset[e.Offset] = e
		if e.Name == "" || e.Evidence == "" {
			t.Errorf("entry %d at %#x lacks name or evidence", i, e.Offset)
		}
		if e.Width() == 0 {
			t.Errorf("entry %d at %#x has unknown type %q", i, e.Offset, e.Type)
		}
		if e.Offset < end {
			t.Errorf("entry %d at %#x overlaps or is out of order", i, e.Offset)
		}
		end = e.Offset + e.Width()
	}
	for _, w := range want {
		e, ok := byOffset[w.Offset]
		if !ok {
			t.Errorf("no entry at %#x (%s)", w.Offset, w.MCuPath)
			continue
		}
		if e.Type != w.Type || e.Scale != w.Scale || e.Sub != w.Sub ||
			e.MCuPath != w.MCuPath || e.Compare != w.Compare || e.Confidence != w.Confidence {
			t.Errorf("entry at %#x = %+v, want %+v", w.Offset, e, w)
		}
	}
	// The checksum, 12 fixed entries, 4 profile slots of 46 entries, 11 doses of 4,
	// 6 more in the PID 1 block, 2 eco timers, 2 test flags, the warm-up
	// program (4, 16 flushes of 3) and its Ramp & Soak profile (3, 8 points
	// of 2). The counters are in the state block (TestLayout32State).
	if got, want := len(l.Entries), 1+12+4*46+11*4+6+2+2+4+16*3+3+8*2; got != want {
		t.Errorf("got %d entries, want %d", got, want)
	}
	if _, ok := LayoutFor("unknown"); ok {
		t.Error("unknown firmware has a layout")
	}
}

func TestEntrySub(t *testing.T) {
	tm := Entry{Offset: 0, Type: "u16", Scale: 0.1, Sub: 1}
	raw, v, ok := tm.Decode([]byte{0x47, 0x00})
	if !ok || raw != 71 || tm.Format(v) != "7.0" {
		t.Errorf("time = %d %v %v", raw, v, ok)
	}
	pump := Entry{Offset: 0, Type: "u16", Scale: 0.1, Sub: 181}
	if _, v, _ := pump.Decode([]byte{0xd6, 0x00}); pump.Format(v) != "3.3" {
		t.Errorf("pump = %q", pump.Format(v))
	}
	// Raw 0 is "not set"; a raw value below Sub is another encoding.
	for _, b := range [][]byte{{0, 0}, {90, 0}} {
		raw, v, ok := pump.Decode(b)
		if !ok || raw != uint32(b[0]) || pump.Format(v) != "" {
			t.Errorf("raw %d = %v %q %v", b[0], v, pump.Format(v), ok)
		}
	}
}

func TestCrossCheckSub(t *testing.T) {
	l := Layout{Firmware: "test", Entries: []Entry{
		{Offset: 0, Type: "u16", Scale: 0.1, Sub: 181, MCuPath: "Alpha/Pump", Compare: true},
	}}
	mcu := func(v string) *MCu {
		return &MCu{Settings: []Setting{{Path: "Alpha/Pump", Value: v}}}
	}
	img := func(b ...byte) *MCm { return &MCm{Image: b} }
	if p := CrossCheck(mcu("3.3b"), img(0xd6, 0), l); len(p) != 0 {
		t.Errorf("match gave %v", p)
	}
	if p := CrossCheck(mcu("-"), img(0, 0), l); len(p) != 0 {
		t.Errorf("unset on both sides gave %v", p)
	}
	if p := CrossCheck(mcu("3.3b"), img(0, 0), l); len(p) != 1 {
		t.Errorf("unset in the EEPROM only gave %v", p)
	}
	// Below Sub the raw value is not a pressure; nothing to compare.
	if p := CrossCheck(mcu("85°"), img(90, 0), l); len(p) != 0 {
		t.Errorf("other encoding gave %v", p)
	}
}

func TestEntryDecode(t *testing.T) {
	e := Entry{Offset: 1, Type: "u16", Scale: 0.1}
	raw, v, ok := e.Decode([]byte{0, 0x59, 0x00})
	if !ok || raw != 89 || v < 8.89 || v > 8.91 {
		t.Errorf("u16 = %d %v %v", raw, v, ok)
	}
	e = Entry{Offset: 0, Type: "u24", Scale: 1}
	raw, v, ok = e.Decode([]byte{0xa1, 0x6d, 0x0a})
	if !ok || raw != 683425 || v != 683425 {
		t.Errorf("u24 = %d %v %v", raw, v, ok)
	}
	if _, _, ok := (Entry{Offset: 2, Type: "u24", Scale: 1}).Decode([]byte{1, 2, 3}); ok {
		t.Error("past-image entry decoded")
	}
}

func TestCrossCheckCompareFalse(t *testing.T) {
	l := Layout{Firmware: "test", Entries: []Entry{
		{Offset: 0, Type: "u8", Scale: 1, MCuPath: "Alpha/Use", Compare: false},
	}}
	u := &MCu{Settings: []Setting{{Path: "Alpha/Use", Value: "9BAR"}}}
	if p := CrossCheck(u, &MCm{Image: []byte{2}}, l); len(p) != 0 {
		t.Errorf("Compare=false gave %v", p)
	}
}

func TestEntryFormat(t *testing.T) {
	e := Entry{Offset: 0, Type: "u16", Scale: 0.1}
	_, v, _ := e.Decode([]byte{0xd3, 0x02})
	if got := e.Format(v); got != "72.3" {
		t.Errorf("Format = %q", got)
	}
	e = Entry{Offset: 0, Type: "u24", Scale: 1}
	_, v, _ = e.Decode([]byte{0xa1, 0x6d, 0x0a})
	if got := e.Format(v); got != "683425" {
		t.Errorf("Format = %q", got)
	}
}

func TestCrossCheck(t *testing.T) {
	l := Layout{Firmware: "test", Entries: []Entry{
		{Offset: 0, Type: "u16", Scale: 0.1, MCuPath: "Alpha/Gain", Compare: true},
		{Offset: 2, Type: "u8", Scale: 1, MCuPath: "Alpha/Missing", Compare: true},
		{Offset: 3, Type: "u8", Scale: 1},
	}}
	mcu := func(v string) *MCu {
		return &MCu{Settings: []Setting{{Path: "Alpha/Gain", Value: v}}}
	}
	img := func(b ...byte) *MCm { return &MCm{Image: b} }

	if p := CrossCheck(mcu("8.8%/°"), img(0x58, 0, 0, 0), l); len(p) != 0 {
		t.Errorf("match gave %v", p)
	}
	p := CrossCheck(mcu("8.8%/°"), img(0x59, 0, 0, 0), l)
	if len(p) != 1 || p[0].Kind != KindPair {
		t.Fatalf("mismatch gave %v", p)
	}
	for _, s := range []string{"Alpha/Gain", "8.8", "8.9"} {
		if !strings.Contains(p[0].Text, s) {
			t.Errorf("problem %q lacks %q", p[0].Text, s)
		}
	}
	if p := CrossCheck(mcu("DARK"), img(0x59, 0, 0, 0), l); len(p) != 0 {
		t.Errorf("non-numeric gave %v", p)
	}
}
