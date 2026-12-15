package backup

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"
)

var (
	mmss   = Entry{Type: "mmss16", Scale: 0.1}
	target = Entry{Type: "target16", Scale: 1}
	angle  = Entry{Type: "angle8", Scale: 1}
)

func TestTypedEncode(t *testing.T) {
	for _, c := range []struct {
		e    Entry
		in   string
		want uint32
	}{
		{mmss, "03m:30s", 2100},
		{mmss, "3:30", 2100},
		{mmss, " 00m:00s ", 0},
		{mmss, "99m:59s", 59990},
		{mmss, "2.5s", 25},
		{mmss, "2.5", 25},
		{mmss, "90s", 900},
		{mmss, "0", 0},
		{mmss, "00m:02.5s", 25}, // Format's form of tenths
		{mmss, "00m:02.0s", 20},
		{mmss, "99m:59.0s", 59990},
		{mmss, "03m:30.9s", 2109},
		{mmss, "3:5.5", 1855},
		{mmss, " 01m:00.1s ", 601},
		{target, "-", 0},
		{target, "PID", 1},
		{target, "0%", 2},
		{target, "40%", 42},
		{target, "100%", 102},
		{target, "0°", 103},
		{target, "105.0°", 1153},
		{target, "105°", 1153},
		{target, "105.5C", 1158},
		{target, "105.5°C", 1158},
		{angle, "88", 88},
		{angle, "88°", 88},
		{angle, "0", 0},
		{angle, "180°", 180},
	} {
		if c.e.Width() == 0 {
			t.Fatalf("type %q has no width", c.e.Type)
		}
		got, err := c.e.Encode(c.in)
		if err != nil || got != c.want {
			t.Errorf("%s Encode(%q) = %d, %v; want %d", c.e.Type, c.in, got, err, c.want)
		}
	}
	for _, c := range []struct {
		e  Entry
		in string
	}{
		{mmss, "100m:00s"}, // past the menu's 99m:59s
		{mmss, "03m:60s"},
		{mmss, "99m:59.5s"}, // past the menu's 99m:59s
		{mmss, "03m:59.95s"},
		{mmss, "03m:60.0s"},
		{mmss, "03m:02.s"},
		{mmss, "03m:.5s"},
		{mmss, "03m:+2.5s"},
		{mmss, "03m:02.5.5s"},
		{mmss, "03m:02,5s"},
		{mmss, "03m:2e0.5s"},
		{mmss, "03.5m:02s"},
		{mmss, "6000s"},
		{mmss, "2.55"},
		{mmss, "-1"},
		{mmss, "-"},
		{mmss, "3m"},
		{mmss, ""},
		{target, "105"}, // a bare number: setpoint or output?
		{target, "101%"},
		{target, "40.5%"},
		{target, "105.05°"},
		{target, "-5°"},
		{target, "pid?"},
		{target, ""},
		{angle, "181"},
		{angle, "4.7ML/S"}, // a flow rate is not an angle
		{angle, "5ML/S"},
		{angle, "88.5"},
		{angle, "-"},
	} {
		if got, err := c.e.Encode(c.in); err == nil {
			t.Errorf("%s Encode(%q) = %d, want an error", c.e.Type, c.in, got)
		}
	}
}

func TestTypedFormat(t *testing.T) {
	for _, c := range []struct {
		e    Entry
		raw  []byte
		want string
	}{
		{mmss, []byte{0x34, 0x08}, "03m:30s"},
		{mmss, []byte{0x19, 0x00}, "00m:02.5s"},
		{mmss, []byte{0, 0}, "00m:00s"},
		{mmss, []byte{0x56, 0xea}, "99m:59s"},
		{target, []byte{0, 0}, "-"},
		{target, []byte{1, 0}, "PID"},
		{target, []byte{0x2a, 0}, "40%"},
		{target, []byte{0xb3, 0x04}, "110.0°"},
		{angle, []byte{88}, "88°"},
	} {
		e := c.e
		_, v, ok := e.Decode(c.raw)
		if !ok {
			t.Fatalf("%s %x did not decode", e.Type, c.raw)
		}
		if got := e.Format(v); got != c.want {
			t.Errorf("%s %x = %q, want %q", e.Type, c.raw, got, c.want)
		}
		if !e.OwnUnit() {
			t.Errorf("%s: OwnUnit is false", e.Type)
		}
	}
	if (Entry{Type: "u16", Scale: 0.1}).OwnUnit() {
		t.Error("u16: OwnUnit is true")
	}
}

