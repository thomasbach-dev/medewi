package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/thomasbach-dev/medewi/backup/backuptest"
)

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
