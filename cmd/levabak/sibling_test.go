package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/thomasbach-dev/medewi/backup/backuptest"
)

// diff of two MCu files takes their MCm files along and says so in one
// line on stderr, with the way to compare the settings alone. Not with
// --section setting, and not when the files were named.
func TestDiffSaysSiblings(t *testing.T) {
	d := t.TempDir()
	a := write(t, d, "2026-11-10T094200Z_3.2.mcu.txt", backuptest.ValidMCu())
	am := write(t, d, "2026-11-10T094200Z_3.2.mcm.hex", eeprom(88))
	b := write(t, d, "2026-11-11T094200Z_3.2.mcu.txt", backuptest.ValidMCu())
	bm := write(t, d, "2026-11-11T094200Z_3.2.mcm.hex", eeprom(90))
	want := "levabak: took the MCm files next to them along (" + filepath.Base(am) + ", " + filepath.Base(bm) +
		"); --section setting compares the settings alone\n"
	_, _, errs := run0(t, "diff", a, b)
	if !strings.Contains(errs, want) || strings.Count(errs, "took the") != 1 {
		t.Errorf("stderr %q, want the line %q", errs, want)
	}
	for _, args := range [][]string{
		{"diff", "--section", "setting", a, b},
		{"diff", a, am, b, bm},
	} {
		if _, _, errs := run0(t, args...); strings.Contains(errs, "took the") {
			t.Errorf("%v: stderr %q", args, errs)
		}
	}
	// The other way round: MCm files named, MCu files taken along.
	_, _, errs = run0(t, "diff", am, bm)
	if !strings.Contains(errs, "took the MCu files next to them along (") || !strings.Contains(errs, "--section eeprom compares the EEPROM alone") {
		t.Errorf("MCm files named: stderr %q", errs)
	}
}

// A single file is paired with the file of the same stem next to it.
func TestSiblingPaired(t *testing.T) {
	d := t.TempDir()
	u := write(t, d, "2026-11-10T094200Z_3.2.mcu.txt", backuptest.ValidMCu())
	m := write(t, d, "2026-11-10T094200Z_3.2.mcm.hex", eeprom(88))
	for _, arg := range []string{u, m} {
		_, _, errs := run0(t, "check", "--format", "jsonl", arg)
		if strings.Contains(errs, "unpaired") || strings.Contains(errs, "not checked") {
			t.Errorf("check %s: stderr %q", filepath.Base(arg), errs)
		}
	}
	_, out, errs := run0(t, "show", "--eeprom", "--format", "jsonl", u)
	if !strings.Contains(out, `"0x0173"`) || strings.Contains(errs, "unpaired") {
		t.Errorf("show --eeprom of the MCu file: %q %q", out, errs)
	}
}
