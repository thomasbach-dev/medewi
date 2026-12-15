package main

import (
	"strings"
	"testing"

	"github.com/thomasbach-dev/medewi/backup/backuptest"
)

// limitBackup writes a synthetic backup whose Profiles/Limit is 1.5 g,
// outside the menu's 0.2-1.0 g, and Eco 45 inside (no range).
func limitBackup(t *testing.T, dir, ts string) {
	t.Helper()
	img := backuptest.Image32()
	img[0x04FD] = 15
	img[0x08AA] = 45
	writeImage(t, dir, ts+"_3.2.mcm.hex", img)
	write(t, dir, ts+"_3.2.mcu.txt", []string{
		backuptest.Cell(0, "Profiles..."),
		backuptest.Cell(1, "Limit      1.5g"),
		backuptest.Cell(0, "Cancel"),
	})
}

const limitWarning = "Profiles/Limit: 1.5 g is outside 0.2–1.0 g (menu, 2026-12-07)"

func TestCheckOutOfRange(t *testing.T) {
	d := t.TempDir()
	limitBackup(t, d, "2026-11-10T094200Z")
	code, _, errs := run0(t, "check", d)
	if code != 0 {
		t.Errorf("code %d: a warning does not change the exit code; err %q", code, errs)
	}
	if !strings.Contains(errs, limitWarning) {
		t.Errorf("err %q", errs)
	}
	if strings.Contains(errs, "Eco/Eco") {
		t.Errorf("an entry without a range: %q", errs)
	}
	// jsonl: same warning, rows unchanged (none).
	code, out, errs := run0(t, "check", "--format", "jsonl", d)
	if code != 0 || out != "" || !strings.Contains(errs, limitWarning) {
		t.Errorf("jsonl: code %d out %q err %q", code, out, errs)
	}
}

func TestShowOutOfRangeFlag(t *testing.T) {
	d := t.TempDir()
	limitBackup(t, d, "2026-11-10T094200Z")
	_, out, _ := run0(t, "show", "--format", "jsonl", d)
	n := 0
	for _, r := range jsonRows(t, out) {
		if r["path"] == "Profiles/Limit" {
			n++
			if r["flag"] != "out-of-range" {
				t.Errorf("row %v", r)
			}
		} else if r["flag"] != nil {
			t.Errorf("row %v", r)
		}
	}
	if n != 1 {
		t.Errorf("%d Limit rows", n)
	}
	// --eeprom: the entry's row.
	_, out, _ = run0(t, "show", "--eeprom", "--format", "jsonl", d)
	for _, r := range jsonRows(t, out) {
		want := any(nil)
		if r["name"] == "Profiles: limit (g)" {
			want = "out-of-range"
		}
		if r["flag"] != want {
			t.Errorf("row %v", r)
		}
	}
	// Text: the flag column shows up only when a row has a flag.
	_, out, _ = run0(t, "show", "--path", "Profiles/", d)
	if !strings.Contains(out, "out-of-range") {
		t.Errorf("text: %q", out)
	}
}
