package main

import (
	"strings"
	"testing"

	"github.com/thomasbach-dev/medewi/backup/backuptest"
)

// The verdict says what was checked; plain "ok" only for a whole check.
func TestCheckVerdictSaysWhatWasChecked(t *testing.T) {
	d := t.TempDir()
	write(t, d, "2026-11-10T094200Z_3.2.mcu.txt", backuptest.ValidMCu())
	write(t, d, "2026-11-10T094200Z_3.2.mcm.hex", eeprom(88))
	write(t, d, "2026-11-11T094200Z_3.1.mcu.txt", backuptest.ValidMCu())
	write(t, d, "2026-11-11T094200Z_3.1.mcm.hex", eeprom(88))
	write(t, d, "2026-11-12T094200Z_3.2_u.mcu.txt", backuptest.ValidMCu())
	write(t, d, "2026-11-13T094200Z_3.2_m.mcm.hex", eeprom(88))
	u := backuptest.ValidMCu()
	write(t, d, "2026-11-14T094200Z_3.2_bad.mcu.txt", u[:len(u)-1])
	code, out, errs := run0(t, "check", d)
	if code != 1 {
		t.Errorf("code %d", code)
	}
	want := []string{
		"2026-11-10T094200Z_3.2.mcu.txt: ok",
		"2026-11-11T094200Z_3.1.mcu.txt: settings ok, EEPROM ok; not checked against each other: no layout for firmware 3.1",
		"2026-11-12T094200Z_3.2_u.mcu.txt: settings ok; EEPROM not checked: no MCm file",
		"2026-11-13T094200Z_3.2_m.mcm.hex: EEPROM ok; settings not checked: no MCu file",
		"2026-11-14T094200Z_3.2_bad.mcu.txt: damaged, 1 problem, 1 damaged region (lines 8-8); EEPROM not checked: no MCm file",
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	got := lines[len(lines)-len(want):]
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("verdicts:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// The verdicts say it all: no warnings about the halves or the layout.
	if strings.Contains(errs, "not checked") || strings.Contains(errs, "no layout") {
		t.Errorf("stderr %q", errs)
	}

	// jsonl and csv have no verdicts: the warnings say it there.
	_, _, errs = run0(t, "check", "--format", "jsonl", d)
	for _, w := range []string{
		"levabak: no layout for firmware 3.1: the settings were not checked against the EEPROM\n",
		"levabak: 2026-11-12T094200Z_3.2_u.mcu.txt: no MCm file: the EEPROM was not checked\n",
		"levabak: 2026-11-13T094200Z_3.2_m.mcm.hex: no MCu file: the settings were not checked\n",
	} {
		if !strings.Contains(errs, w) {
			t.Errorf("jsonl stderr lacks %q:\n%s", w, errs)
		}
	}
}
