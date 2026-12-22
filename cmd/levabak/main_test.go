package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/thomasbach-dev/medewi/backup/backuptest"
)

// run0 runs levabak and returns the exit code, stdout and stderr.
func run0(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(args, &out, &errb)
	return code, out.String(), errb.String()
}

func write(t *testing.T, dir, name string, lines []string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\r\n")+"\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// eeprom returns an MCm dump whose image holds kc (u16, tenths) at 0x0173.
func eeprom(kc uint16) []string {
	img := make([]byte, 0x180)
	img[0x173], img[0x174] = byte(kc), byte(kc>>8)
	var lines []string
	for a := 0; a < len(img); a += 16 {
		lines = append(lines, backuptest.Rec(a, img[a:a+16]))
	}
	return append(lines, ":00000001F")
}

// mcu returns ValidMCu with its Gain value replaced.
func mcu(gain string) []string {
	l := backuptest.ValidMCu()
	l[1] = backuptest.Cell(1, "Gain     "+gain+"%\xb0")
	return l
}

func jsonRows(t *testing.T, s string) []map[string]any {
	t.Helper()
	var rows []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		if l == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("bad jsonl %q: %v", l, err)
		}
		rows = append(rows, m)
	}
	return rows
}

// keys returns the key order of the first JSON object in s.
func keys(t *testing.T, s string) string {
	t.Helper()
	_, body, _ := strings.Cut(s, "{")
	dec := json.NewDecoder(strings.NewReader("{" + body))
	var order []string
	if _, err := dec.Token(); err != nil {
		t.Fatal(err)
	}
	for dec.More() {
		k, _ := dec.Token()
		order = append(order, k.(string))
		var v any
		if err := dec.Decode(&v); err != nil {
			t.Fatal(err)
		}
	}
	return strings.Join(order, " ")
}

// allHelp is levabak --help and every SUBCOMMAND --help.
func allHelp(t *testing.T) string {
	t.Helper()
	_, _, all := run0(t, "--help")
	for _, h := range subHelps {
		_, _, errs := run0(t, h.name, "--help")
		all += errs
	}
	return all
}

// TestHelpBare: levabak --help is short: the subcommands, what levabak
// touches, the rules all of them share and a few examples; --newest,
// --path and each subcommand's part are on the pages that take them (#122).
func TestHelpBare(t *testing.T) {
	code, _, errs := run0(t, "--help")
	if code != 0 {
		t.Fatalf("code %d", code)
	}
	for _, w := range []string{"BACKUP, for all subcommands", "Exit codes", "\nTouches: ", "levabak SUBCOMMAND --help", "license key"} {
		if !strings.Contains(errs, w) {
			t.Errorf("--help lacks %q", w)
		}
	}
	for _, h := range subHelps {
		if !strings.Contains(errs, "\n  "+h.name+" ") || strings.Contains(errs, "usage: levabak [--firmware V] "+h.name) {
			t.Errorf("--help: %s not listed, or its page is in it", h.name)
		}
	}
	for _, w := range []string{"take --newest", "take --path PREFIX"} {
		if strings.Contains(errs, w) {
			t.Errorf("--help holds %q", w)
		}
	}
	if n := strings.Count(errs, "\n"); n > 60 {
		t.Errorf("--help has %d lines, want at most 60", n)
	}
	for sub, w := range map[string]string{"check": "--newest", "show": "--path PREFIX", "diff": "--path PREFIX", "write": "--newest"} {
		_, _, page := run0(t, sub, "--help")
		if w == "--newest" && !strings.Contains(page, `"Newest" is the time in the file names`) {
			t.Errorf("%s --help lacks the --newest rules", sub)
		}
		if w == "--path PREFIX" && !strings.Contains(page, "a plain case-sensitive string prefix") {
			t.Errorf("%s --help lacks the --path rules", sub)
		}
	}
}

func TestHelp(t *testing.T) {
	errs := allHelp(t)
	for _, w := range []string{"check", "show", "diff", "layout", "license key", "Exit codes", "problems are rows on stdout", "no header", "past the end of the image", "uses A's", "--path", "·", "pid1.csv", "damaged region", "section only in", "silences", "write", "--set PATH=VALUE", "mode 0600", "no byte goes to the machine", "To send an image to the machine, see levarestore --help."} {
		if !strings.Contains(errs, w) {
			t.Errorf("help lacks %q", w)
		}
	}
	code, _, errs := run0(t, "check", "--help")
	if code != 0 || !strings.Contains(errs, "usage: levabak") || !strings.Contains(errs, "--format") ||
		!strings.Contains(errs, "levabak --help") {
		t.Errorf("check --help: %d\n%s", code, errs)
	}
	if code, _, _ := run0(t, "bogus"); code != 2 {
		t.Errorf("unknown subcommand: %d", code)
	}
	if code, _, _ := run0(t); code != 2 {
		t.Errorf("no subcommand: %d", code)
	}
}

