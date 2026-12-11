package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/spf13/pflag"

	"github.com/thomasbach-dev/medewi/internal/cli"

	"github.com/thomasbach-dev/medewi/brew"
	"github.com/thomasbach-dev/medewi/leva"
	"github.com/thomasbach-dev/medewi/logview"
	"github.com/thomasbach-dev/medewi/rawlog"
	"github.com/thomasbach-dev/medewi/systime"
)

// maxExtend caps how many raw logs are appended to finish an open run.
const maxExtend = 24

// input holds the input flags all subcommands share.
type input struct {
	dir          string
	since, until systime.Timestamp
	format       string
	f            logview.Format
	args         []string
	notes        []string // directories skipped while resolving the input
	stdin        io.Reader
	stdinData    []byte // stdin's capture, read by readStdin for an argument -
	noHeader     bool   // --no-header, registered by the subcommands that print comment lines
}

func (in *input) register(fs *pflag.FlagSet) {
	in.registerWindow(fs)
	fs.StringVar(&in.format, "format", "text", "output format: text, jsonl or csv")
}

// registerNoHeader registers --no-header.
func (in *input) registerNoHeader(fs *pflag.FlagSet) {
	fs.BoolVar(&in.noHeader, "no-header", false, "text: omit the # comment lines and the column header row")
}

// registerWindow registers --dir, -s/--since and -u/--until: the input
// flags without --format.
func (in *input) registerWindow(fs *pflag.FlagSet) {
	in.dir = cli.Env(defaultRawDir, "MEDEWID_RAW_DIR")
	fs.StringVar(&in.dir, "dir", in.dir, "raw-log directory used without FILE (env MEDEWID_RAW_DIR)")
	fs.VarP(&in.since, "since", "s", "from this time on (inclusive)")
	fs.VarP(&in.until, "until", "u", "before this time (exclusive)")
}

// check validates the flags after parsing; code 0 means ok.
func (in *input) check(fs *pflag.FlagSet, stderr io.Writer) int {
	f, err := logview.ParseFormat(in.format)
	if err != nil {
		return fail(stderr, 2, "--format: %v", err)
	}
	if in.noHeader && f != logview.FormatText {
		return fail(stderr, 2, "--no-header applies to --format text only")
	}
	in.f, in.args = f, fs.Args()
	return 0
}

func (in *input) window() bool { return !in.since.T.IsZero() || !in.until.T.IsZero() }

// fromDir reports whether the input is the raw logs of --dir.
func (in *input) fromDir() bool { return len(in.args) == 0 }

// readStdin reads stdin's capture when an argument is - (StdinPath), which
// may be given once. Code 0 means ok.
func (in *input) readStdin(stderr io.Writer) int {
	switch n := countStdin(in.args); {
	case n == 0:
		return 0
	case n > 1:
		return fail(stderr, 2, "- (a capture from stdin) may be given only once")
	}
	data, err := io.ReadAll(in.stdin)
	if err != nil {
		return fail(stderr, 1, "stdin: %v", err)
	}
	in.stdinData = data
	return 0
}

// countStdin counts the arguments that name stdin.
func countStdin(args []string) int {
	n := 0
	for _, a := range args {
		if a == logview.StdinPath {
			n++
		}
	}
	return n
}

// paths resolves the input files, selecting raw logs for [since, until).
// Code 0 means ok; otherwise the error is printed. With no file to read it
// prints why and returns none with code 0. The notes on skipped
// directories, and why a directory gave no file while others did, are
// left in in.notes for after the output.
func (in *input) paths(since, until time.Time, stderr io.Writer) ([]string, int) {
	if code := in.readStdin(stderr); code != 0 {
		return nil, code
	}
	srcs, notes, empty, err := sourcePaths(in.args, in.dir, since, until, in.window())
	if err != nil {
		return nil, fail(stderr, 1, "%v", err)
	}
	notes = append(notes, empty...)
	in.notes = notes
	if len(srcs) == 0 {
		warn(stderr, notes)
		return nil, 0
	}
	out := make([]string, 0, len(srcs))
	for _, s := range srcs {
		if in.window() && !s.raw {
			return nil, fail(stderr, 2, "--since/--until need raw logs with wall time; %s is a capture", s.path)
		}
		out = append(out, s.path)
	}
	return out, 0
}

// loadCatalog opens --xml; nil without one. Code 0 means ok.
func loadCatalog(xmlPath string, stderr io.Writer) (*logview.Catalog, int) {
	if xmlPath == "" {
		return nil, 0
	}
	cat, err := logview.LoadCatalog(xmlPath)
	if err != nil {
		return nil, fail(stderr, 1, "--xml: %v", err)
	}
	return cat, 0
}

