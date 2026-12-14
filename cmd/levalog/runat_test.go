package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/logview"
)

// atRun is a run with a wall span from first to last.
func atRun(n int, kind logview.RunKind, first, last time.Time) logview.Run {
	return logview.Run{
		N: n, Kind: kind, Start: first,
		First: logview.Point{HasWall: true, Wall: first},
		Last:  logview.Point{HasWall: true, Wall: last},
	}
}

func TestPickRunAt(t *testing.T) {
	inCET(t)
	base := time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC)
	at := base.Add
	s := time.Second
	runs := []logview.Run{
		atRun(1, logview.RunFlush, at(2*s), at(5*s)),
		atRun(2, logview.RunShot, at(10*s), at(20*s)),
		atRun(3, logview.RunShot, at(40*s), at(50*s)),
	}
	for _, c := range []struct {
		name    string
		t       time.Duration
		tol     time.Duration
		want    int
		wantErr string
	}{
		{"inside a run", 15 * s, s, 2, ""},
		{"at the first sample", 10 * s, s, 2, ""},
		{"at the last sample", 20 * s, s, 2, ""},
		{"just before a run", 9500 * time.Millisecond, s, 2, ""},
		{"exactly the tolerance before", 9 * s, s, 2, ""},
		{"between two runs", 7 * s, s, 0, "no run contains"},
		{"before the tolerance", 8 * s, s, 0, "no run contains"},
		{"after every run", 5 * time.Minute, s, 0, "no run contains"},
		{"two within the tolerance", -1 * s, time.Minute, 0, "ambiguous"},
		{"one within the tolerance", 30 * s, time.Minute, 3, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := pickRunAt(runs, at(c.t), c.tol, "2026-11-10 10:00:00 UTC")
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("err = %v, want %q", err, c.wantErr)
				}
				return
			}
			if err != nil || got.N != c.want {
				t.Errorf("got run %d, err %v; want run %d", got.N, err, c.want)
			}
		})
	}

	t.Run("ambiguity names both", func(t *testing.T) {
		_, err := pickRunAt(runs, at(-1*s), time.Minute, "10:00")
		for _, w := range []string{"run 1", "run 2", "2026-11-10 11:00:02.000 +01:00", "2026-11-10 11:00:10.000 +01:00"} {
			if err == nil || !strings.Contains(err.Error(), w) {
				t.Errorf("err = %v, want %q", err, w)
			}
		}
	})
	t.Run("no match lists the nearest", func(t *testing.T) {
		_, err := pickRunAt(runs, at(7*s), s, "x")
		for _, w := range []string{"run 1", "run 2"} {
			if err == nil || !strings.Contains(err.Error(), w) {
				t.Errorf("err = %v, want %q", err, w)
			}
		}
		if err != nil && strings.Contains(err.Error(), "run 3") {
			t.Errorf("err names run 3: %v", err)
		}
	})
	t.Run("no runs", func(t *testing.T) {
		if _, err := pickRunAt(nil, at(7*s), s, "x"); err == nil || !strings.Contains(err.Error(), "no runs") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("a capture has no wall time", func(t *testing.T) {
		_, err := pickRunAt([]logview.Run{{N: 1}}, at(7*s), s, "x")
		if err == nil || !strings.Contains(err.Error(), "wall time") {
			t.Errorf("err = %v", err)
		}
	})
}

func TestParseRunAt(t *testing.T) {
	inCET(t)
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		in   string
		want string // UTC
		tol  time.Duration
	}{
		{"2026-11-10 10:00:10 UTC", "2026-11-10T10:00:10Z", time.Second},
		{"2026-11-10 10:00 UTC", "2026-11-10T10:00:00Z", time.Minute},
		{"2026-11-10 10:00:10", "2026-11-10T09:00:10Z", time.Second}, // local is CET
		{"2026-11-10 10:00", "2026-11-10T09:00:00Z", time.Minute},
		{"10:00", "2026-11-10T09:00:00Z", time.Minute},
		{"-5min", "2026-11-10T11:55:00Z", time.Second},
	} {
		a, err := parseRunAt(c.in, now)
		if err != nil || a.t.UTC().Format(time.RFC3339) != c.want || a.tol != c.tol {
			t.Errorf("%q: %v %v %v, want %s %v", c.in, a.t, a.tol, err, c.want, c.tol)
		}
	}
	if _, err := parseRunAt("soon", now); err == nil {
		t.Error("soon: no error")
	}
}