func TestCheckGood(t *testing.T) {
	d := t.TempDir()
	p := write(t, d, "2026-11-10T094200Z_3.2.mcu.txt", backuptest.ValidMCu())
	write(t, d, "2026-11-10T094200Z_3.2.mcm.hex", eeprom(0))
	code, out, _ := run0(t, "check", p)
	if code != 0 || strings.TrimSpace(out) != filepath.Base(p)+": ok" {
		t.Errorf("code %d out %q", code, out)
	}
}

func TestCheckDamaged(t *testing.T) {
	d := t.TempDir()
	u := backuptest.ValidMCu()
	p := write(t, d, "2026-11-10T094200Z_3.2.mcu.txt", u[:len(u)-1]) // no Cancel
	code, out, _ := run0(t, "check", p)
	if code != 1 || !strings.Contains(out, filepath.Base(p)+": damaged, 1 problem,") {
		t.Errorf("code %d out %q", code, out)
	}
	code, out, _ = run0(t, "check", "--format", "jsonl", p)
	if code != 1 {
		t.Fatal(code)
	}
	if got := keys(t, out); got != "src note line kind problem" {
		t.Errorf("keys %q", got)
	}
	rows := jsonRows(t, out)
	if _, ok := rows[0]["line"].(float64); !ok || rows[0]["kind"] != "mcu" {
		t.Errorf("row %v", rows[0])
	}
}

// A problem's row names the file it is in: the MCm file for an mcm
// problem, also when the MCu file was named; the MCu file for a pair
// problem (as the src of a backup always was).
func TestCheckRowNamesTheFile(t *testing.T) {
	d := t.TempDir()
	u := append([]string{backuptest.Cell(0, "PID 1..."), backuptest.Cell(1, "Kc    9.9 %/°")},
		backuptest.ValidMCu()...)
	pu := write(t, d, "2026-11-10T094200Z_3.2.mcu.txt", u)
	m := eeprom(88)
	m[2] = m[2][:len(m[2])-2] + "00" // a wrong record checksum
	pm := write(t, d, "2026-11-10T094200Z_3.2.mcm.hex", m)
	code, out, _ := run0(t, "check", "--format", "jsonl", pu)
	if code != 1 {
		t.Fatalf("code %d out %q", code, out)
	}
	kinds := map[string]bool{}
	for _, r := range jsonRows(t, out) {
		kind, _ := r["kind"].(string)
		kinds[kind] = true
		want := pu
		if kind == "mcm" {
			want = pm
		}
		if r["src"] != want {
			t.Errorf("%s row: src %v, want %s", kind, r["src"], want)
		}
	}
	if !kinds["mcm"] {
		t.Errorf("kinds %v, want mcm rows: %s", kinds, out)
	}
	// Named by the MCm file, a pair row names the MCu file.
	write(t, d, "2026-11-10T094200Z_3.2.mcm.hex", eeprom(88))
	code, out, _ = run0(t, "check", "--format", "jsonl", pm)
	rows := jsonRows(t, out)
	if code != 1 || len(rows) == 0 {
		t.Fatalf("code %d out %q", code, out)
	}
	for _, r := range rows {
		if r["kind"] != "pair" || r["src"] != pu {
			t.Errorf("row %v, want a pair row of %s", r, pu)
		}
	}
}

func TestCheckOneKindWarns(t *testing.T) {
	d := t.TempDir()
	p := write(t, d, "2026-11-10T094200Z_3.2.mcu.txt", backuptest.ValidMCu())
	code, out, _ := run0(t, "check", p)
	if code != 0 || !strings.Contains(out, "EEPROM not checked: no MCm file") {
		t.Errorf("text: code %d out %q", code, out)
	}
	code, _, errs := run0(t, "check", "--format", "csv", p)
	if code != 0 || !strings.HasPrefix(errs, "levabak: ") || !strings.Contains(errs, "no MCm") {
		t.Errorf("csv: code %d err %q", code, errs)
	}
}

func TestCheckCrossCheck(t *testing.T) {
	d := t.TempDir()
	u := append([]string{backuptest.Cell(0, "PID 1..."), backuptest.Cell(1, "Kc    9.9 %/°")},
		backuptest.ValidMCu()...)
	write(t, d, "2026-11-10T094200Z_3.2.mcu.txt", u)
	write(t, d, "2026-11-10T094200Z_3.2.mcm.hex", eeprom(88))
	code, out, _ := run0(t, "check", "--format", "jsonl", d)
	if code != 1 || !strings.Contains(out, `"kind":"pair"`) {
		t.Errorf("code %d out %q", code, out)
	}
}

