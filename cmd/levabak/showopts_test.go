package main

import (
	"strings"
	"testing"

	"github.com/thomasbach-dev/medewi/backup/backuptest"
)

func TestShowHideUnset(t *testing.T) {
	d := t.TempDir()
	u := write(t, d, "2026-11-10T094200Z_3.2.mcu.txt", backuptest.ValidMCu())
	_, all, _ := run0(t, "show", u)
	if !strings.Contains(all, "Gamma") {
		t.Fatalf("no unset row to hide: %q", all)
	}
	code, out, errs := run0(t, "show", "--hide-unset", u)
	if code != 0 || strings.Contains(errs, "Gamma") || strings.Contains(out, "Gamma") || !strings.Contains(out, "Alpha/Gain") {
		t.Errorf("code %d out %q err %q", code, out, errs)
	}
	// jsonl and csv too.
	_, out, _ = run0(t, "show", "--hide-unset", "--format", "csv", u)
	if strings.Contains(out, "Gamma") {
		t.Errorf("csv: %q", out)
	}
	// Only unset rows under the path: nothing left, and the warning says so.
	code, out, errs = run0(t, "show", "--hide-unset", "--path", "Gamma", u)
	if code != 0 || out != "" || !strings.Contains(errs, `no rows match --path "Gamma"`) {
		t.Errorf("code %d out %q err %q", code, out, errs)
	}
}

func TestShowHideUnsetEEPROM(t *testing.T) {
	d := t.TempDir()
	m, _ := image32(t, d, "2026-11-10T094200Z_3.2.mcm.hex")
	p := "Profiles/Edit/4/Edit shot.../1/"
	_, all, _ := run0(t, "show", "--eeprom", "--path", p, m)
	if !strings.Contains(all, "0x0675") {
		t.Fatalf("no unset entry to hide: %q", all)
	}
	code, out, _ := run0(t, "show", "--eeprom", "--hide-unset", "--path", p, m)
	if code != 0 || strings.Contains(out, "0x0675") || strings.Contains(out, "0x0677") {
		t.Errorf("code %d out %q", code, out)
	}
}