// runAtEvents runs events --run-at against exampleDir: a flush (run 1)
// from 10:00:02 to 10:00:04.75 and a shot from 10:00:10.5 to 10:00:20.25
// UTC.
func runAtEvents(t *testing.T, dir string, more ...string) (int, string, string) {
	t.Helper()
	args := append([]string{"--xml", runXML(t), "events", "--dir", dir, "--event", "report"}, more...)
	return runCmd(t, args...)
}

// reportLines counts the report rows of text output and returns the run
// column of the first.
func reportLines(out string) (n int, run string) {
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, " report ") {
			n++
			if run == "" {
				run = strings.Fields(l)[5]
			}
		}
	}
	return n, run
}

func TestEventsRunAt(t *testing.T) {
	noEnv(t)
	inCET(t)
	dir, _ := exampleDir(t)

	t.Run("without a window, just before the run", func(t *testing.T) {
		code, out, errs := runAtEvents(t, dir, "--run-at", "2026-11-10 10:00:10 UTC")
		n, run := reportLines(out)
		if code != 0 || errs != "" || n != 40 || run != "2" {
			t.Errorf("exit %d, %d reports in run %s, stderr %q", code, n, run, errs)
		}
	})
	t.Run("inside the run", func(t *testing.T) {
		code, out, _ := runAtEvents(t, dir, "--run-at", "2026-11-10 10:00:15 UTC")
		if n, _ := reportLines(out); code != 0 || n != 40 {
			t.Errorf("exit %d, %d reports", code, n)
		}
	})
	t.Run("the zone is local without UTC", func(t *testing.T) {
		code, out, _ := runAtEvents(t, dir, "--run-at", "2026-11-10 11:00:15") // CET
		if n, _ := reportLines(out); code != 0 || n != 40 {
			t.Errorf("exit %d, %d reports", code, n)
		}
	})
	t.Run("a window that renumbers the run", func(t *testing.T) {
		code, out, _ := runAtEvents(t, dir, "-s", "2026-11-10 10:00:06 UTC", "--run-at", "2026-11-10 10:00:10 UTC")
		n, run := reportLines(out)
		if code != 0 || n != 40 || run != "1" {
			t.Errorf("exit %d, %d reports in run %s (the window counts from 1)", code, n, run)
		}
	})
	t.Run("the flush", func(t *testing.T) {
		code, out, _ := runAtEvents(t, dir, "--run-at", "2026-11-10 10:00:03 UTC")
		if n, run := reportLines(out); code != 0 || n != 12 || run != "1" {
			t.Errorf("exit %d, %d reports in run %s", code, n, run)
		}
	})
	t.Run("with a margin and every", func(t *testing.T) {
		code, out, errs := runCmd(t, "--xml", runXML(t), "events", "--dir", dir, "--run-at", "2026-11-10 10:00:10 UTC",
			"--margin", "2s", "--every", "1s", "--fields", "pressure")
		if code != 0 || errs != "" || !strings.Contains(out, "-2.000") {
			t.Errorf("exit %d, stderr %q\n%s", code, errs, out)
		}
	})
	t.Run("a minute holding two runs is ambiguous", func(t *testing.T) {
		code, out, errs := runAtEvents(t, dir, "--run-at", "2026-11-10 10:00 UTC")
		if code != 1 || out != "" || !strings.Contains(errs, "ambiguous") || !strings.Contains(errs, "run 1") || !strings.Contains(errs, "run 2") {
			t.Errorf("exit %d, stdout %q, stderr %q", code, out, errs)
		}
	})
	t.Run("between runs", func(t *testing.T) {
		code, out, errs := runAtEvents(t, dir, "--run-at", "2026-11-10 10:00:07 UTC")
		if code != 1 || out != "" || !strings.Contains(errs, "levalog: --run-at") || !strings.Contains(errs, "run 2") {
			t.Errorf("exit %d, stdout %q, stderr %q", code, out, errs)
		}
	})
	t.Run("no raw logs around it", func(t *testing.T) {
		code, _, errs := runAtEvents(t, dir, "--run-at", "2026-11-12 10:00:10 UTC")
		if code != 1 || !strings.Contains(errs, "--run-at") {
			t.Errorf("exit %d, stderr %q", code, errs)
		}
	})
	t.Run("usage errors", func(t *testing.T) {
		for _, more := range [][]string{
			{"--run-at", "2026-11-10 10:00:10 UTC", "--run", "2"},
			{"--run-at", "2026-11-10 10:00:10 UTC", "--run-kind", "shot"},
			{"--run-at", "2026-11-10 10:00:10 UTC", "--program", "1"},
			{"--run-at", "soon"},
		} {
			if code, _, errs := runAtEvents(t, dir, more...); code != 2 || !strings.Contains(errs, "--run-at") {
				t.Errorf("%v: exit %d, stderr %q", more, code, errs)
			}
		}
		if code, _, errs := runCmd(t, "events", "--dir", dir, "--run-at", "2026-11-10 10:00:10 UTC"); code != 2 || !strings.Contains(errs, "--run-at") {
			t.Errorf("no XML: exit %d, stderr %q", code, errs)
		}
	})
	t.Run("a file argument counts runs over the file", func(t *testing.T) {
		files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl.gz"))
		code, out, _ := runCmd(t, "--xml", runXML(t), "events", "--event", "report", "--run-at", "2026-11-10 10:00:10 UTC", files[0])
		if n, run := reportLines(out); code != 0 || n != 40 || run != "2" {
			t.Errorf("exit %d, %d reports in run %s", code, n, run)
		}
	})
}