// The MCu shows whole seconds (cut, not rounded) and targets as words.
func TestCrossCheckTyped(t *testing.T) {
	l := Layout{Firmware: "test", Entries: []Entry{
		{Offset: 0, Type: "mmss16", Scale: 0.1, MCuPath: "Alpha/Time", Compare: true},
		{Offset: 2, Type: "target16", Scale: 1, MCuPath: "Alpha/Target", Compare: true},
	}}
	mcu := func(tm, tg string) *MCu {
		return &MCu{Settings: []Setting{{Path: "Alpha/Time", Value: tm}, {Path: "Alpha/Target", Value: tg}}}
	}
	img := func(b ...byte) *MCm { return &MCm{Image: b} }
	for _, c := range []struct {
		u    *MCu
		m    *MCm
		want int
	}{
		{mcu("03m:30s", "110.0°"), img(0x34, 0x08, 0xb3, 0x04), 0},
		{mcu("00m:02s", "PID"), img(0x19, 0, 1, 0), 0}, // 2.5 s shows as 2
		{mcu("00m:00s", "-"), img(0, 0, 0, 0), 0},
		{mcu("00m:03s", "40%"), img(0x19, 0, 0x2a, 0), 1},
		{mcu("00m:02s", "PID"), img(0x19, 0, 0, 0), 1},
		{mcu("garbage", "40%"), img(0x19, 0, 0x2b, 0), 1}, // Time not comparable, Target differs
	} {
		p := CrossCheck(c.u, c.m, l)
		if len(p) != c.want {
			t.Errorf("%+v / %x: %d problems %v, want %d", c.u.Settings, c.m.Image, len(p), p, c.want)
		}
	}
}

// warmupImage holds a flush table and a point table in firmware order:
// two active flushes, one inactive, then empty records; one point.
func orderLayout() Layout {
	return Layout{
		Firmware: "t",
		Ordered: []Ordered{
			{Name: "flush", Base: 0x10, Stride: 5, Count: 4, Time: 0, Active: 2, Width: 2},
			{Name: "point", Base: 0x30, Stride: 4, Count: 3, Time: 0, Active: 2, Width: 2},
		},
	}
}

func orderImage() []byte {
	img := make([]byte, 0x40)
	copy(img[0x10:], []byte{0x58, 0x02, 0x1e, 0x00, 0x46}) // 1:00, 3 s
	copy(img[0x15:], []byte{0xb0, 0x04, 0x14, 0x00, 0x46}) // 2:00, 2 s
	copy(img[0x1a:], []byte{0x32, 0x00, 0x00, 0x00, 0x00}) // 0:05, inactive
	copy(img[0x30:], []byte{0x00, 0x00, 0x01, 0x00})       // 0:00, PID
	return img
}

func TestCheckOrder(t *testing.T) {
	l := orderLayout()
	old := orderImage()
	if err := l.CheckOrder(old, old); err != nil {
		t.Errorf("unchanged: %v", err)
	}
	for _, c := range []struct {
		name string
		edit func(img []byte)
		want string // "" for no error
	}{
		{"a later active flush", func(img []byte) {
			copy(img[0x1a:], []byte{0x08, 0x07, 0x0a, 0x00}) // 3:00, 1 s
		}, ""},
		{"an active flush after an inactive one", func(img []byte) {
			copy(img[0x1f:], []byte{0x08, 0x07, 0x0a, 0x00})
		}, "flush 4"},
		{"two flushes out of time order", func(img []byte) {
			img[0x15], img[0x16] = 0x2c, 0x01 // flush 2 at 0:30
		}, "flush 2"},
		{"two flushes at the same time", func(img []byte) {
			img[0x15], img[0x16] = 0x58, 0x02
		}, "flush 2"},
		{"a flush made inactive in the middle", func(img []byte) {
			img[0x12] = 0
		}, "flush 2"},
		{"a second point later", func(img []byte) {
			copy(img[0x34:], []byte{0x58, 0x02, 0x2a, 0x00})
		}, ""},
		{"a second point at 0:00", func(img []byte) {
			copy(img[0x34:], []byte{0x00, 0x00, 0x2a, 0x00})
		}, "point 2"},
	} {
		img := orderImage()
		c.edit(img)
		err := l.CheckOrder(old, img)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: %v, want an error naming %q", c.name, err, c.want)
		}
	}
	// A table the edit leaves alone is not checked, even out of order.
	bad := orderImage()
	bad[0x15], bad[0x16] = 0x2c, 0x01
	edited := append([]byte(nil), bad...)
	copy(edited[0x34:], []byte{0x58, 0x02, 0x2a, 0x00})
	if err := l.CheckOrder(bad, edited); err != nil {
		t.Errorf("untouched table checked: %v", err)
	}
}