// scanned is what the first pass over an input keeps: no entries, only the
// runs and the report specs in use.
type scanned struct {
	paths     []string // the input, with the raw logs appended to finish runs
	runs      []logview.Run
	programs  []logview.Program
	specs     map[*leva.RecordSpec]bool
	specOrder []*leva.RecordSpec // the keys of specs, in first-seen order
	problems  []string
	warns     []string
	// Reports in [since, until): all, decoded, decoded with pump marker
	// *; the XML names of those not decoded for want of an XML.
	reports, decoded, pumping int
	noXML                     []string
}

// scan decodes paths one file at a time and collects the report specs and,
// when detect is set, the runs that start in [since, until). When extend is
// set too (input from dir), it decodes the next raw log of dir while a run
// that keep selects is open at the end, up to maxExtend files. With a
// ProgramFinder the programs are collected too, and an open program counts
// instead of an open run.
func scan(paths []string, stdin []byte, dir string, detect, extend bool, cat *logview.Catalog, showDumps bool,
	since, until time.Time, keep func(logview.Run) bool, pf *logview.ProgramFinder,
) (scanned, error) {
	sc := scanned{paths: slices.Clone(paths), specs: map[*leva.RecordSpec]bool{}}
	finder := logview.NewRunFinder(brew.DefaultConfig())
	s := logview.Stream{
		Catalog: cat, ShowDumps: showDumps, Stdin: stdin,
		OnSource: func(si logview.SourceInfo) error {
			finder.Source(si)
			if pf != nil {
				pf.Source(si)
			}
			return nil
		},
		OnEntry: func(e *logview.Entry) error {
			if e.Spec != nil && !sc.specs[e.Spec] {
				sc.specs[e.Spec] = true
				sc.specOrder = append(sc.specOrder, e.Spec)
			}
			if detect {
				finder.Entry(e)
			}
			if pf != nil {
				pf.Entry(e)
			}
			if e.Kind == logview.KindReport && (!e.HasWall || inWindow(e.Wall, since, until)) {
				sc.reports++
				switch {
				case e.Record != nil:
					sc.decoded++
					if len(e.Raw) > 2 && e.Raw[2] == '*' {
						sc.pumping++
					}
				case e.Spec == nil && !slices.Contains(sc.noXML, e.XML):
					sc.noXML = append(sc.noXML, e.XML)
				}
			}
			return nil
		},
	}
	err := s.Add(paths...)
	sc.problems = s.Problems
	if err != nil || !detect {
		return sc, err
	}
	var all []string
	next := -1
	for extra := 0; ; extra++ {
		sc.runs = finder.Runs(since, until)
		open := slices.ContainsFunc(sc.runs, func(r logview.Run) bool { return r.OpenAtEnd && keep(r) })
		if pf != nil {
			sc.programs = pf.Programs(since, until)
			open = slices.ContainsFunc(sc.programs, func(p logview.Program) bool { return p.OpenAtEnd })
		}
		if !extend || len(sc.paths) == 0 || !open {
			return sc, nil
		}
		if all == nil {
			if all, err = logview.Select(dir, time.Time{}, time.Time{}); err != nil {
				return sc, err
			}
			next = slices.Index(all, sc.paths[len(sc.paths)-1]) + 1
		}
		if next <= 0 || next >= len(all) {
			return sc, nil
		}
		if extra == maxExtend {
			sc.warns = []string{fmt.Sprintf("a run is still open after %d more raw logs; stopped reading at %s",
				maxExtend, sc.paths[len(sc.paths)-1])}
			return sc, nil
		}
		// Only the appended file is decoded; the XML carries on.
		sc.paths = append(sc.paths, all[next])
		err = s.Add(all[next])
		sc.problems = s.Problems
		if err != nil {
			return sc, err
		}
		next++
	}
}

// inWindow reports whether t lies in [since, until); a zero bound is open.
func inWindow(t, since, until time.Time) bool {
	return (since.IsZero() || !t.Before(since)) && (until.IsZero() || t.Before(until))
}

// source is one file to decode: a raw log (start from its name) or a
// capture log.jsonl.
type source struct {
	path  string
	raw   bool
	start time.Time
}

