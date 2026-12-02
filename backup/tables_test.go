package backup

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/thomasbach-dev/medewi/backup/backuptest"
)

func TestLayout32Tables(t *testing.T) {
	l, _ := LayoutFor("3.2")
	if len(l.Tables) != 2 {
		t.Fatalf("got %d tables, want 2", len(l.Tables))
	}
	flags := map[int]bool{}
	for _, e := range l.Entries {
		if e.Offset == backuptest.FlowFlag32 || e.Offset == backuptest.PressureFlag32 {
			flags[e.Offset] = e.Type == "u8" && e.Confidence == "confirmed"
		}
	}
	if !flags[backuptest.FlowFlag32] || !flags[backuptest.PressureFlag32] {
		t.Errorf("flag entries: %v", flags)
	}
	for _, tc := range []struct {
		tab        Table
		flag, base int
		n          int
		scale      float64
		conf       string
		names      map[int]string // index -> name
	}{
		{l.Tables[0], backuptest.FlowFlag32, backuptest.FlowTable32, 37, 1, "likely", map[int]string{
			0: "flow test at 0° (ml/min)", 1: "flow test at 5° (ml/min)", 36: "flow test at 180° (ml/min)",
		}},
		{l.Tables[1], backuptest.PressureFlag32, backuptest.PressureTable32, 46, 0.01, "confirmed", map[int]string{
			0: "pressure test at 120° (bar)", 1: "pressure test at 118° (bar)", 35: "pressure test at 50° (bar)",
			36: "pressure test at 45° (bar)", 45: "pressure test at 0° (bar)",
		}},
	} {
		if tc.tab.Flag != tc.flag || len(tc.tab.Entries) != tc.n {
			t.Errorf("table at flag %#x: flag %#x, %d entries, want %d", tc.flag, tc.tab.Flag, len(tc.tab.Entries), tc.n)
			continue
		}
		for i, e := range tc.tab.Entries {
			if e.Offset != tc.base+2*i || e.Type != "u16" || e.Scale != tc.scale ||
				e.Confidence != tc.conf || e.Evidence == "" || e.MCuPath != "" {
				t.Errorf("entry %d: %+v", i, e)
			}
			if want, ok := tc.names[i]; ok && e.Name != want {
				t.Errorf("entry %d: name %q, want %q", i, e.Name, want)
			}
		}
	}
	if last := l.Tables[1].Entries[45].Offset; last != 0x0FFA {
		t.Errorf("last pressure point at %#x, want 0x0FFA", last)
	}
}

func TestAtTables(t *testing.T) {
	l, _ := LayoutFor("3.2")
	img := make([]byte, 4096)
	count := func() (flow, pressure int) {
		for _, e := range l.At(img) {
			switch {
			case strings.HasPrefix(e.Name, "flow test at "):
				flow++
			case strings.HasPrefix(e.Name, "pressure test at "):
				pressure++
			}
		}
		return flow, pressure
	}
	// The tests never ran: no table entries.
	if f, p := count(); f != 0 || p != 0 {
		t.Errorf("no test ran: %d flow, %d pressure entries", f, p)
	}
	backuptest.SetTables32(img, backuptest.FlowCurve(), nil)
	if f, p := count(); f != 37 || p != 0 {
		t.Errorf("flow test ran: %d flow, %d pressure entries", f, p)
	}
	backuptest.SetTables32(img, nil, backuptest.PressureCurve())
	if f, p := count(); f != 37 || p != 46 {
		t.Errorf("both ran: %d flow, %d pressure entries", f, p)
	}
	got := map[int]string{}
	for _, e := range l.At(img) {
		_, v, _ := e.Decode(img)
		got[e.Offset] = e.Format(v)
	}
	for off, want := range map[int]string{
		backuptest.FlowTable32: "400", backuptest.FlowTable32 + 2: "399",
		backuptest.PressureTable32: "1.50", 0x0FFA: "10.50",
	} {
		if got[off] != want {
			t.Errorf("%#x = %q, want %q", off, got[off], want)
		}
	}
	// Any flag value but 1 means no data.
	img[backuptest.FlowFlag32] = 0xff
	if f, _ := count(); f != 0 {
		t.Errorf("flag 0xff: %d flow entries", f)
	}
}