func TestLayout32WarmUp(t *testing.T) {
	l, _ := LayoutFor("3.2")
	byPath := map[string]Entry{}
	for _, e := range l.Entries {
		if e.MCuPath != "" {
			byPath[e.MCuPath] = e
		}
	}
	for _, w := range []Entry{
		{Offset: 0x06B9, Type: "mmss16", Scale: 0.1, MCuPath: "Warm-Up/End", Compare: true, Confidence: "confirmed"},
		{Offset: 0x06BB, Type: "u8", Scale: 1, MCuPath: "Warm-Up/Signal", Confidence: "confirmed"},
		{Offset: 0x06C0, Type: "u16", Scale: 0.1, MCuPath: "Warm-Up/Vent/Reading", Compare: true, Confidence: "confirmed"},
		{Offset: 0x06C2, Type: "u16", Scale: 0.1, MCuPath: "Warm-Up/Vent/Duration", Compare: true, Confidence: "confirmed"},
		{Offset: 0x06C4, Type: "mmss16", Scale: 0.1, MCuPath: "Warm-Up/1/Time", Compare: true, Confidence: "confirmed"},
		{Offset: 0x06C6, Type: "mmss16", Scale: 0.1, MCuPath: "Warm-Up/1/Duration", Compare: true, Confidence: "confirmed"},
		{Offset: 0x06C8, Type: "angle8", Scale: 1, MCuPath: "Warm-Up/1/PumpPwr", Confidence: "confirmed"},
		{Offset: 0x0700, Type: "mmss16", Scale: 0.1, MCuPath: "Warm-Up/13/Time", Compare: true, Confidence: "confirmed"},
		{Offset: 0x0705, Type: "mmss16", Scale: 0.1, MCuPath: "Warm-Up/14/Time", Compare: true, Confidence: "likely"},
		{Offset: 0x0713, Type: "angle8", Scale: 1, MCuPath: "Warm-Up/16/PumpPwr", Confidence: "likely"},
		{Offset: 0x01AF, Type: "u8", Scale: 1, MCuPath: "PID 1/Ramp&Soak/Warm-Up/Enabled", Confidence: "confirmed"},
		{Offset: 0x01B0, Type: "mmss16", Scale: 0.1, MCuPath: "PID 1/Ramp&Soak/Warm-Up/1/Time", Compare: true, Confidence: "confirmed"},
		{Offset: 0x01B2, Type: "target16", Scale: 1, MCuPath: "PID 1/Ramp&Soak/Warm-Up/1/Target", Compare: true, Confidence: "confirmed"},
		{Offset: 0x01BA, Type: "target16", Scale: 1, MCuPath: "PID 1/Ramp&Soak/Warm-Up/3/Target", Compare: true, Confidence: "confirmed"},
		{Offset: 0x01BE, Type: "target16", Scale: 1, MCuPath: "PID 1/Ramp&Soak/Warm-Up/4/Target", Compare: true, Confidence: "likely"},
		{Offset: 0x01CC, Type: "mmss16", Scale: 0.1, MCuPath: "PID 1/Ramp&Soak/Warm-Up/8/Time", Compare: true, Confidence: "likely"},
		{Offset: 0x01D1, Type: "u8", Scale: 1, MCuPath: "PID 1/Ramp&Soak/Warm-Up/Feed Fwrd", Compare: true, Confidence: "confirmed"},
		{Offset: 0x01DD, Type: "u16", Scale: 0.1, MCuPath: "PID 1/Ramp&Soak/Warm-Up/Safety", Compare: true, Confidence: "confirmed"},
	} {
		e, ok := byPath[w.MCuPath]
		if !ok {
			t.Errorf("no entry for %s", w.MCuPath)
			continue
		}
		if e.Offset != w.Offset || e.Type != w.Type || e.Scale != w.Scale || e.Sub != w.Sub ||
			e.Compare != w.Compare || e.Confidence != w.Confidence {
			t.Errorf("%s = %+v, want %+v", w.MCuPath, e, w)
		}
	}
	want := []Ordered{
		{Name: "Warm-Up flush", Base: 0x06C4, Stride: 5, Count: 16, Time: 0, Active: 2, Width: 2},
		{Name: "PID 1/Ramp&Soak/Warm-Up point", Base: 0x01B0, Stride: 4, Count: 8, Time: 0, Active: 2, Width: 2},
	}
	if len(l.Ordered) != len(want) {
		t.Fatalf("ordered tables %+v, want %+v", l.Ordered, want)
	}
	for i := range want {
		if l.Ordered[i] != want[i] {
			t.Errorf("ordered table %d = %+v, want %+v", i, l.Ordered[i], want[i])
		}
	}
	// Every warm-up entry lies in the region the checksum covers.
	for _, e := range l.Entries {
		if strings.Contains(e.MCuPath, "Warm-Up") &&
			(e.Offset < l.Checksum.From || e.Offset+e.Width() > l.Checksum.To) {
			t.Errorf("%s at %#x is outside the checksum region", e.MCuPath, e.Offset)
		}
	}
}

