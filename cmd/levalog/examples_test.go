package main

import (
	"path/filepath"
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
	for _, h := range subHelps {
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
