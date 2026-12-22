package main

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/rawlog"
)

// exampleArgs returns the arguments of a help example "  levalog ... # what":
// the words after levalog, up to the comment or the first pipe, with
// single quotes as in a shell.
func exampleArgs(ex string) []string {
	ex = strings.TrimSpace(ex)
	for _, cut := range []string{" # ", " | "} {
		ex, _, _ = strings.Cut(ex, cut)
	}
	var args []string
	var cur strings.Builder
	quoted, open := false, false
	for _, r := range ex {
		switch {
		case r == '\'':
			quoted, open = !quoted, true
		case r == ' ' && !quoted:
			if open || cur.Len() > 0 {
				args = append(args, cur.String())
			}
			cur.Reset()
			open = false
		default:
			cur.WriteRune(r)
		}
	}
	if open || cur.Len() > 0 {
		args = append(args, cur.String())
	}
	return args[1:] // levalog
}

// TestHelpExamplesParse: every example's flags are valid. The input is
// missing, so a usage error (exit 2) is the only way an example can fail.
func TestHelpExamplesParse(t *testing.T) {
	noEnv(t)
	t.Chdir(t.TempDir())
	missing := filepath.Join(t.TempDir(), "missing")
	all := append([]subHelp{}, subHelps...)
	for _, ex := range bareExamples { // levalog --help's, under their subcommand
		all = append(all, subHelp{name: exampleArgs(ex)[0], examples: []string{ex}})
	}
	for _, h := range all {
		for _, ex := range h.examples {
			args := exampleArgs(ex)
			i := 0
			for i < len(args) && args[i] != h.name { // global options come first
				i++
			}
			if i == len(args) {
				t.Errorf("%s: example %q does not call it", h.name, ex)
				continue
			}
			full := append([]string{"--xml", synth}, args[:i+1]...)
			full = append(append(full, "--dir", missing), args[i+1:]...)
			if code, _, errs := runCmd(t, full...); code == 2 {
				t.Errorf("%q: usage error: %s", ex, errs)
			}
		}
	}
}

// exampleDir is one raw-log session at 10:00 UTC with a report every
// 250 ms: a flush (run 1), a shot (run 2), a [READY] and a [NEXT] notice.
func exampleDir(t *testing.T) (dir string, reports int) {
	t.Helper()
	dir = t.TempDir()
	steps := concat(idleSteps(8), pumpRun(12, ""), idleSteps(16), pumpRun(40, "9.00"), idleSteps(24))
	var mu sync.Mutex
	start := time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC)
	now := start
	l, err := rawlog.Open(rawlog.Config{Dir: dir, Now: func() time.Time { mu.Lock(); defer mu.Unlock(); return now }, Buffer: len(steps) + 16})
	if err != nil {
		t.Fatal(err)
	}
	s := l.Session()
	for i, st := range steps {
		mu.Lock()
		now = start.Add(time.Duration(i) * 250 * time.Millisecond)
		mu.Unlock()
		switch i {
		case 3:
			s.Tap("rx", []byte("[READY]\r\n"))
		case 50:
			s.Tap("rx", []byte("[NEXT]\r\n"))
		}
		s.Tap("rx", append(runReport(st), '\r', '\n'))
	}
	s.Close()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return dir, len(steps)
}