func TestExtractRunAt(t *testing.T) {
	noEnv(t)
	inCET(t)
	dir, _ := exampleDir(t)
	xml := runXML(t)
	out := filepath.Join(t.TempDir(), "shot")
	code, stdout, errs := runCmd(t, "--xml", xml, "extract", "--dir", dir, "--run-at", "2026-11-10 10:00:10 UTC", "--out", out)
	if code != 0 || !strings.Contains(stdout, "log.jsonl: ") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, errs)
	}
	// The same cut as --run 2.
	out2 := filepath.Join(t.TempDir(), "shot")
	code, stdout2, errs := runCmd(t, "--xml", xml, "extract", "--dir", dir, "--run", "2", "--out", out2)
	if code != 0 || strings.ReplaceAll(stdout2, out2, out) != stdout {
		t.Errorf("--run 2: exit %d, stdout %q vs %q, stderr %q", code, stdout2, stdout, errs)
	}
	for _, more := range [][]string{{"--run", "2"}, {"--run-at", "soon"}} {
		args := append([]string{"--xml", xml, "extract", "--dir", dir, "--run-at", "2026-11-10 10:00:10 UTC", "--out", "-"}, more...)
		if code, _, errs := runCmd(t, args...); code != 2 || !strings.Contains(errs, "--run-at") {
			t.Errorf("%v: exit %d, stderr %q", more, code, errs)
		}
	}
	code, _, errs = runCmd(t, "--xml", xml, "extract", "--dir", dir, "--run-at", "2026-11-10 10:00:07 UTC", "--out", "-")
	if code != 1 || !strings.Contains(errs, "--run-at") {
		t.Errorf("between runs: exit %d, stderr %q", code, errs)
	}
}
