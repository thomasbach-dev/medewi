package main

import (
	"encoding/csv"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thomasbach-dev/medewi/backup/backuptest"
)

// lastLine is the last non-empty line of s.
func lastLine(s string) string {
	l := strings.Split(strings.TrimRight(s, "\n"), "\n")
	return l[len(l)-1]
}

// manyMCu returns a valid MCu dump with n settings in section Alpha whose
// values start at base.
func manyMCu(n, base int) []string {
	c := backuptest.Cell
	l := []string{c(0, "Alpha...")}
	for i := range n {
		l = append(l, c(1, fmt.Sprintf("V%03d %9d", i, base+i)))
	}
	return append(l, c(0, "Cancel"))
}

// Two lone MCu files: the settings are compared, and the summary says
// that the EEPROM was not.
func TestDiffSummarySaysWhatWasCompared(t *testing.T) {
	d := t.TempDir()
	a := write(t, d, "2026-11-10T094200Z_3.2_x.mcu.txt", mcu("1.0"))
	b := write(t, d, "2026-11-11T094200Z_3.2_y.mcu.txt", mcu("1.0"))
	code, out, errs := run0(t, "diff", a, b)
	want := "settings: no differences; EEPROM: not compared: neither backup has an MCm file"
	if code != 0 || strings.TrimSpace(out) != want {
		t.Errorf("same settings: code %d out %q, want %q", code, out, want)
	}
	if strings.Contains(errs, "no differences") {
		t.Errorf("stderr %q", errs)
	}

	c := write(t, d, "2026-11-12T094200Z_3.2_z.mcu.txt", mcu("2.0"))
	code, out, _ = run0(t, "diff", a, c)
	want = "settings: 1 row differs; EEPROM: not compared: neither backup has an MCm file"
	if code != 0 || lastLine(out) != want {
		t.Errorf("one change: code %d out %q, want last line %q", code, out, want)
	}

	// jsonl and csv keep stdout to rows; the summary goes to stderr.
	code, out, errs = run0(t, "diff", "--format", "jsonl", a, b)
	if code != 0 || out != "" || !strings.Contains(errs, "levabak: settings: no differences; EEPROM: not compared") {
		t.Errorf("jsonl: code %d out %q err %q", code, out, errs)
	}

	pa := write(t, t.TempDir(), "2026-11-12T094200Z_3.2.mcu.txt", mcu("1.0"))
	write(t, filepath.Dir(pa), "2026-11-12T094200Z_3.2.mcm.hex", eeprom(88))
	m := write(t, t.TempDir(), "2026-11-13T094200Z_3.2.mcm.hex", eeprom(88))
	code, out, _ = run0(t, "diff", pa, m)
	if want := "settings: not compared: b has no MCu file; EEPROM: no differences"; code != 0 || strings.TrimSpace(out) != want {
		t.Errorf("only one side has an MCu: code %d out %q, want %q", code, out, want)
	}
}

// With no kind of file on both sides there is nothing to compare.
func TestDiffNothingToCompare(t *testing.T) {
	d := t.TempDir()
	a := write(t, d, "2026-11-10T094200Z_3.2.mcu.txt", mcu("1.0"))
	b := write(t, d, "2026-11-11T094200Z_3.2.mcm.hex", eeprom(88))
	code, out, errs := run0(t, "diff", a, b)
	if code != 2 || out != "" || !strings.Contains(errs, "levabak: nothing to compare: a has only an MCu file, b only an MCm file") {
		t.Errorf("code %d out %q err %q", code, out, errs)
	}
}

func TestDiffSection(t *testing.T) {
	d := t.TempDir()
	write(t, d, "2026-11-10T094200Z_3.2.mcu.txt", mcu("1.0"))
	write(t, d, "2026-11-11T094200Z_3.2.mcu.txt", mcu("2.0"))
	write(t, d, "2026-11-10T094200Z_3.2.mcm.hex", eeprom(88))
	write(t, d, "2026-11-11T094200Z_3.2.mcm.hex", eeprom(90))
	for sec, want := range map[string]string{"setting": "Alpha/Gain", "eeprom": "0x0173"} {
		_, out, _ := run0(t, "diff", "--format", "jsonl", "--section", sec, d)
		rows := jsonRows(t, out)
		if len(rows) != 1 || rows[0]["key"] != want {
			t.Errorf("--section %s: %s", sec, out)
		}
	}
	_, out, _ := run0(t, "diff", "--section", "setting", d)
	if want := "settings: 1 row differs; EEPROM: not shown (--section setting)"; lastLine(out) != want {
		t.Errorf("summary %q, want %q", lastLine(out), want)
	}
	if code, _, errs := run0(t, "diff", "--section", "settings", d); code != 2 || !strings.Contains(errs, `--section "settings"`) {
		t.Errorf("bad section: %d %q", code, errs)
	}
}