// TestHelpEventsExamplesRun: the events examples that name no input run
// against a raw log and do what their comment says.
func TestHelpEventsExamplesRun(t *testing.T) {
	noEnv(t)
	dir, reports := exampleDir(t)
	xml := runXML(t)
	var events subHelp
	for _, h := range subHelps {
		if h.name == "events" {
			events = h
		}
	}
	runEx := func(part string) (lines []string) {
		t.Helper()
		for _, ex := range events.examples {
			if !strings.Contains(ex, part) {
				continue
			}
			args := exampleArgs(ex)
			code, out, errs := runCmd(t, append([]string{"--xml", xml, "events", "--dir", dir}, args[1:]...)...)
			if code != 0 || errs != "" {
				t.Fatalf("%q: exit %d, stderr %q", ex, code, errs)
			}
			for _, l := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
				if !strings.HasPrefix(l, "#") {
					lines = append(lines, l)
				}
			}
			return lines
		}
		t.Fatalf("no events example with %q", part)
		return nil
	}

	// only reports: every report, no notice.
	got := runEx("--event report --fields")
	if len(got) != reports {
		t.Errorf("only reports: %d lines, want %d", len(got), reports)
	}
	for _, l := range got {
		if !strings.Contains(l, " report ") {
			t.Errorf("only reports: %q", l)
		}
	}

	// the notice case: the [READY] notice, not [NEXT], nothing else.
	got = runEx("--event notice --match ready")
	if len(got) != 1 || !strings.Contains(got[0], " notice ") || !strings.Contains(got[0], "[READY]") {
		t.Errorf("notice --match ready: %q", got)
	}

	// the curve of shot 2: half-second rows of run 2, two reports each.
	got = runEx("--every 0.5s")
	if len(got) < 10 || !strings.HasPrefix(strings.Join(strings.Fields(got[0]), " "), "t wall run run_t reports pressure") {
		t.Fatalf("curve: %q", got)
	}
	prev := -0.5
	for _, l := range got[1 : len(got)-1] {
		f := strings.Fields(l)
		// t, wall (date and time), run, run_t, reports
		rt, err := strconv.ParseFloat(f[4], 64)
		if err != nil || f[3] != "2" || f[5] != "2" || rt-prev != 0.5 {
			t.Errorf("curve row %q: want run 2, run_t %.1f, 2 reports", l, prev+0.5)
		}
		prev = rt
	}

	// the curve of the shot at a time: run 1 of the implied window is
	// not asked for; the rows are the shot's (run 2 in the whole log).
	got = runEx("--run-at")
	if len(got) < 10 || !strings.HasPrefix(strings.Join(strings.Fields(got[0]), " "), "t wall run run_t reports pressure") {
		t.Fatalf("curve at a time: %q", got)
	}
	if rt, err := strconv.ParseFloat(strings.Fields(got[len(got)-1])[4], 64); err != nil || rt != 9.5 {
		t.Errorf("curve at a time: last row %q, want run_t 9.5", got[len(got)-1])
	}

	// the reports around a run: only reports, from 5 s before run 2.
	got = runEx("--margin 5s")
	if len(got) < 40+20 || !strings.Contains(got[0], "-5.000") {
		t.Errorf("around a run: %d lines, first %q", len(got), got[0])
	}
	for _, l := range got {
		if !strings.Contains(l, " report ") {
			t.Errorf("around a run: %q", l)
		}
	}
}

// TestNoHeader: --no-header leaves the "# PATH", "# notes:" and "# xml:"
// lines and the column header row out of text output, in events, events
// --every and fields; machine formats refuse it.
func TestNoHeader(t *testing.T) {
	noEnv(t)
	dir, reports := exampleDir(t)
	xml := runXML(t)
	base := []string{"--xml", xml, "events", "--dir", dir}
	count := func(args ...string) (rows int, out string) {
		t.Helper()
		code, out, errs := runCmd(t, append(append([]string{}, base...), args...)...)
		if code != 0 || errs != "" {
			t.Fatalf("%q: exit %d, stderr %q", args, code, errs)
		}
		return len(strings.Split(strings.TrimRight(out, "\n"), "\n")), out
	}

	if _, out := count(); !strings.HasPrefix(out, "# ") {
		t.Fatalf("without --no-header: want a # line first:\n%.200s", out)
	}
	rows, out := count("--no-header")
	if strings.Contains(out, "#") || rows != reports+2 { // the reports and two notices
		t.Errorf("events --no-header: %d lines, want %d without #:\n%.300s", rows, reports+2, out)
	}

	rows, out = count("--run", "2", "--every", "0.5s", "--fields", "pressure", "--no-header")
	first := strings.Fields(out)[0]
	if strings.Contains(out, "#") || strings.Contains(out, "run_t") || first == "t" || rows < 10 {
		t.Errorf("events --every --no-header: %d lines, want rows only:\n%.300s", rows, out)
	}

	code, out, errs := runCmd(t, "--xml", xml, "fields", "--no-header")
	if code != 0 || errs != "" || strings.Contains(out, "#") || strings.Contains(out, "KEY") || !strings.HasPrefix(out, "t ") {
		t.Errorf("fields --no-header: exit %d, stderr %q:\n%.300s", code, errs, out)
	}

	for _, args := range [][]string{
		append(append([]string{}, base...), "--no-header", "--format", "jsonl"),
		{"--xml", xml, "fields", "--no-header", "--format", "csv"},
	} {
		if code, _, errs := runCmd(t, args...); code != 2 || !strings.Contains(errs, "--no-header applies to --format text only") {
			t.Errorf("%q: exit %d, stderr %q; want 2", args, code, errs)
		}
	}
}

