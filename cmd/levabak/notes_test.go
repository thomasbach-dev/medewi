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

// setpointBackup writes a backup whose MCu shows PID 1/Setpoint without
// a number; the image has profile 2, "LEVER", in use with an own PID 1
// setpoint of 90.0 and the machine-wide 93.0 (stored, unchanged).
func setpointBackup(t *testing.T, dir, ts string, image, blank bool) {
	t.Helper()
	setpointBackupOwn(t, dir, ts, image, blank, 900)
}

// setpointBackupOwn is setpointBackup with the profile's own setpoint in
// tenths of a degree.
func setpointBackupOwn(t *testing.T, dir, ts string, image, blank bool, own int) {
	t.Helper()
	if image {
		img := backuptest.Image32()
		backuptest.SetSlot32(img, 2, "LEVER", map[int]byte{slotPID1C: byte(own), slotPID1C + 1: byte(own >> 8)})
		img[0x04F9] = 2
		writeImage(t, dir, ts+"_3.2.mcm.hex", img)
	}
	v := "Setpoint  93.0\xb0"
	if blank {
		v = "Setpoint      \xb0"
	}
	write(t, dir, ts+"_3.2.mcu.txt", []string{
		backuptest.Cell(0, "PID 1..."),
		backuptest.Cell(1, v),
		backuptest.Cell(0, "Cancel"),
	})
}

const slotPID1C = 0x67

// setpointBackupMachine is a blank-setpoint backup like setpointBackup
// whose machine-wide setpoint is machine tenths of a degree.
func setpointBackupMachine(t *testing.T, dir, ts string, machine int) {
	t.Helper()
	img := backuptest.Image32()
	backuptest.SetSlot32(img, 2, "LEVER", map[int]byte{slotPID1C: 0x84, slotPID1C + 1: 0x03})
	img[0x04F9] = 2
	img[0x0005], img[0x0006] = byte(machine), byte(machine>>8) // the state block's PID 1 setpoint (Image32)
	writeImage(t, dir, ts+"_3.2.mcm.hex", img)
	write(t, dir, ts+"_3.2.mcu.txt", []string{
		backuptest.Cell(0, "PID 1..."),
		backuptest.Cell(1, "Setpoint      \xb0"),
		backuptest.Cell(0, "Cancel"),
	})
}

const hiddenNote = `PID 1/Setpoint: the menu hides the setpoint while profile 2 ("LEVER") has its own PID 1 setpoint; the stored value is unchanged: 93.0°`

func TestShowSetpointNote(t *testing.T) {
	d := t.TempDir()
	setpointBackup(t, d, "2026-11-10T094200Z", true, true)
	code, out, errs := run0(t, "show", "--format", "jsonl", d)
	if code != 0 || strings.Count(errs, "PID 1/Setpoint:") != 1 || !strings.Contains(errs, hiddenNote) {
		t.Errorf("code %d err %q", code, errs)
	}
	// stdout is what it was without the note.
	if !strings.Contains(out, `"value":"°"`) && !strings.Contains(out, `"value":"      °"`) {
		t.Logf("out %q", out)
	}
	// --path that excludes the setpoint, and --eeprom: no note.
	for _, args := range [][]string{{"show", "--path", "Eco/", d}, {"show", "--eeprom", d}} {
		_, _, errs = run0(t, args...)
		if strings.Contains(errs, "PID 1/Setpoint:") {
			t.Errorf("%v: err %q", args, errs)
		}
	}
	// The number is shown: no note.
	d2 := t.TempDir()
	setpointBackup(t, d2, "2026-11-10T094200Z", true, false)
	if _, _, errs = run0(t, "show", d2); strings.Contains(errs, "PID 1/Setpoint") {
		t.Errorf("err %q", errs)
	}
}

// TestShowSetpointNoteEqual: the menu also blanks the cell while the
// profile's own setpoint equals the machine-wide one (#177).
func TestShowSetpointNoteEqual(t *testing.T) {
	d := t.TempDir()
	setpointBackupOwn(t, d, "2026-11-10T094200Z", true, true, 930)
	if _, _, errs := run0(t, "show", d); !strings.Contains(errs, hiddenNote) {
		t.Errorf("err %q", errs)
	}
}