func TestDiffLimit(t *testing.T) {
	d := t.TempDir()
	a := write(t, d, "2026-11-10T094200Z_3.2.mcu.txt", manyMCu(120, 0))
	b := write(t, d, "2026-11-11T094200Z_3.2.mcu.txt", manyMCu(120, 1000))
	code, out, _ := run0(t, "diff", a, b)
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	// header, 50 rows, summary, omitted line
	if code != 0 || len(lines) != 53 {
		t.Fatalf("code %d, %d lines:\n%s", code, len(lines), out)
	}
	if want := "settings: 120 rows differ; EEPROM: not compared: neither backup has an MCm file"; lines[51] != want {
		t.Errorf("summary %q", lines[51])
	}
	if want := "showing the first 50 of 120 rows: --limit 0 shows all; --section and --path narrow them"; lines[52] != want {
		t.Errorf("omitted line %q", lines[52])
	}
	_, out, _ = run0(t, "diff", "--limit", "0", a, b)
	if n := strings.Count(out, "\n"); n != 122 {
		t.Errorf("--limit 0: %d lines", n)
	}
	_, out, _ = run0(t, "diff", "--limit", "5", a, b)
	if !strings.Contains(out, "showing the first 5 of 120 rows") {
		t.Errorf("--limit 5: %q", out)
	}
	// jsonl and csv print every row; --limit there is a usage error.
	_, out, _ = run0(t, "diff", "--format", "csv", a, b)
	if recs, err := csv.NewReader(strings.NewReader(out)).ReadAll(); err != nil || len(recs) != 121 {
		t.Errorf("csv: %d records, err %v", len(recs), err)
	}
	if code, _, errs := run0(t, "diff", "--format", "jsonl", "--limit", "5", a, b); code != 2 || !strings.Contains(errs, "--limit") {
		t.Errorf("--limit with jsonl: %d %q", code, errs)
	}
	if code, _, _ := run0(t, "diff", "--limit", "-1", a, b); code != 2 {
		t.Errorf("--limit -1: %d", code)
	}
}

// A long run of changed bytes is shortened in text, never in csv.
func TestDiffLongHexCell(t *testing.T) {
	d := t.TempDir()
	write(t, d, "2026-11-10T094200Z_9.9.mcm.hex", eeprom(0))
	img := make([]byte, 0x180)
	for i := range img {
		img[i] = byte(i) | 1
	}
	var recs []string
	for a := 0; a < len(img); a += 16 {
		recs = append(recs, backuptest.Rec(a, img[a:a+16]))
	}
	write(t, d, "2026-11-11T094200Z_9.9.mcm.hex", append(recs, ":00000001F"))
	_, out, _ := run0(t, "diff", d)
	if len(out) > 1000 || !strings.Contains(out, "… (384 bytes)") {
		t.Errorf("text not shortened (%d bytes): %q", len(out), out)
	}
	_, out, _ = run0(t, "diff", "--format", "csv", d)
	if !strings.Contains(out, strings.Repeat("00", 384)) {
		t.Errorf("csv shortened: %q", out)
	}
}

// The layout warning comes only when EEPROM changes need the layout.
func TestDiffLayoutWarningOnlyWhenNeeded(t *testing.T) {
	d := t.TempDir()
	write(t, d, "2026-11-10T094200Z_3.1.mcu.txt", mcu("1.0"))
	write(t, d, "2026-11-11T094200Z_3.1.mcu.txt", mcu("2.0"))
	write(t, d, "2026-11-10T094200Z_3.1.mcm.hex", eeprom(88))
	write(t, d, "2026-11-11T094200Z_3.1.mcm.hex", eeprom(88))
	if _, _, errs := run0(t, "diff", d); strings.Contains(errs, "layout") {
		t.Errorf("same EEPROM: %q", errs)
	}
	e := t.TempDir()
	write(t, e, "2026-11-10T094200Z_3.1.mcm.hex", eeprom(88))
	write(t, e, "2026-11-11T094200Z_3.1.mcm.hex", eeprom(90))
	if _, _, errs := run0(t, "diff", e); !strings.Contains(errs, "levabak: no layout for firmware 3.1: EEPROM changes are shown as raw bytes, without names") {
		t.Errorf("changed EEPROM: %q", errs)
	}
}