// sourcePaths resolves the FILE|DIR arguments, or dir when there are
// none, and sorts the files by start time: captures and -, which have
// none, before the raw logs, in argument order among themselves. A directory is, in this order: a capture
// (holding log.jsonl; its subdirectories are ignored), a raw-log directory
// (holding raw logs, of which those overlapping the window are read), or
// the parent of captures: its direct subdirectories holding log.jsonl, in
// name order. Other subdirectories of a parent are skipped with a note.
// With neighbours, the raw logs just before and after those a directory
// selects are added too, so run detection sees a run that crosses into or
// out of the window from a file outside it. empty says why a directory
// gave no file. An argument - (logview.StdinPath) is the capture on stdin.
func sourcePaths(args []string, dir string, since, until time.Time, neighbours bool) (srcs []source, notes, empty []string, err error) {
	var paths []string
	if len(args) == 0 {
		args = []string{dir}
	}
	for _, a := range args {
		if a == logview.StdinPath {
			paths = append(paths, a)
			continue
		}
		fi, err := os.Stat(a)
		if err != nil {
			return nil, nil, nil, splitTimeHint(a, err)
		}
		if !fi.IsDir() {
			paths = append(paths, a)
			continue
		}
		if isCapture(a) {
			paths = append(paths, filepath.Join(a, "log.jsonl"))
			continue
		}
		all, err := logview.Select(a, time.Time{}, time.Time{})
		if err != nil {
			return nil, nil, nil, err
		}
		if len(all) > 0 {
			sel, err := logview.Select(a, since, until)
			if err != nil {
				return nil, nil, nil, err
			}
			if neighbours && len(sel) > 0 {
				if sel, err = withNeighbours(a, sel); err != nil {
					return nil, nil, nil, err
				}
			}
			if len(sel) == 0 {
				empty = append(empty, "no raw logs for this window in "+a)
			}
			paths = append(paths, sel...)
			continue
		}
		caps, skipped, err := captureSubdirs(a)
		if err != nil {
			return nil, nil, nil, err
		}
		notes = append(notes, skipped...)
		if len(caps) == 0 {
			empty = append(empty, fmt.Sprintf("no logs in %s (no log.jsonl, no *.jsonl.gz, no capture subdirectories)", a))
		}
		paths = append(paths, caps...)
	}
	srcs = make([]source, 0, len(paths))
	for _, p := range paths {
		start, ok := rawlog.FileStart(filepath.Base(p))
		srcs = append(srcs, source{path: p, raw: ok, start: start})
	}
	sort.SliceStable(srcs, func(i, j int) bool { return srcs[i].start.Before(srcs[j].start) })
	return srcs, notes, empty, nil
}

// isCapture reports whether dir holds a capture's log.jsonl.
func isCapture(dir string) bool { return fileExists(filepath.Join(dir, "log.jsonl")) }

// captureSubdirs returns the log.jsonl of each direct subdirectory of dir
// that is a capture, in name order, and a note for each other one.
func captureSubdirs(dir string) (logs, skipped []string, err error) {
	entries, err := os.ReadDir(dir) // sorted by name
	if err != nil {
		return nil, nil, err
	}
	for _, e := range entries {
		sub := filepath.Join(dir, e.Name())
		if fi, err := os.Stat(sub); err != nil || !fi.IsDir() {
			continue
		}
		switch {
		case isCapture(sub):
			logs = append(logs, filepath.Join(sub, "log.jsonl"))
		case fileExists(filepath.Join(sub, "log.partial.jsonl")):
			skipped = append(skipped, "skipped "+sub+": interrupted capture (log.partial.jsonl)")
		default:
			skipped = append(skipped, "skipped "+sub+": not a capture")
		}
	}
	return logs, skipped, nil
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// withNeighbours adds the raw logs of dir just before and after sel, a
// contiguous selection of it.
func withNeighbours(dir string, sel []string) ([]string, error) {
	all, err := logview.Select(dir, time.Time{}, time.Time{})
	if err != nil {
		return nil, err
	}
	i, j := slices.Index(all, sel[0]), slices.Index(all, sel[len(sel)-1])
	if i < 0 || j < 0 {
		return sel, nil
	}
	return all[max(i-1, 0):min(j+2, len(all))], nil
}

// splitTimeHint explains a missing FILE argument that parses as a
// timestamp: most likely the time part of a --since/--until value split at
// its space because the quotes were lost (typically through ssh, which
// re-splits the remote command).
func splitTimeHint(arg string, err error) error {
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if _, perr := systime.ParseTimestamp(arg, time.Now(), time.Local); perr != nil {
		return err
	}
	return fmt.Errorf("%w; %q looks like the time part of --since/--until: quote the whole timestamp "+
		"(through ssh, also quote the remote command)", err, arg)
}
