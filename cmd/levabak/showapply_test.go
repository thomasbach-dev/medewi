package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/thomasbach-dev/medewi/backup/backuptest"
)

// applyBackup writes a synthetic 3.2 backup: Image32 with Eco 45 and
// Standby 90, and an MCu that lists Standby before Eco.
func applyBackup(t *testing.T, dir string) (mcuPath, mcmPath string) {
	t.Helper()
	img := backuptest.Image32()
	img[0x08AA], img[0x08AC] = 45, 90
	mcmPath = writeImage(t, dir, "2026-11-10T094200Z_3.2.mcm.hex", img)
	mcuPath = write(t, dir, "2026-11-10T094200Z_3.2.mcu.txt", []string{
		backuptest.Cell(0, "Eco..."),
		backuptest.Cell(1, "Standby     90"),
		backuptest.Cell(1, "Eco         45"),
		backuptest.Cell(0, "Cancel"),
	})
	return mcuPath, mcmPath
}

func TestShowApply(t *testing.T) {
	d := t.TempDir()
	applyBackup(t, d)
	code, out, errs := run0(t, "show", "--format", "apply", "--path", "Eco/", d)
	if code != 0 || errs != "" {
		t.Fatalf("code %d err %q", code, errs)
	}
	if want := "{\n  \"Eco/Standby\": \"90\",\n  \"Eco/Eco\": \"45\"\n}\n"; out != want {
		t.Errorf("got\n%s\nwant\n%s", out, want)
	}
	// --newest picks one backup of a directory, as for the other formats.
	if code, out2, _ := run0(t, "show", "--newest", "--format", "apply", "--path", "Eco/", d); code != 0 || out2 != out {
		t.Errorf("--newest: code %d out %q", code, out2)
	}
}

// The whole file, given to write --check as --set edits, changes nothing.
func TestShowApplyRoundTrip(t *testing.T) {
	d := t.TempDir()
	_, mcm := applyBackup(t, d)
	code, out, errs := run0(t, "show", "--format", "apply", mcm)
	if code != 0 {
		t.Fatalf("code %d err %q", code, errs)
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(out), &m); err != nil || len(m) < 300 {
		t.Fatalf("%d settings, %v", len(m), err)
	}
	args := []string{"write", "--check"}
	for p, v := range m {
		args = append(args, "--set", p+"="+v)
	}
	code, out, errs = run0(t, append(args, mcm)...)
	if code != 0 || out != "" || !strings.Contains(errs, "every --set value is already in the image") {
		t.Errorf("write --check: code %d out %q err %q", code, out, errs)
	}
}

func TestShowApplyHideUnset(t *testing.T) {
	d := t.TempDir()
	applyBackup(t, d)
	_, all, _ := run0(t, "show", "--format", "apply", "--path", "Profiles/Edit/1/", d)
	code, out, errs := run0(t, "show", "--format", "apply", "--hide-unset", "--path", "Profiles/Edit/1/", d)
	if code != 0 || !strings.Contains(all, `": "-"`) || strings.Contains(out, `": "-"`) || len(out) >= len(all) {
		t.Errorf("code %d err %q\nall %s\nhidden %s", code, errs, all, out)
	}
}

func TestShowApplyRefuses(t *testing.T) {
	d := t.TempDir()
	mcu, _ := applyBackup(t, d)
	d2 := t.TempDir()
	applyBackup(t, d2)
	damaged := t.TempDir()
	write(t, damaged, "2026-11-10T094200Z_3.2.mcm.hex", []string{":00000001F"})
	noLayout := t.TempDir()
	writeImage(t, noLayout, "2026-11-10T094200Z_9.9.mcm.hex", backuptest.Image32())
	lone := t.TempDir()
	write(t, lone, "2026-11-10T094200Z_3.2.mcu.txt", backuptest.ValidMCu())
	for _, c := range []struct {
		args []string
		code int
		err  string
	}{
		{[]string{"--fields", "path"}, 2, "--fields"},
		{[]string{"--eeprom"}, 2, "--eeprom"},
		{[]string{d, d2}, 2, "exactly one backup"},
		{[]string{damaged}, 1, "damaged"},
		{[]string{noLayout}, 1, "no layout for firmware 9.9"},
		{[]string{lone}, 1, "no MCm file"},
	} {
		args := append([]string{"show", "--format", "apply"}, c.args...)
		if len(c.args) == 0 || strings.HasPrefix(c.args[0], "-") {
			args = append(args, mcu)
		}
		code, out, errs := run0(t, args...)
		if code != c.code || out != "" || !strings.Contains(errs, c.err) {
			t.Errorf("%v: code %d out %q err %q; want %d with %q", c.args, code, out, errs, c.code, c.err)
		}
	}
	// apply is a format of show only.
	for _, sub := range []string{"check", "diff", "write"} {
		if code, _, _ := run0(t, sub, "--format", "apply", mcu); code != 2 {
			t.Errorf("%s --format apply: code %d, want 2", sub, code)
		}
	}
}

func TestShowApplyHelp(t *testing.T) {
	_, _, errs := run0(t, "show", "--help")
	for _, w := range []string{"--format apply", "medewictl settings apply --json", "already set", "medewictl settings show", "text, jsonl, csv or apply"} {
		if !strings.Contains(errs, w) {
			t.Errorf("show --help lacks %q", w)
		}
	}
}