func TestDiffTables(t *testing.T) {
	l, _ := LayoutFor("3.2")
	none := make([]byte, 4096)
	flow := make([]byte, 4096)
	backuptest.SetTables32(flow, backuptest.FlowCurve(), nil)

	if got := Diff(mcmBackup(none), mcmBackup(none), l, true); len(got) != 0 {
		t.Errorf("no test on either side: %+v", got)
	}

	// The test ran between A and B: the flag and the whole curve.
	got := Diff(mcmBackup(none), mcmBackup(flow), l, true)
	if len(got) != 1+37 {
		t.Fatalf("got %d rows, want 38: %+v", len(got), got)
	}
	if want := (Change{"eeprom", "0x0F54", "0", "1", "flow test has data (0 no, 1 yes) (confirmed)"}); got[0] != want {
		t.Errorf("flag row %+v, want %+v", got[0], want)
	}
	for i, c := range got[1:] {
		want := Change{
			"eeprom", offsetKey(backuptest.FlowTable32 + 2*i), "",
			fmt.Sprint(backuptest.FlowCurve()[i]),
			fmt.Sprintf("flow test at %d° (ml/min) (likely); no test data in A", 5*i),
		}
		if c != want {
			t.Errorf("row %d: %+v, want %+v", i, c, want)
		}
	}
	back := Diff(mcmBackup(flow), mcmBackup(none), l, true)
	if len(back) != 38 || back[1].A != "400" || back[1].B != "" ||
		!strings.HasSuffix(back[1].Note, "; no test data in B") {
		t.Errorf("the other way: %+v", back[:min(2, len(back))])
	}

	// Both ran, one point differs: one row with the angle.
	flow2 := append([]byte(nil), flow...)
	flow2[backuptest.FlowTable32+2] = 0x86 // 399 -> 390
	got = Diff(mcmBackup(flow), mcmBackup(flow2), l, true)
	want := []Change{{"eeprom", "0x0F58", "399", "390", "flow test at 5° (ml/min) (likely)"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("one point: %+v", got)
	}

	// Neither ran: table bytes are unknown bytes.
	junk := append([]byte(nil), none...)
	junk[0x0FA4] = 7
	got = Diff(mcmBackup(none), mcmBackup(junk), l, true)
	want = []Change{{"eeprom", "0x0FA4", "00", "07", ""}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("no data on either side: %+v", got)
	}
}

func TestDiffPumpDisplayFormat(t *testing.T) {
	c := backuptest.Cell
	lines := func(warm, full, gain string) []string {
		return []string{
			c(0, "Alpha..."), c(1, "Warm  "+warm), c(1, "Full  "+full), c(1, "Gain  "+gain),
			c(0, "Cancel"),
		}
	}
	a := mcuBackup(lines("85\xb0", "-\xb0", "1"))
	b := mcuBackup(lines("3.6ML/S", "7.1ML/S", "2"))
	got := Diff(a, b, Layout{}, false)
	want := []Change{
		{"setting", "Alpha/Warm", "85°", "3.6ML/S", "display format changed (° -> ML/S); stored value not compared"},
		{"setting", "Alpha/Full", "-°", "7.1ML/S", "display format changed (° -> ML/S); stored value not compared"},
		{"setting", "Alpha/Gain", "1", "2", ""},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	got = Diff(b, a, Layout{}, false)
	if len(got) != 3 || got[0].Note != "display format changed (ML/S -> °); stored value not compared" {
		t.Errorf("back: %+v", got)
	}
	// A change within one format is a plain change.
	got = Diff(a, mcuBackup(lines("80\xb0", "-\xb0", "1")), Layout{}, false)
	if len(got) != 1 || got[0].Note != "" {
		t.Errorf("same format: %+v", got)
	}
}