func TestShow(t *testing.T) {
	d := t.TempDir()
	p := write(t, d, "2026-11-10T094200Z_3.2_morning.mcu.txt", backuptest.ValidMCu())
	code, out, _ := run0(t, "show", "--format", "csv", p)
	if code != 0 {
		t.Fatal(code)
	}
	recs, err := csv.NewReader(strings.NewReader(out)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(recs[0], " ") != "src note line path label value number unit flag raw" {
		t.Errorf("header %v", recs[0])
	}
	if !utf8.ValidString(out) || !strings.Contains(out, "°") {
		t.Errorf("not UTF-8 with degree sign: %q", out)
	}
	found := false
	for _, r := range recs[1:] {
		if r[3] == "Alpha/Gain" && r[1] == "morning" && r[2] == "2" && r[6] == "1.0" && r[7] == "%°" && r[8] == "" {
			found = true
		}
	}
	if !found {
		t.Errorf("no Alpha/Gain row:\n%s", out)
	}
	_, out, _ = run0(t, "show", "--format", "jsonl", p)
	if r := jsonRows(t, out); r[0]["line"] != float64(2) {
		t.Errorf("line not a number: %v", r[0])
	}
}

func TestShowEEPROM(t *testing.T) {
	d := t.TempDir()
	p := write(t, d, "2026-11-10T094200Z_3.2.mcm.hex", eeprom(88))
	code, out, _ := run0(t, "show", "--eeprom", "--format", "jsonl", p)
	if code != 0 {
		t.Fatal(code)
	}
	if got := keys(t, out); got != "src note offset type raw value name confidence flag" {
		t.Errorf("keys %q", got)
	}
	for _, r := range jsonRows(t, out) {
		if r["offset"] == "0x0173" {
			if r["raw"] != float64(88) || r["value"] != 8.8 || r["note"] != nil {
				t.Errorf("row %v", r)
			}
			return
		}
	}
	t.Errorf("no 0x0173 row: %s", out)
}

func TestDiff(t *testing.T) {
	d := t.TempDir()
	a := write(t, d, "2026-11-10T094200Z_3.2.mcu.txt", mcu("1.0"))
	b := write(t, d, "2026-11-11T094200Z_3.2.mcu.txt", mcu("2.0"))
	write(t, d, "2026-11-10T094200Z_3.2.mcm.hex", eeprom(88))
	write(t, d, "2026-11-11T094200Z_3.2.mcm.hex", eeprom(90))
	code, out, _ := run0(t, "diff", "--format", "jsonl", d)
	if code != 0 {
		t.Fatal(code)
	}
	if got := keys(t, out); got != "section key a b note" {
		t.Errorf("keys %q", got)
	}
	var secs []string
	for _, r := range jsonRows(t, out) {
		secs = append(secs, r["section"].(string)+":"+r["key"].(string))
	}
	if strings.Join(secs, ",") != "setting:Alpha/Gain,eeprom:0x0173" {
		t.Errorf("rows %v", secs)
	}
	// A file is paired with the file of the same stem next to it.
	if _, out, _ := run0(t, "diff", a, b); !strings.Contains(out, "Alpha/Gain") || !strings.Contains(out, "0x0173") {
		t.Errorf("two MCu files with MCm files next to them: %q", out)
	}
	lone := t.TempDir()
	la := write(t, lone, "2026-11-10T094200Z_3.2.mcu.txt", mcu("1.0"))
	lb := write(t, lone, "2026-11-11T094200Z_3.2.mcu.txt", mcu("2.0"))
	if _, out, _ := run0(t, "diff", la, lb); !strings.Contains(out, "Alpha/Gain") || strings.Contains(out, "0x0173") {
		t.Errorf("two lone MCu files: %q", out)
	}
	code, out, errs := run0(t, "diff", la, la)
	if code != 0 || !strings.HasPrefix(out, "settings: no differences;") || strings.Count(out, "\n") > 1 {
		t.Errorf("equal: %d %q %q", code, out, errs)
	}
	if code, _, errs := run0(t, "diff", a); code != 2 || !strings.Contains(errs, "found 1") {
		t.Errorf("one: %d %q", code, errs)
	}
	write(t, d, "2026-11-12T094200Z_3.2.mcu.txt", mcu("3.0"))
	if code, _, errs := run0(t, "diff", d); code != 2 || !strings.Contains(errs, "found 3") {
		t.Errorf("three: %d %q", code, errs)
	}
}

func TestDiffDamaged(t *testing.T) {
	d := t.TempDir()
	u := backuptest.ValidMCu()
	a := write(t, d, "2026-11-10T094200Z_3.2.mcu.txt", u[:len(u)-1])
	b := write(t, d, "2026-11-11T094200Z_3.2.mcu.txt", mcu("2.0"))
	code, out, errs := run0(t, "diff", a, b)
	if code != 0 || !strings.Contains(errs, "damaged, 1 problem (see levabak check)") || out == "" {
		t.Errorf("code %d out %q err %q", code, out, errs)
	}
}

func TestLayoutCmd(t *testing.T) {
	code, out, _ := run0(t, "layout", "--format", "jsonl")
	if code != 0 {
		t.Fatal(code)
	}
	if got := keys(t, out); got != "firmware offset type scale name confidence evidence range range_source" {
		t.Errorf("keys %q", got)
	}
	r := jsonRows(t, out)
	if r[0]["firmware"] != "3.2" || r[0]["scale"] != float64(1) {
		t.Errorf("row %v", r[0])
	}
	if !strings.Contains(out, `"0x0173"`) {
		t.Error("no 0x0173")
	}
	code, _, errs := run0(t, "--firmware", "unknown", "layout")
	if code != 1 || !strings.Contains(errs, "levabak: no layout for firmware unknown") {
		t.Errorf("unknown: %d %q", code, errs)
	}
}

func TestDiffUnknownFirmware(t *testing.T) {
	d := t.TempDir()
	write(t, d, "2026-11-10T094200Z_9.9.mcm.hex", eeprom(88))
	write(t, d, "2026-11-11T094200Z_9.9.mcm.hex", eeprom(90))
	code, out, errs := run0(t, "diff", "--format", "jsonl", d)
	if code != 0 || strings.Count(errs, "no layout for firmware 9.9") != 1 {
		t.Errorf("code %d err %q", code, errs)
	}
	r := jsonRows(t, out)
	if len(r) != 1 || r[0]["section"] != "eeprom" || r[0]["note"] != nil {
		t.Errorf("rows %v", r)
	}
}

func TestFirmwareOverride(t *testing.T) {
	d := t.TempDir()
	p := write(t, d, "2026-11-10T094200Z_unknown.mcm.hex", eeprom(88))
	_, out, errs := run0(t, "show", "--eeprom", p)
	if strings.Contains(out, "0x0173") || !strings.Contains(errs, "no layout") {
		t.Errorf("without override: %q %q", out, errs)
	}
	code, out, _ := run0(t, "--firmware", "3.2", "show", "--eeprom", p)
	if code != 0 || !strings.Contains(out, "0x0173") {
		t.Errorf("override: %d %q", code, out)
	}
}

func TestErrors(t *testing.T) {
	if code, _, errs := run0(t, "check", "/nonexistent/x.mcu.txt"); code != 1 || !strings.HasPrefix(errs, "levabak: ") {
		t.Errorf("unreadable: %d %q", code, errs)
	}
	d := t.TempDir()
	p := write(t, d, "2026-11-10T094200Z_3.2.mcu.txt", backuptest.ValidMCu())
	if code, _, _ := run0(t, "check", "--format", "xml", p); code != 2 {
		t.Errorf("xml: %d", code)
	}
	if code, _, _ := run0(t, "check"); code != 2 {
		t.Errorf("no backup: %d", code)
	}
}

// TestHelpTouches: levabak --help and each SUBCOMMAND --help say what
// they touch: nothing on the machine; write writes one file (#122).
func TestHelpTouches(t *testing.T) {
	_, _, errs := run0(t, "--help")
	if !strings.Contains(errs, "\nTouches: nothing on the machine:") {
		t.Errorf("--help lacks its Touches: line")
	}
	for _, sub := range []string{"check", "show", "diff", "layout", "write"} {
		_, _, errs := run0(t, sub, "--help")
		want := "\nTouches: nothing: reads files only\n"
		if sub == "write" {
			want = "\nTouches: writes the MCm file --out names, none with --check (nothing on\n         the machine)\n"
		}
		if !strings.Contains(errs, want) {
			t.Errorf("%s --help lacks %q", sub, want)
		}
	}
}

// TestHelpExamplesParse: every example's flags parse. The input is
// missing, so a usage error (exit 2) is the only way an example fails;
// examples with shell variables or pipes are left out.
func TestHelpExamplesParse(t *testing.T) {
	t.Chdir(t.TempDir())
	all := append([]string{}, bareExamples...)
	for _, h := range subHelps {
		all = append(all, h.examples...)
	}
	for _, ex := range all {
		cmd, _, _ := strings.Cut(ex, "#")
		if strings.ContainsAny(cmd, "$|>") {
			continue
		}
		args := strings.Fields(strings.ReplaceAll(cmd, "'", ""))[1:]
		if code, _, errs := run0(t, args...); code == 2 {
			t.Errorf("%q: usage error: %s", ex, errs)
		}
	}
}
