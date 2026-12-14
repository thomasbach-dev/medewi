package logview

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func testShots() []Shot {
	f := func(v float64) *float64 { return &v }
	start := time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC)
	full := Shot{
		Run:     Run{N: 3, Kind: RunShot, Start: start, Duration: 30 * time.Second, First: Point{Offset: 12500 * time.Millisecond}},
		Profile: "TEST A", PIS: f(7.25), PIGapS: f(0.25), PIML: f(15), Skips: []float64{2.6, 3.1},
		MainS: f(22.75), FlowStart: f(4.1), FlowEnd: f(5.2), FlowRise: f(1.1), BarStart: f(8), BarEnd: f(6.5),
		TempStart: f(93), TempEnd: f(91), Ready: "yes", ReadyS: f(120),
	}
	empty := Shot{
		Run:     Run{N: 5, Kind: RunShot, Duration: 4 * time.Second, First: Point{Offset: 60 * time.Second}},
		Profile: "TEST B", TempStart: f(93), Notes: []string{"the shot ended in pre-infusion", "ready: no [READY]"},
	}
	return []Shot{full, empty}
}

func TestWriteShotsText(t *testing.T) {
	var b bytes.Buffer
	if err := WriteShots(&b, FormatText, testShots(), time.UTC); err != nil {
		t.Fatal(err)
	}
	ls := strings.Split(strings.TrimSpace(b.String()), "\n")
	if len(ls) != 3 {
		t.Fatalf("output:\n%s", b.String())
	}
	h := strings.Fields(ls[0])
	want := strings.Fields(strings.ToUpper(strings.Join(ShotColumns, " ")))
	if strings.Join(h, " ") != strings.Join(want, " ") {
		t.Errorf("header %v", h)
	}
	for _, w := range []string{"2026-11-10 10:00:00.000", `"TEST A"`, " 2.6,3.1 ", " 7.25 ", " yes ", " 120 "} {
		if !strings.Contains(ls[1], w) {
			t.Errorf("row lacks %q: %s", w, ls[1])
		}
	}
	if !strings.Contains(ls[2], `"the shot ended in pre-infusion; ready: no [READY]"`) || strings.Count(ls[2], " - ") < 10 {
		t.Errorf("empty row: %s", ls[2])
	}
}

func TestWriteShotsCSV(t *testing.T) {
	var b bytes.Buffer
	if err := WriteShots(&b, FormatCSV, testShots(), nil); err != nil {
		t.Fatal(err)
	}
	ls := strings.Split(strings.TrimSpace(b.String()), "\n")
	if ls[0] != strings.Join(ShotColumns, ",") {
		t.Errorf("header %s", ls[0])
	}
	if !strings.HasPrefix(ls[1], "3,2026-11-10T10:00:00.000Z,12.5,30,TEST A,7.25,15,0.25,2.6 3.1,22.75,") {
		t.Errorf("row %s", ls[1])
	}
	if !strings.HasPrefix(ls[2], "5,,60,4,TEST B,,,,,,,,,,,93,,,,") {
		t.Errorf("empty row %s", ls[2])
	}
}

func TestWriteShotsJSONL(t *testing.T) {
	var b bytes.Buffer
	if err := WriteShots(&b, FormatJSONL, testShots(), nil); err != nil {
		t.Fatal(err)
	}
	ls := strings.Split(strings.TrimSpace(b.String()), "\n")
	var full, empty map[string]any
	if err := json.Unmarshal([]byte(ls[0]), &full); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(ls[1]), &empty); err != nil {
		t.Fatal(err)
	}
	if len(full) != len(ShotColumns) {
		t.Errorf("%d keys, want %d", len(full), len(ShotColumns))
	}
	if sk, _ := full["skips"].([]any); len(sk) != 2 || sk[1] != 3.1 || full["pi_s"] != 7.25 || full["ready"] != "yes" {
		t.Errorf("full: %s", ls[0])
	}
	if sk, ok := empty["skips"].([]any); !ok || len(sk) != 0 || empty["pi_s"] != nil || empty["ready"] != nil || empty["start"] != nil {
		t.Errorf("empty: %s", ls[1])
	}
	if n, _ := empty["notes"].([]any); len(n) != 2 {
		t.Errorf("notes: %s", ls[1])
	}
}
