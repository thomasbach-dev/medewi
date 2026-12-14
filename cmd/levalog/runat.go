package main

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/thomasbach-dev/medewi/logview"
	"github.com/thomasbach-dev/medewi/systime"
)

// The window --run-at implies without -s/-u or FILE: runs starting in
// [TIME - runAtBefore, TIME + runAtAfter) are numbered, the first
// reaching back over the longest run (programs pump for minutes), the
// second over the tolerance.
const (
	runAtBefore = 15 * time.Minute
	runAtAfter  = 2 * time.Minute
)

// minuteForm matches a timestamp given to the minute (HH:MM, with or
// without date and UTC).
var minuteForm = regexp.MustCompile(`(^|\s)\d{1,2}:\d{2}(\s+UTC)?$`)

// runAt is a --run-at TIME: the instant and how far after it a run may
// start. brews and brew show print the start truncated to the second or
// the minute, so the run starts at most tol after the instant: 1 s for
// a time with seconds, 60 s for one to the minute.
type runAt struct {
	raw string
	t   time.Time
	tol time.Duration
}

// parseRunAt parses s as a systemd.time timestamp (see systime), as
// -s/-u do.
func parseRunAt(s string, now time.Time) (runAt, error) {
	t, err := systime.ParseTimestamp(s, now, time.Local)
	if err != nil {
		return runAt{}, err
	}
	tol := time.Second
	if minuteForm.MatchString(strings.TrimSpace(s)) {
		tol = time.Minute
	}
	return runAt{raw: s, t: t, tol: tol}, nil
}

// keep says which runs the scan must finish reading when open at the end
// of the input: those that start no later than the run-at window allows.
func (a runAt) keep(r logview.Run) bool { return !r.First.Wall.After(a.t.Add(a.tol)) }

// window sets the implied -s/-u around the time, unless the caller gave a
// window or files.
func (a runAt) window(in *input) {
	if in.window() || !in.fromDir() {
		return
	}
	in.since.T, in.until.T = a.t.Add(-runAtBefore), a.t.Add(runAtAfter)
}

// pick returns the run the time names; see pickRunAt.
func (a runAt) pick(runs []logview.Run) (logview.Run, error) {
	return pickRunAt(runs, a.t, a.tol, a.raw)
}

// pickRunAt returns the run whose span [first, last sample] holds t; if
// none does, the run that starts in (t, t+tol]. Two or more such runs
// are an error, as is none.
func pickRunAt(runs []logview.Run, t time.Time, tol time.Duration, raw string) (logview.Run, error) {
	var timed, hit, near []logview.Run
	for _, r := range runs {
		if !r.First.HasWall {
			continue
		}
		timed = append(timed, r)
		switch first, last := r.First.Wall, r.Last.Wall; {
		case !t.Before(first) && !t.After(last):
			hit = append(hit, r)
		case t.Before(first) && first.Sub(t) <= tol:
			near = append(near, r)
		}
	}
	if len(hit) == 0 {
		hit = near
	}
	switch {
	case len(hit) == 1:
		return hit[0], nil
	case len(hit) > 1:
		names := make([]string, len(hit))
		for i, r := range hit {
			names[i] = describeRun(r)
		}
		return logview.Run{}, fmt.Errorf("--run-at %s: ambiguous, %s; give the time to the second, or use --run N or -s/-u",
			raw, strings.Join(names, " and "))
	case len(runs) == 0:
		return logview.Run{}, fmt.Errorf("--run-at %s: no runs in the input", raw)
	case len(timed) == 0:
		return logview.Run{}, fmt.Errorf("--run-at %s: the runs have no wall time (captures); use --run N", raw)
	}
	dist := func(r logview.Run) time.Duration {
		switch {
		case t.Before(r.First.Wall):
			return r.First.Wall.Sub(t)
		case t.After(r.Last.Wall):
			return t.Sub(r.Last.Wall)
		}
		return 0
	}
	sort.SliceStable(timed, func(i, j int) bool { return dist(timed[i]) < dist(timed[j]) })
	timed = timed[:min(len(timed), 2)]
	sort.SliceStable(timed, func(i, j int) bool { return timed[i].N < timed[j].N })
	names := make([]string, len(timed))
	for i, r := range timed {
		names[i] = describeRun(r)
	}
	return logview.Run{}, fmt.Errorf("--run-at %s: no run contains it or starts within %s after it; nearest: %s",
		raw, systime.FormatSpan(tol), strings.Join(names, ", "))
}

// describeRun names a run with its start in local time.
func describeRun(r logview.Run) string {
	return fmt.Sprintf("run %d (%s, %s)", r.N, r.Kind, r.First.Wall.In(time.Local).Format(provenanceLayout))
}