func TestShowSetpointNoteWithoutImage(t *testing.T) {
	d := t.TempDir()
	setpointBackup(t, d, "2026-11-10T094200Z", false, true)
	_, _, errs := run0(t, "show", d)
	want := "PID 1/Setpoint: the menu hides the setpoint while the profile in use has its own PID 1 setpoint; the stored value is unchanged (it is in the MCm image, which is not shown here)"
	if !strings.Contains(errs, want) {
		t.Errorf("err %q", errs)
	}
}

func TestDiffSetpointNote(t *testing.T) {
	d := t.TempDir()
	setpointBackup(t, d, "2026-11-10T094200Z", true, false)
	setpointBackup(t, d, "2026-11-11T094200Z", true, true)
	code, out, errs := run0(t, "diff", "--format", "jsonl", d)
	if code != 0 || strings.Count(errs, hiddenNote) != 1 || !strings.Contains(errs, "2026-11-11T094200Z") {
		t.Errorf("code %d err %q", code, errs)
	}
	found := false
	for _, r := range jsonRows(t, out) {
		found = found || r["key"] == "PID 1/Setpoint"
	}
	if !found {
		t.Errorf("the row is gone: %q", out)
	}
	for _, args := range [][]string{{"diff", "--path", "Eco/", d}, {"diff", "--section", "eeprom", d}} {
		if _, _, errs = run0(t, args...); strings.Contains(errs, "PID 1/Setpoint:") {
			t.Errorf("%v: err %q", args, errs)
		}
	}
}

// TestDiffSetpointRowNote: the PID 1/Setpoint row says in its note which
// side hides the number and what is stored there, so a hidden but equal
// value does not read as a change (#122 usability run).
func TestDiffSetpointRowNote(t *testing.T) {
	note := func(d string) string {
		t.Helper()
		_, out, _ := run0(t, "diff", "--format", "jsonl", "--section", "setting", d)
		for _, r := range jsonRows(t, out) {
			if r["key"] == "PID 1/Setpoint" {
				s, _ := r["note"].(string)
				return s
			}
		}
		t.Fatalf("no PID 1/Setpoint row: %q", out)
		return ""
	}
	d := t.TempDir()
	setpointBackup(t, d, "2026-11-10T094200Z", true, false)
	setpointBackup(t, d, "2026-11-11T094200Z", true, true)
	if got, want := note(d), "b hides it; stored 93.0°: unchanged"; got != want {
		t.Errorf("note %q, want %q", got, want)
	}
	d = t.TempDir() // the other way round
	setpointBackup(t, d, "2026-11-10T094200Z", true, true)
	setpointBackup(t, d, "2026-11-11T094200Z", true, false)
	if got, want := note(d), "a hides it; stored 93.0°: unchanged"; got != want {
		t.Errorf("note %q, want %q", got, want)
	}
	d = t.TempDir() // the stored value changed: no "unchanged"
	setpointBackup(t, d, "2026-11-10T094200Z", true, false)
	setpointBackupMachine(t, d, "2026-11-11T094200Z", 920)
	if got, want := note(d), "b hides it; stored 92.0°"; got != want {
		t.Errorf("note %q, want %q", got, want)
	}
	d = t.TempDir() // the image says no own setpoint: the blank is unexplained, as on stderr
	setpointBackup(t, d, "2026-11-10T094200Z", true, false)
	setpointBackupOwn(t, d, "2026-11-11T094200Z", true, true, 0)
	if got := note(d); got != "" {
		t.Errorf("unexplained blank: note %q, want none", got)
	}
	d = t.TempDir() // no image on the hiding side: nothing to compare
	setpointBackup(t, d, "2026-11-10T094200Z", true, false)
	setpointBackup(t, d, "2026-11-11T094200Z", false, true)
	if got, want := note(d), "b hides it"; got != want {
		t.Errorf("note %q, want %q", got, want)
	}
}
