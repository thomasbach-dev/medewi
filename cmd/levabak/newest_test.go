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