// TestRunsSrcRelativeToDir: runs prints a source under --dir relative to
// it in text, any other source in full; csv and jsonl keep the full path.
func TestRunsSrcRelativeToDir(t *testing.T) {
	noEnv(t)
	dir, _ := exampleDir(t)
	xml := runXML(t)
	srcOf := func(args ...string) string {
		t.Helper()
		code, out, errs := runCmd(t, append([]string{"--xml", xml, "runs"}, args...)...)
		if code != 0 || errs != "" {
			t.Fatalf("%q: exit %d, stderr %q", args, code, errs)
		}
		ls := strings.Split(strings.TrimRight(out, "\n"), "\n")
		return ls[len(ls)-1]
	}
	last := func(s string) string { f := strings.Fields(s); return f[len(f)-1] }

	files, err := filepath.Glob(filepath.Join(dir, "*.jsonl.gz"))
	if err != nil || len(files) != 1 {
		t.Fatalf("files %q, %v", files, err)
	}
	name := filepath.Base(files[0])

	if got := last(srcOf("--dir", dir)); !strings.HasPrefix(got, name+":") {
		t.Errorf("text, from --dir: SRC %q, want %s:N", got, name)
	}
	if got := last(srcOf("--dir", dir, files[0])); !strings.HasPrefix(got, name+":") {
		t.Errorf("text, FILE under --dir: SRC %q, want %s:N", got, name)
	}
	if got := last(srcOf("--dir", t.TempDir(), files[0])); !strings.HasPrefix(got, dir) {
		t.Errorf("text, FILE outside --dir: SRC %q, want the full path", got)
	}
	if got := srcOf("--dir", dir, "--format", "csv"); !strings.Contains(got, ","+dir+"/") {
		t.Errorf("csv: src %q, want the full path", got)
	}
	if got := srcOf("--dir", dir, "--format", "jsonl"); !strings.Contains(got, `"src":"`+dir) {
		t.Errorf("jsonl: %s, want the full path", got)
	}
}

// TestRunsStatsSrcRelativeToDir: the srcmin/srcmax columns of --stats
// follow SRC: relative to --dir in text, the full path in csv and jsonl.
func TestRunsStatsSrcRelativeToDir(t *testing.T) {
	noEnv(t)
	dir, _ := exampleDir(t)
	xml := runXML(t)
	lastOf := func(args ...string) string {
		t.Helper()
		args = append([]string{"--xml", xml, "runs", "--dir", dir, "--stats", "pressure", "--agg", "srcmax"}, args...)
		code, out, errs := runCmd(t, args...)
		if code != 0 || errs != "" {
			t.Fatalf("%q: exit %d, stderr %q", args, code, errs)
		}
		ls := strings.Split(strings.TrimRight(out, "\n"), "\n")
		return ls[len(ls)-1]
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.jsonl.gz"))
	if err != nil || len(files) != 1 {
		t.Fatalf("files %q, %v", files, err)
	}
	name := filepath.Base(files[0])
	f := strings.Fields(lastOf())
	if got := f[len(f)-1]; !strings.HasPrefix(got, name+":") {
		t.Errorf("text: srcmax %q, want %s:N", got, name)
	}
	if got := lastOf("--format", "csv"); !strings.Contains(got, ","+dir+"/") || strings.Count(got, dir) != 2 {
		t.Errorf("csv: %q, want the full path twice", got)
	}
	if got := lastOf("--format", "jsonl"); !strings.Contains(got, `"pressure_srcmax":"`+dir) {
		t.Errorf("jsonl: %s, want the full path", got)
	}
}

// TestEventsLeadColumnsMore: named leading columns on lines outside a
// run and on notices, the line without its leading padding, and the
// --every table with only the named leading columns (#130).
func TestEventsLeadColumnsMore(t *testing.T) {
	noEnv(t)
	dir, _ := exampleDir(t)
	xml := runXML(t)
	ev := func(args ...string) (int, string, string) {
		return runCmd(t, append([]string{"--xml", xml, "events", "--dir", dir, "--no-header"}, args...)...)
	}
	_, out, _ := ev("--event", "notice", "--fields", "event,run_t")
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 2 || lines[0] != "notice        - [READY]" ||
		!regexp.MustCompile(`^notice +\d+\.\d{3} \[NEXT\]$`).MatchString(lines[1]) {
		t.Errorf("notices: %q", lines)
	}
	_, out, _ = ev("--run", "2", "--event", "report", "--fields", "run_t,pressure")
	if !strings.HasPrefix(out, "0.000 pressure=") {
		t.Errorf("padding kept: %q", out[:min(40, len(out))])
	}
	code, out, errs := ev("--run", "2", "--every", "1s", "--fields", "run_t,pressure")
	if code != 0 {
		t.Fatalf("--every: exit %d, %s", code, errs)
	}
	for _, l := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		if !regexp.MustCompile(`^\d+\.\d{3} +\S+$`).MatchString(l) {
			t.Errorf("--every row %q: want run_t and pressure alone", l)
		}
	}
	_, out, _ = ev("--every", "1s", "--fields", "pressure,t")
	if !regexp.MustCompile(`^\d+\.\d{3} +\S+\n`).MatchString(out) {
		t.Errorf("--every t: %q", out[:min(60, len(out))])
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--every", "1s", "--fields", "run_t,pressure"}, "--fields: run_t needs a run selection with --every"},
		{[]string{"--every", "1s", "--fields", "dir,pressure"}, "--fields: unknown report fields dir"},
	} {
		if code, _, errs := ev(c.args...); code != 2 || !strings.Contains(errs, c.want) {
			t.Errorf("%q: exit %d, stderr %q", c.args, code, errs)
		}
	}
}
