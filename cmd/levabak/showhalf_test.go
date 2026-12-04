package main

import (
	"strings"
	"testing"

	"github.com/thomasbach-dev/medewi/backup/backuptest"
)

// show --eeprom needs the MCm file; the message says what to pass.
func TestShowEEPROMWithoutMCm(t *testing.T) {
	d := t.TempDir()
	u := write(t, d, "2026-11-10T094200Z_3.2.mcu.txt", backuptest.ValidMCu())
	code, out, errs := run0(t, "show", "--eeprom", u)
	want := "levabak: 2026-11-10T094200Z_3.2.mcu.txt: no MCm file: --eeprom reads the EEPROM from the MCm file (*.mcm.hex); give that file, or the directory that holds both"
	if code != 2 || out != "" || !strings.Contains(errs, want) {
		t.Errorf("code %d out %q err %q", code, out, errs)
	}

	// Among other backups, one without an MCm file is a warning.
	e := t.TempDir()
	write(t, e, "2026-11-10T094200Z_3.2.mcu.txt", backuptest.ValidMCu())
	write(t, e, "2026-11-11T094200Z_3.2.mcm.hex", eeprom(88))
	code, out, errs = run0(t, "show", "--eeprom", e)
	if code != 0 || !strings.Contains(out, "0x0173") || !strings.Contains(errs, "no MCm file: --eeprom reads") {
		t.Errorf("mixed: code %d out %q err %q", code, out, errs)
	}

	// The settings come from the MCu file.
	m := write(t, t.TempDir(), "2026-11-10T094200Z_3.2.mcm.hex", eeprom(88))
	code, _, errs = run0(t, "show", m)
	want = "levabak: 2026-11-10T094200Z_3.2.mcm.hex: no MCu file: show lists the settings from the MCu file (*.mcu.txt); give that file, or use --eeprom for the EEPROM entries"
	if code != 2 || !strings.Contains(errs, want) {
		t.Errorf("settings without MCu: code %d err %q", code, errs)
	}
}
