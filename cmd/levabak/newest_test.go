package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/backup/backuptest"
)

// newestDir holds three complete backups, then a lone newer MCu file and
// an edited image. The oldest by name has the newest mtime.
func newestDir(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	for _, ts := range []string{"2026-11-10T094200Z", "2026-11-12T094200Z", "2026-11-11T094200Z"} {
		write(t, d, ts+"_3.2.mcu.txt", backuptest.ValidMCu())
		write(t, d, ts+"_3.2.mcm.hex", eeprom(88))
	}
	write(t, d, "2026-11-13T094200Z_3.2_lone.mcu.txt", backuptest.ValidMCu())
	old := filepath.Join(d, "2026-11-10T094200Z_3.2.mcu.txt")
	if err := os.Chtimes(old, time.Now().Add(time.Hour), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestNewest(t *testing.T) {
	d := newestDir(t)
	for _, sub := range [][]string{{"show", "--newest"}, {"check", "--newest"}, {"write", "--check", "--newest"}} {
		code, out, errs := run0(t, append(sub, d)...)
		if code != 0 || !strings.Contains(errs, "newest backup: ") || !strings.Contains(errs, "2026-11-12T094200Z_3.2.mcu.txt") {
			t.Errorf("%v: code %d err %q", sub, code, errs)
		}
		if strings.Contains(out, "newest") || strings.Contains(out, "2026-11-11") || strings.Contains(out, "2026-11-13") {
			t.Errorf("%v: stdout %q", sub, out)
		}
	}
	// One backup shown, not all.
	_, out, _ := run0(t, "show", "--newest", "--format", "csv", "--fields", "src", d)
	if n := len(strings.Split(strings.TrimSpace(out), "\n")); n != 1+7 || strings.Contains(out, "2026-11-10") {
		t.Errorf("rows: %q", out)
	}
	// Without --newest a directory still means every backup.
	_, out, _ = run0(t, "show", "--format", "csv", "--fields", "src", d)
	if !strings.Contains(out, "2026-11-10") || !strings.Contains(out, "2026-11-11") {
		t.Errorf("default changed: %q", out)
	}
}

func TestNewestErrors(t *testing.T) {
	empty := t.TempDir()
	lone := t.TempDir()
	write(t, lone, "2026-11-13T094200Z_3.2.mcu.txt", backuptest.ValidMCu())
	for name, dir := range map[string]string{"empty": empty, "no complete backup": lone} {
		for _, sub := range []string{"show", "check", "write"} {
			args := []string{sub, "--newest"}
			if sub == "write" {
				args = append(args, "--check")
			}
			code, out, errs := run0(t, append(args, dir)...)
			if code != 1 || out != "" || !strings.Contains(errs, "no complete backup") {
				t.Errorf("%s %s: code %d out %q err %q", name, sub, code, out, errs)
			}
		}
	}
}

// diff --newest compares the two newest complete backups, the older as A.
func TestDiffNewest(t *testing.T) {
	d := newestDir(t)
	// The two newest differ in Gain: the row shows the older as a.
	write(t, d, "2026-11-11T094200Z_3.2.mcu.txt", mcu("1.0"))
	write(t, d, "2026-11-12T094200Z_3.2.mcu.txt", mcu("2.0"))
	code, out, errs := run0(t, "diff", "--newest", "--format", "csv", d)
	if code != 0 {
		t.Fatalf("code %d err %q", code, errs)
	}
	if !strings.Contains(errs, "newest backups: a 2026-11-11T094200Z_3.2.mcu.txt, b 2026-11-12T094200Z_3.2.mcu.txt") {
		t.Errorf("stderr %q does not name the pick, older as a", errs)
	}
	if strings.Contains(errs, "2026-11-10") {
		t.Errorf("stderr %q names the oldest backup", errs)
	}
	if !strings.HasPrefix(out, "section,key,a,b,note\n") || !strings.Contains(out, "Alpha/Gain,1.0%°,2.0%°,") {
		t.Errorf("stdout %q; want the Gain row with a 1.0, b 2.0", out)
	}
}

func TestDiffNewestErrors(t *testing.T) {
	one := t.TempDir()
	write(t, one, "2026-11-12T094200Z_3.2.mcu.txt", backuptest.ValidMCu())
	write(t, one, "2026-11-12T094200Z_3.2.mcm.hex", eeprom(88))
	write(t, one, "2026-11-13T094200Z_3.2.mcu.txt", backuptest.ValidMCu())
	for name, dir := range map[string]string{"empty": t.TempDir(), "one complete backup": one} {
		code, out, errs := run0(t, "diff", "--newest", dir)
		if code != 1 || out != "" || !strings.Contains(errs, "needs two complete backups") {
			t.Errorf("%s: code %d out %q err %q", name, code, out, errs)
		}
	}
}

// Without --newest, more than two backups is a usage error that offers
// --newest.
func TestDiffManyOffersNewest(t *testing.T) {
	d := newestDir(t)
	code, _, errs := run0(t, "diff", d)
	if code != 2 || !strings.Contains(errs, "levabak diff --newest") {
		t.Errorf("code %d err %q", code, errs)
	}
}
