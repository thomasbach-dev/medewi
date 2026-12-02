package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/backup/backuptest"
)

// writeImage writes img as an MCm dump into dir and returns its path.
func writeImage(t *testing.T, dir, name string, img []byte) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, backup.EncodeMCm(img, false), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// countTables counts the rows whose name (show, layout) or note (diff)
// is a flow or pressure table point.
func countTables(rows []map[string]any, col string) (flow, pressure int) {
	for _, r := range rows {
		s, _ := r[col].(string)
		switch {
		case strings.HasPrefix(s, "flow test at "):
			flow++
		case strings.HasPrefix(s, "pressure test at "):
			pressure++
		}
	}
	return flow, pressure
}

func TestShowEEPROMTables(t *testing.T) {
	img := make([]byte, 4096)
	none := writeImage(t, t.TempDir(), "2026-11-10T094200Z_3.2.mcm.hex", img)
	backuptest.SetTables32(img, backuptest.FlowCurve(), backuptest.PressureCurve())
	both := writeImage(t, t.TempDir(), "2026-11-11T094200Z_3.2.mcm.hex", img)

	_, out, _ := run0(t, "show", "--eeprom", "--format", "jsonl", none)
	if f, p := countTables(jsonRows(t, out), "name"); f != 0 || p != 0 {
		t.Errorf("no test ran: %d flow, %d pressure rows", f, p)
	}
	_, out, _ = run0(t, "show", "--eeprom", "--format", "jsonl", both)
	rows := jsonRows(t, out)
	if f, p := countTables(rows, "name"); f != 37 || p != 46 {
		t.Errorf("both ran: %d flow, %d pressure rows", f, p)
	}
	want := map[string]string{
		"0x0F54": "flow test has data (0 no, 1 yes) 1 1",
		"0x0F56": "flow test at 0° (ml/min) 400 400",
		"0x0FA0": "pressure test at 120° (bar) 150 1.5",
		"0x0FFA": "pressure test at 0° (bar) 1050 10.5",
	}
	for _, r := range rows {
		off := r["offset"].(string)
		w, ok := want[off]
		if !ok {
			continue
		}
		delete(want, off)
		if got := fmt.Sprint(r["name"], " ", r["raw"], " ", r["value"]); got != w {
			t.Errorf("%s: %q, want %q", off, got, w)
		}
	}
	if len(want) > 0 {
		t.Errorf("rows missing: %v", want)
	}
	// Table entries have no MCu path: --path drops them.
	_, out, _ = run0(t, "show", "--eeprom", "--format", "jsonl", "--path", "PID 1/", both)
	if f, p := countTables(jsonRows(t, out), "name"); f != 0 || p != 0 {
		t.Errorf("--path: %d flow, %d pressure rows", f, p)
	}
}

func TestDiffTablesCmd(t *testing.T) {
	d := t.TempDir()
	a := make([]byte, 4096)
	backuptest.SetTables32(a, nil, backuptest.PressureCurve())
	b := append([]byte(nil), a...)
	backuptest.SetTables32(b, backuptest.FlowCurve(), nil)
	b[backuptest.PressureTable32] = 160 // 150 -> 160 centibar at 120°
	writeImage(t, d, "2026-11-10T094200Z_3.2.mcm.hex", a)
	writeImage(t, d, "2026-11-11T094200Z_3.2.mcm.hex", b)
	_, out, _ := run0(t, "diff", "--format", "jsonl", d)
	rows := jsonRows(t, out)
	if f, p := countTables(rows, "note"); f != 37 || p != 1 {
		t.Errorf("%d flow, %d pressure rows: %s", f, p, out)
	}
	for _, r := range rows {
		if r["key"] == "0x0FA0" {
			if got := fmt.Sprint(r["a"], " ", r["b"], " ", r["note"]); got != "1.50 1.60 pressure test at 120° (bar) (confirmed)" {
				t.Errorf("pressure row %q", got)
			}
		}
		if r["key"] == "0x0F56" && (r["a"] != nil || r["b"] != "400") {
			t.Errorf("flow row %v", r)
		}
	}
	// Text output: an empty a reads "·".
	_, out, _ = run0(t, "diff", d)
	if !strings.Contains(out, "flow test at 5° (ml/min) (likely); no test data in A") ||
		!strings.Contains(out, "·") {
		t.Errorf("text:\n%s", out)
	}
}

func TestLayoutCmdTables(t *testing.T) {
	_, out, _ := run0(t, "layout", "--format", "jsonl")
	rows := jsonRows(t, out)
	if f, p := countTables(rows, "name"); f != 37 || p != 46 {
		t.Errorf("%d flow, %d pressure rows", f, p)
	}
	for _, r := range rows {
		if r["name"] == "pressure test at 120° (bar)" {
			if r["offset"] != "0x0FA0" || r["scale"] != 0.01 {
				t.Errorf("row %v", r)
			}
			return
		}
	}
}
