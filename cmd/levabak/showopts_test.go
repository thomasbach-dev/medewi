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

func TestShowFields(t *testing.T) {
	d := t.TempDir()
	u := write(t, d, "2026-11-10T094200Z_3.2.mcu.txt", backuptest.ValidMCu())
	_, plain, _ := run0(t, "show", u)
	if !strings.HasPrefix(plain, "src ") {
		t.Fatalf("the default output changed: %q", plain)
	}
	code, out, _ := run0(t, "show", "--fields", "path,value", u)
	first, _, _ := strings.Cut(out, "\n")
	if code != 0 || strings.Fields(first)[0] != "path" || strings.Contains(out, ".mcu.txt") || !strings.Contains(out, "Alpha/Gain") {
		t.Errorf("code %d out %q", code, out)
	}
	// The order is the one given; number is a column only when asked for.
	_, out, _ = run0(t, "show", "--format", "csv", "--fields", "value,path,number", u)
	if first, _, _ := strings.Cut(out, "\n"); first != "value,path,number" {
		t.Errorf("csv header %q", first)
	}
	_, out, _ = run0(t, "show", "--format", "jsonl", "--fields", "path,number", u)
	if got := keys(t, out); got != "path number" {
		t.Errorf("jsonl keys %q", got)
	}
	// --eeprom has its own columns.
	m, _ := image32(t, d, "2026-11-10T094200Z_3.2.mcm.hex")
	code, out, _ = run0(t, "show", "--eeprom", "--fields", "offset,name", m)
	if first, _, _ := strings.Cut(out, "\n"); code != 0 || strings.Fields(first)[0] != "offset" {
		t.Errorf("eeprom: code %d out %q", code, out)
	}
	for _, args := range [][]string{
		{"--fields", "path,nope", u},
		{"--fields", "offset", u}, // an EEPROM column, not a settings one
		{"--fields", "", u},
	} {
		code, out, errs := run0(t, append([]string{"show"}, args...)...)
		if args[1] == "" {
			if code != 0 || out != plain {
				t.Errorf("empty --fields: code %d", code)
			}
			continue
		}
		if code != 2 || out != "" || !strings.Contains(errs, "--fields: unknown columns") {
			t.Errorf("%v: code %d out %q err %q", args, code, out, errs)
		}
	}
}

// A usage error (an unknown column) comes before the files are read.
func TestShowFieldsUnknownBeforeFiles(t *testing.T) {
	missing := t.TempDir() + "/missing.mcu.txt"
	for _, args := range [][]string{
		{"show", "--fields", "nosuch", missing},
		{"show", "--eeprom", "--fields", "path", missing}, // a settings column, not an EEPROM one
	} {
		code, out, errs := run0(t, args...)
		if code != 2 || out != "" || !strings.Contains(errs, "--fields: unknown columns") {
			t.Errorf("%v: code %d out %q err %q", args, code, out, errs)
		}
	}
}
