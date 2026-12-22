package main

import (
	"bufio"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/logview"
)

// shotsCmd sums up the shots of the input by phase.
func shotsCmd(args []string, xmlPath string, stdin io.Reader, stdout, stderr io.Writer) int {
	in := input{stdin: stdin}
	var settings, run, runAtS string
	fs := subFlags("shots", stderr)
	in.register(fs)
	fs.StringVar(&settings, "settings", "", "the settings backup the shots ran with (its MCm dump, a pair, or its MCu file with the MCm file next to it; see levabak): its profile in use gives the phases")
	fs.StringVar(&run, "run", "", "only these runs, by number as runs numbers them: 12, 3,5 or 7-9")
	fs.StringVar(&runAtS, "run-at", "", "only the shot that holds this time, or starts at most 1 s after it (60 s for a time to the minute), as events --run-at")
	if code, done := parse(fs, args, stderr); done {
		return code
	}
	if code := in.check(fs, stderr); code != 0 {
		return code
	}
	runSel, err := parseRuns(run)
	if err != nil {
		return fail(stderr, 2, "--run: %v", err)
	}
	var at runAt
	if runAtS != "" {
		if run != "" {
			return fail(stderr, 2, "--run-at does not combine with --run")
		}
		if at, err = parseRunAt(runAtS, time.Now()); err != nil {
			return fail(stderr, 2, "--run-at: %v", err)
		}
	}
	if xmlPath == "" {
		return needXML(stderr, "shots")
	}
	var m *backup.Machine
	if fs.Changed("settings") {
		var code int
		if m, code = loadMachine(settings, stderr); code != 0 {
			return code
		}
	}
	if runAtS != "" {
		at.window(&in)
	}
	paths, code := in.paths(in.since.T, in.until.T, stderr)
	if code == 0 && len(paths) == 0 && runAtS != "" {
		return fail(stderr, 1, "--run-at %s: no raw logs to read", runAtS)
	}
	if code != 0 || len(paths) == 0 {
		return code
	}
	cat, code := loadCatalog(xmlPath, stderr)
	if code != 0 {
		return code
	}
	keep := func(r logview.Run) bool {
		switch {
		case runAtS != "":
			return at.keep(r)
		case run != "":
			return runSel.has(r.N)
		}
		return r.Kind == logview.RunShot
	}
	sc, err := scan(paths, in.stdinData, in.dir, true, in.fromDir(), cat, false, in.since.T, in.until.T, keep, nil)
	if err != nil {
		return fail(stderr, 1, "%v", err)
	}
	var shots []logview.Run
	switch {
	case runAtS != "":
		r, err := at.pick(sc.runs)
		if err != nil {
			return fail(stderr, 1, "%v", err)
		}
		if r.Kind != logview.RunShot {
			return fail(stderr, 1, "--run-at %s: %s is a %s, not a shot", runAtS, describeRun(r), r.Kind)
		}
		shots = []logview.Run{r}
	default:
		for _, r := range sc.runs {
			if r.Kind == logview.RunShot && (run == "" || runSel.has(r.N)) {
				shots = append(shots, r)
			}
		}
	}
	ready := &logview.ReadyTracker{}
	if in.fromDir() && len(shots) > 0 {
		if err := readyBefore(in.dir, sc.paths[0], cat, ready); err != nil {
			return fail(stderr, 1, "%v", err)
		}
	}
	sum := logview.NewShots(shots, m, ready)
	s := logview.Stream{Catalog: cat, Stdin: in.stdinData, OnEntry: func(e *logview.Entry) error {
		sum.Entry(e)
		return nil
	}}
	if err := s.Add(sc.paths...); err != nil {
		return fail(stderr, 1, "%v", err)
	}
	w := bufio.NewWriter(stdout)
	err = logview.WriteShots(w, in.f, sum.Shots(), time.Local)
	if ferr := w.Flush(); err == nil {
		err = ferr
	}
	warn(stderr, in.notes)
	warn(stderr, sc.problems)
	warn(stderr, sc.warns)
	if m == nil && len(shots) > 0 {
		warn(stderr, []string{"no --settings: the phase columns (pi_*, main_s, flow_*, bar_*) stay empty"})
	}
	if len(shots) == 0 {
		switch {
		case run != "":
			warn(stderr, missingRuns("run", runSel, nil, sc.runs))
		default:
			warn(stderr, []string{noRuns(sc, []logview.RunKind{logview.RunShot})})
		}
	}
	if err != nil {
		return fail(stderr, 1, "%v", err)
	}
	return 0
}

// readyBefore feeds ready the raw logs of dir before first, newest last,
// reading back until one decides READY (a [READY], a report out of mode
// PID, a gap) or maxExtend logs were read.
func readyBefore(dir, first string, cat *logview.Catalog, ready *logview.ReadyTracker) error {
	all, err := logview.Select(dir, time.Time{}, time.Time{})
	if err != nil {
		return err
	}
	k := slices.Index(all, first)
	var back []string
	for i := k - 1; i >= 0 && len(back) < maxExtend; i-- {
		var t logview.ReadyTracker
		if err := feed([]string{all[i]}, cat, &t); err != nil {
			return err
		}
		back = append([]string{all[i]}, back...)
		if t.Touched() {
			break
		}
	}
	return feed(back, cat, ready)
}

// feed streams paths into r.
func feed(paths []string, cat *logview.Catalog, r *logview.ReadyTracker) error {
	if len(paths) == 0 {
		return nil
	}
	s := logview.Stream{Catalog: cat, OnEntry: func(e *logview.Entry) error {
		r.Entry(e)
		return nil
	}}
	return s.Add(paths...)
}

// loadMachine reads the profiles of the backup at path. Code 0 means ok.
func loadMachine(path string, stderr io.Writer) (*backup.Machine, int) {
	bks, _, err := backup.Resolve([]string{path})
	if err != nil {
		return nil, fail(stderr, 1, "--settings: %v", err)
	}
	if len(bks) != 1 {
		return nil, fail(stderr, 2, "--settings: want one backup, %s holds %d", path, len(bks))
	}
	b := bks[0]
	if b.MCmPath == "" { // an MCu file named alone: its MCm file from next to it, as levabak takes it
		pb, sib, ok, err := backup.PairSibling(b)
		if err != nil {
			return nil, fail(stderr, 1, "--settings: %v", err)
		}
		if ok {
			b = pb
			_, _ = fmt.Fprintf(stderr, "levalog: --settings: the EEPROM image is %s\n", sib)
		}
	}
	if err := b.Load(); err != nil {
		return nil, fail(stderr, 1, "--settings: %v", err)
	}
	if b.MCm == nil {
		return nil, fail(stderr, 2, "--settings: %s has no MCm dump next to it: the profiles are read from the EEPROM image; give the backup's .mcm.hex file", path)
	}
	if len(b.MCm.Problems) > 0 {
		p := b.MCm.Problems[0]
		return nil, fail(stderr, 2, "--settings: damaged backup, line %d: %s (levabak check shows all)", p.Line, p.Text)
	}
	l, ok := backup.LayoutFor(b.Firmware)
	if !ok {
		fw := b.Firmware
		if fw == "" {
			fw = "unknown (not in the file name)"
		}
		return nil, fail(stderr, 2, "--settings: no profile layout for firmware %s", fw)
	}
	m, err := l.Machine(b.MCm.Image)
	if err != nil {
		return nil, fail(stderr, 1, "--settings: %v", err)
	}
	return &m, 0
}
