package backup

import (
	"strings"
	"testing"

	"github.com/thomasbach-dev/medewi/backup/backuptest"
)

// TestParseProfileRoundTrip: the fields of a machine read parse to the
// same identity string.
func TestParseProfileRoundTrip(t *testing.T) {
	for _, p := range []Profile{baseProfile(), {Shot: []Point{{TimeS: f(1), Bar: f(6)}, {Bar: f(9)}}, End: "full power"}} {
		got, err := ParseProfile([]byte(p.Fields()))
		if err != nil {
			t.Fatalf("%s: %v", p.Fields(), err)
		}
		if got.Fields() != p.Fields() {
			t.Errorf("got\n%s\nwant\n%s", got.Fields(), p.Fields())
		}
	}
}

// TestParseProfileCanonical: what a machine read could not give in that
// form comes out as a machine read gives it.
func TestParseProfileCanonical(t *testing.T) {
	want := Profile{Shot: []Point{{TimeS: f(0.3), Bar: f(9)}}, End: "stop", PIWaitS: 0.3}.Fields()
	for name, in := range map[string]string{
		"trailing unset points": `{"shot":[{"time_s":0.3,"bar":9},{"time_s":null,"bar":null}],"end":"stop","pi_wait_s":0.3}`,
		"float noise":           `{"shot":[{"time_s":0.30000000000000004,"bar":9.0}],"end":"stop","pi_wait_s":0.3}`,
		"missing keys, order":   `{"end":"stop","pi_wait_s":0.3,"shot":[{"bar":9,"time_s":0.3}]}`,
	} {
		got, err := ParseProfile([]byte(in))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got.Fields() != want {
			t.Errorf("%s: got\n%s\nwant\n%s", name, got.Fields(), want)
		}
	}
}

// TestParseProfileAllProblems: every problem is named, on one line.
func TestParseProfileAllProblems(t *testing.T) {
	_, err := ParseProfile([]byte(`{"shot":[{"time_s":1,"bar":9}],"end":"halt","pi_wait_s":0.25}`))
	if err == nil || strings.Contains(err.Error(), "\n") || !strings.Contains(err.Error(), "pi_wait_s: 0.25") || !strings.Contains(err.Error(), "; end:") {
		t.Errorf("%v", err)
	}
}

func TestParseProfileRefuses(t *testing.T) {
	ok := `"shot":[{"time_s":1,"bar":9}],"end":"stop"`
	for name, c := range map[string]struct{ in, want string }{
		"not json":       {`{`, "JSON"},
		"unknown key":    {`{` + ok + `,"pressure":9}`, `unknown field "pressure"`},
		"trailing data":  {`{` + ok + `} {}`, "one JSON object"},
		"empty":          {`{"end":"stop"}`, "empty"},
		"end":            {`{"shot":[{"time_s":1,"bar":9}],"end":"halt"}`, `end: "halt"`},
		"no end":         {`{"shot":[{"time_s":1,"bar":9}]}`, "end"},
		"ten points":     {`{"shot":[` + strings.Repeat(`{"time_s":1,"bar":9},`, 9) + `{"time_s":1,"bar":9}],"end":"stop"}`, "shot: 10 points"},
		"hundredths":     {`{` + ok + `,"pi_wait_s":0.25}`, "pi_wait_s: 0.25"},
		"negative":       {`{` + ok + `,"track_s":-1}`, "track_s: -1"},
		"byte too large": {`{` + ok + `,"resize_s_bar":25.6}`, "resize_s_bar: 25.6"},
		"repeat":         {`{` + ok + `,"pi_repeat":256}`, "pi_repeat: 256"},
		"cue":            {`{` + ok + `,"cue_s":-1}`, "cue_s: -1"},
		"point bar":      {`{"shot":[{"time_s":1,"bar":6535.5}],"end":"stop"}`, "shot point 1: bar: 6535.5"},
		"point time":     {`{"pi":[{"time_s":-0.1,"bar":1}],` + ok + `}`, "pi point 1: time_s: -0.1"},
		"pid1 zero":      {`{` + ok + `,"pid1_c":0}`, "pid1_c: 0"},
		"pid2 large":     {`{` + ok + `,"pid2_c":6553.6}`, "pid2_c: 6553.6"},
	} {
		_, err := ParseProfile([]byte(c.in))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want an error with %q", name, err, c.want)
		}
	}
}

func TestCheckLabel(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"LEVER", "LEVER"}, {"  Café 9 ", "Café 9"}, {"", ""}, {"123456789", "123456789"},
	} {
		if got, err := CheckLabel(c.in); err != nil || got != c.want {
			t.Errorf("%q: %q, %v; want %q", c.in, got, err, c.want)
		}
	}
	for _, in := range []string{"1234567890", "tab\there", "π", "x\u0085"} {
		if _, err := CheckLabel(in); err == nil {
			t.Errorf("%q: no error", in)
		}
	}
}

// TestParseProfileEdgesFromImage: a slot decoded from an image at the
// encoding's edges parses back to the same identity. Each raw value is
// the largest or smallest the decoder takes.
func TestParseProfileEdgesFromImage(t *testing.T) {
	l, _ := LayoutFor("3.2")
	img := backuptest.Image32()
	u16 := func(m map[int]byte, off, v int) { m[off], m[off+1] = byte(v), byte(v>>8) }
	raw := map[int]byte{
		slotPIRepeat32: 255, slotPIWait32: 255, slotResizePI32: 255, slotResizeS32: 255,
		slotEnd32: 2, slotTrackFlow32: 255, slotTrackS32: 255, slotCue32: 255,
	}
	u16(raw, slotPI32, 1)             // time 0.0
	u16(raw, slotPI32+2, 181)         // bar 0.0
	u16(raw, slotShot32+4*8, 65535)   // point 9: time 6553.4
	u16(raw, slotShot32+4*8+2, 65535) // bar 6535.4
	u16(raw, slotPID1C32, 1)          // 0.1
	u16(raw, slotPID2C32, 65535)      // 6553.5
	backuptest.SetSlot32(img, 1, "EDGE", raw)
	m, err := l.Machine(img)
	if err != nil {
		t.Fatal(err)
	}
	p := m.Slots[0].Profile
	if len(p.Shot) != 9 || *p.Shot[8].TimeS != 6553.4 || *p.Shot[8].Bar != 6535.4 || *p.PID1C != 0.1 || *p.PID2C != 6553.5 {
		t.Fatalf("decoded %s", p.Fields())
	}
	got, err := ParseProfile([]byte(p.Fields()))
	if err != nil {
		t.Fatal(err)
	}
	if got.Fields() != p.Fields() {
		t.Errorf("got\n%s\nwant\n%s", got.Fields(), p.Fields())
	}
}