// encodeMMSSBefore is encodeMMSS before it took tenths in the
// minutes-and-seconds form ("00m:02.5s"), kept to prove that every form
// it took still gives the same raw value.
func encodeMMSSBefore(value string) (uint32, error) {
	var tenths int
	if mm, ss, found := strings.Cut(value, ":"); found {
		m, err1 := strconv.Atoi(strings.TrimSuffix(mm, "m"))
		s, err2 := strconv.Atoi(strings.TrimSuffix(ss, "s"))
		if err1 != nil || err2 != nil || m < 0 || s < 0 || m > 99 || s > 59 {
			return 0, errors.New("refused")
		}
		tenths = (m*60 + s) * 10
	} else {
		f, err := strconv.ParseFloat(strings.TrimSuffix(value, "s"), 64)
		if err != nil || f < 0 {
			return 0, errors.New("refused")
		}
		tenths = int(math.Round(f * 10))
		if math.Abs(float64(tenths)-f*10) > 1e-6 {
			return 0, errors.New("refused")
		}
	}
	if tenths > mmssMax*10 {
		return 0, errors.New("refused")
	}
	return uint32(tenths), nil
}

// tenthsTime is the new time form: minutes and seconds with one digit of
// tenths ("00m:02.5s", "3:5.5").
func tenthsTime(value string) bool {
	_, ss, found := strings.Cut(strings.TrimSpace(value), ":")
	return found && strings.Contains(ss, ".")
}

// timeCorpus is a set of times in minutes and seconds, the forms
// encodeMMSS takes and near misses.
func timeCorpus() []string {
	var c []string
	for _, m := range []string{"0", "00", "3", "03", "99", "100", "+3", "-1", ""} {
		for _, s := range []string{"0", "00", "5", "05", "30", "59", "60", "+5", "-5", ""} {
			for _, t := range []string{"", ".0", ".5", ".9", ".55", ".", ".+5", ".a", "..5", "e1"} {
				for _, unit := range [][2]string{{"", ""}, {"m", "s"}, {"m", ""}, {"", "s"}} {
					c = append(c, m+unit[0]+":"+s+t+unit[1])
				}
			}
		}
	}
	return append(c, "2.5s", "2.5", "90s", "5999s", "5999.5s", "6000s", "0", "-", "", "1e1", "0x10")
}

// TestEncodeMMSSOldForms: every time encodeMMSS took before gives the
// same tenths; of the ones it refused, it takes only minutes and seconds
// with one digit of tenths.
func TestEncodeMMSSOldForms(t *testing.T) {
	var taken int
	for _, s := range timeCorpus() {
		before, errBefore := encodeMMSSBefore(s)
		now, errNow := encodeMMSS(s)
		switch {
		case errBefore == nil && (errNow != nil || now != before):
			t.Errorf("%q gave %d, now %d, %v", s, before, now, errNow)
		case errBefore != nil && errNow == nil:
			if !tenthsTime(s) {
				t.Errorf("%q was refused, now %d", s, now)
			}
			taken++
		}
	}
	if taken == 0 {
		t.Error("no time with tenths taken")
	}
}
