package main

import (
	"bufio"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/thomasbach-dev/medewi/leva"
	"github.com/thomasbach-dev/medewi/logview"
	"github.com/thomasbach-dev/medewi/systime"
)

// eventKinds are the values of --event.
var eventKinds = logview.EventKinds

// runSet is the --run selection: numbers and ranges, kept as ranges so
// "1-1000000" costs nothing.
type runSet []struct{ lo, hi int }

func (rs runSet) has(n int) bool {
	for _, r := range rs {
		if r.lo <= n && n <= r.hi {
			return true
		}
	}
	return false
}

// parseRuns parses --run: numbers and ranges, comma-separated ("12",
// "3,5", "7-9", "1,4-6").
func parseRuns(s string) (runSet, error) {
	var out runSet
	for _, p := range splitList(s) {
		lo, hi, isRange := strings.Cut(p, "-")
		a, err := strconv.Atoi(lo)
		b := a
		if err == nil && isRange {
			b, err = strconv.Atoi(hi)
		}
		if err != nil || a < 1 || b < a {
			return nil, fmt.Errorf("bad run %q (want N, N,M or N-M with 1 <= N <= M)", p)
		}
		out = append(out, struct{ lo, hi int }{a, b})
	}
	return out, nil
}

// eventsOpts are the flags of events beyond the input.
type eventsOpts struct {
	run, runKind, program   string
	runAt                   string
	event, fields           string
	match                   string
	agg                     string
	margin, every           time.Duration
	skipStandby, hideMasked bool
	changes, rawValues      bool
	showDumps               bool
}

// events prints the selected events of the input.
func events(args []string, xmlPath string, stdin io.Reader, stdout, stderr io.Writer) int {
	in := input{stdin: stdin}
	var o eventsOpts
	fs := subFlags("events", stderr)
	in.register(fs)
	in.registerNoHeader(fs)
	fs.StringVar(&o.run, "run", "", "only the windows of these runs, by number: 12, 3,5 or 7-9")
	fs.StringVar(&o.runAt, "run-at", "", "only the window of the run that holds this time, or starts at most 1 s after it (60 s for a time to the minute); "+
		"TIME as -s takes it, e.g. '2026-11-14 13:49:57 UTC' (needs the XML; without -s/-u or FILE it reads the raw logs around TIME)")
	fs.StringVar(&o.runKind, "run-kind", "", "only the windows of runs of these kinds: shot, flush, draw")
	fs.StringVar(&o.program, "program", "", "only the windows of these programs, by number as programs lists them: 1, 1,3 or 2-4 (not with --run or --run-kind)")
	fs.Var(systime.NewSpan(&o.margin), "margin", "widen each run window, or the -s/-u window without --run, on both sides (systemd.time span, default 0; needs -s/-u, --run, --run-kind or --program)")
	fs.StringVar(&o.event, "event", "", "only these event kinds, comma-separated: "+kindList())
	fs.StringVar(&o.match, "match", "", "only events whose text contains this, ignoring case: note, notice, banner and reply text, "+
		"a report's raw line, a frame's rows joined with | (not with --every)")
	fs.BoolVar(&o.skipStandby, "skip-standby", false, "drop reports whose pump marker is ?")
	fs.StringVar(&o.fields, "fields", "", "only these data columns, by key (see levalog fields), in this order; csv/jsonl always start with t wall src run run_t")
	fs.BoolVar(&o.hideMasked, "hide-masked", false, "text: omit masked report fields")
	fs.BoolVar(&o.changes, "changes", false, "print a report only when a projected report field changed (each run window starts anew)")
	fs.BoolVar(&o.rawValues, "raw-values", false, "print the raw substrings instead of parsed values")
	fs.BoolVar(&o.showDumps, "show-dumps", false, "print MCu/MCm dump lines instead of redacting them")
	fs.Var(systime.NewSpan(&o.every), "every", "one row per bucket of this systemd.time span, aggregating the non-standby reports")
	fs.StringVar(&o.agg, "agg", "last", "aggregates per bucket for --every (columns key_agg; default plain keys, last value): "+
		"n, first, last, min, max, mean, median, pNN, sd, tmin, tmax, srcmin, srcmax")
	if code, done := parse(fs, args, stderr); done {
		return code
	}
	if code := in.check(fs, stderr); code != 0 {
		return code
	}

	if fs.Changed("match") && o.match == "" {
		return fail(stderr, 2, "--match: want non-empty text")
	}
	every := fs.Changed("every")
	aggGiven := fs.Changed("agg")
	aggs, code := checkEvery(&o, every, aggGiven, stderr)
	if code != 0 {
		return code
	}

	var sel logview.Selection
	runSel, err := parseRuns(o.run)
	if err != nil {
		return fail(stderr, 2, "--run: %v", err)
	}
	if o.program != "" {
		if o.run != "" || o.runKind != "" {
			return fail(stderr, 2, "--program does not combine with --run or --run-kind")
		}
		if runSel, err = parseRuns(o.program); err != nil {
			return fail(stderr, 2, "--program: %v", err)
		}
	}
	var at runAt
	if o.runAt != "" {
		if o.run != "" || o.runKind != "" || o.program != "" {
			return fail(stderr, 2, "--run-at does not combine with --run, --run-kind or --program")
		}
		if at, err = parseRunAt(o.runAt, time.Now()); err != nil {
			return fail(stderr, 2, "--run-at: %v", err)
		}
	}
	if sel.RunKinds, code = parseRunKinds(o.runKind, "--run-kind", stderr); code != 0 {
		return code
	}
	for _, k := range splitList(o.event) {
		if !slices.Contains(eventKinds, logview.Kind(k)) {
			return fail(stderr, 2, "--event: unknown event kind %q (want %s)", k, kindList())
		}
		if in.f == logview.FormatCSV && logview.Kind(k) != logview.KindReport {
			return fail(stderr, 2, "--event: csv holds reports only, not %s", k)
		}
		sel.Events = append(sel.Events, logview.Kind(k))
	}
	keys := dedup(splitList(o.fields))
	if xmlPath == "" {
		for _, c := range []struct {
			set  bool
			flag string
		}{
			{o.fields != "", "--fields"},
			{o.run != "", "--run"},
			{o.runKind != "", "--run-kind"},
			{o.program != "", "--program"},
			{o.runAt != "", "--run-at"},
			{o.changes, "--changes"},
			{every, "--every"},
			{in.f == logview.FormatCSV, "--format csv"},
		} {
			if c.set {
				return needXML(stderr, c.flag)
			}
		}
	}
	// With --every, t wall run run_t in --fields lead the text table; the
	// rest are the report fields it aggregates.
	var lead []string
	if every {
		lead, keys = splitBucketLead(keys)
	}
	if code := checkKeysEarly("--fields", keys, xmlPath, every, stderr); code != 0 {
		return code
	}
	sel.Match = o.match
	sel.Margin = o.margin
	sel.SkipStandby, sel.Changes = o.skipStandby || every, o.changes
	if every {
		sel.Events = []logview.Kind{logview.KindReport}
	}
	byRun := len(runSel) > 0 || len(sel.RunKinds) > 0 || o.runAt != ""
	for _, k := range lead {
		if (k == "run" || k == "run_t") && !byRun {
			return fail(stderr, 2, "--fields: %s needs a run selection with --every (--run, --run-kind, --program or --run-at)", k)
		}
	}
	if fs.Changed("margin") && !byRun && !in.window() {
		return fail(stderr, 2, "--margin needs a window (-s/-u), --run, --run-kind or --program")
	}
	if o.hideMasked && in.f != logview.FormatText {
		return fail(stderr, 2, "--hide-masked applies to --format text only")
	}

	if o.runAt != "" {
		at.window(&in)
	}
	// A selected run is printed whole: with its margins, from files before
	// and after the window.
	since, until := in.since.T, in.until.T
	if !since.IsZero() {
		since = since.Add(-o.margin)
	}
	if !until.IsZero() {
		until = until.Add(o.margin)
	}
	if !byRun {
		// An explicit window takes the margin itself; with --run the
		// window only picks the input and the run windows take it.
		in.since.T, in.until.T = since, until
	}
	sel.Since, sel.Until = in.since.T, in.until.T
	paths, code := in.paths(since, until, stderr)
	if code == 0 && len(paths) == 0 && o.runAt != "" {
		return fail(stderr, 1, "--run-at %s: no raw logs to read", o.runAt)
	}
	if code != 0 || len(paths) == 0 {
		return code
	}
	cat, code := loadCatalog(xmlPath, stderr)
	if code != 0 {
		return code
	}
	if cat == nil {
		_, _ = fmt.Fprintln(stderr, "levalog: no vendor XML (--xml / MEDEWI_XML_PATH); reports shown raw")
	}
	keep := func(r logview.Run) bool {
		if o.runAt != "" {
			return at.keep(r)
		}
		return runSel.has(r.N) || slices.Contains(sel.RunKinds, r.Kind)
	}
	// Text shows run and run_t only with a run selection, or when --fields
	// names them; jsonl and csv always carry them. Pass 1 finds the runs (and the specs --fields is
	// checked against); pass 2 decodes again and writes. Without either,
	// one pass streams.
	runCols := slices.Contains(keys, "run") || slices.Contains(keys, "run_t")
	detect := cat != nil && (byRun || in.f != logview.FormatText || runCols)
	var sc scanned
	var pf *logview.ProgramFinder
	what := "run"
	if o.program != "" {
		pf, what = logview.NewProgramFinder(), "program"
	}
	if detect || len(keys) > 0 || every {
		if sc, err = scan(paths, in.stdinData, in.dir, detect, byRun && in.fromDir(), cat, o.showDumps, in.since.T, in.until.T, keep, pf); err != nil {
			return fail(stderr, 1, "%v", err)
		}
		paths = sc.paths
		if pf != nil {
			sc.useWindows()
		}
	}
	if o.runAt != "" {
		r, err := at.pick(sc.runs)
		if err != nil {
			return fail(stderr, 1, "%v", err)
		}
		runSel = runSet{{r.N, r.N}}
	}
	for _, r := range sc.runs {
		if runSel.has(r.N) {
			sel.Runs = append(sel.Runs, r.N)
		}
	}
	noRun := missingRuns(what, runSel, sel.Runs, sc.runs)
	if bad := unknownKeys(keys, sc.specs, cat); len(bad) > 0 {
		return fail(stderr, 2, "--fields: unknown keys %s (see levalog fields)", strings.Join(bad, ", "))
	}
	for _, k := range keys {
		if k == "pump" || !isMedewiKey(k) {
			sel.ChangeKeys = append(sel.ChangeKeys, k)
		}
	}
	if every {
		cols, textNotes, code := bucketCols(keys, aggs, aggGiven, sc, cat, stderr)
		if code != 0 {
			return code
		}
		return eventsEvery(paths, in.stdinData, cat, sc, sel, o, cols, lead, byRun, in.f, in.noHeader, append(in.notes, textNotes...), noRun, stdout, stderr)
	}

	out := bufio.NewWriter(stdout)
	w := logview.NewWriter(out, in.f, logview.WriterOptions{
		Fields: keys, RawValues: o.rawValues, HideMasked: o.hideMasked, RunCols: byRun, NoHeader: in.noHeader, Loc: time.Local,
	})
	selector := logview.NewSelector(sc.runs, sel)
	problems := sc.problems
	rows := 0
	if !byRun || len(sel.Runs) > 0 || len(sel.RunKinds) > 0 { // --run naming no run prints nothing
		s := logview.Stream{
			Catalog: cat, ShowDumps: o.showDumps, Stdin: in.stdinData,
			OnSource: func(si logview.SourceInfo) error {
				w.Source(si)
				return nil
			},
			OnEntry: func(e *logview.Entry) error {
				if r, ok := selector.Select(e); ok {
					rows++
					return w.Write(r)
				}
				return nil
			},
		}
		err = s.Add(paths...)
		problems = s.Problems
	}
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	if ferr := out.Flush(); err == nil {
		err = ferr
	}
	warn(stderr, in.notes)
	warn(stderr, problems)
	warn(stderr, sc.warns)
	warn(stderr, w.Warnings())
	warn(stderr, noRun)
	if rows == 0 && len(noRun) == 0 && err == nil {
		warn(stderr, []string{dropReason(selector, o, false)})
	}
	if err != nil {
		return fail(stderr, 1, "%v", err)
	}
	return 0
}

// missingRuns says, for each --run item that names no run of the input,
// that there is no such run, with the runs there are.
func missingRuns(what string, runSel runSet, selected []int, runs []logview.Run) []string {
	var out []string
	for _, rr := range runSel {
		if slices.ContainsFunc(selected, func(n int) bool { return rr.lo <= n && n <= rr.hi }) {
			continue
		}
		name := strconv.Itoa(rr.lo)
		if rr.hi != rr.lo {
			name += "-" + strconv.Itoa(rr.hi)
		}
		have := "no " + what + "s"
		switch {
		case len(runs) == 1:
			have = what + " " + strconv.Itoa(runs[0].N)
		case len(runs) > 1:
			have = fmt.Sprintf("%ss %d-%d", what, runs[0].N, runs[len(runs)-1].N)
		}
		out = append(out, fmt.Sprintf("--%s %s: no such %s (%s)", what, name, what, have))
	}
	return out
}

// dropReason says why events printed no row: the events read, what each
// filter dropped and what was left. With every, the filters --every
// implies are named after it.
func dropReason(s *logview.Selector, o eventsOpts, every bool) string {
	parts := []string{fmt.Sprintf("%d events read", s.Seen())}
	left := s.Seen()
	for _, d := range s.Drops() {
		name := d.Filter
		switch {
		case every && name == "--event report" && o.event == "":
			name = "--every (reports only)"
		case every && name == "--skip-standby" && !o.skipStandby:
			name = "--every (no standby)"
		}
		parts = append(parts, fmt.Sprintf("%s: %d dropped", name, d.N))
		left -= d.N
	}
	return strings.Join(append(parts, fmt.Sprintf("%d left", left)), "; ")
}

func kindList() string {
	s := make([]string, len(eventKinds))
	for i, k := range eventKinds {
		s[i] = string(k)
	}
	return strings.Join(s, ", ")
}

func isMedewiKey(k string) bool {
	return slices.ContainsFunc(logview.MedewiColumns, func(c logview.Column) bool { return c.Key == k })
}

// unknownKeys returns the keys that are neither medewi's nor in the XML of
// any of the report specs of the input or the catalog's default spec.
func unknownKeys(keys []string, specs map[*leva.RecordSpec]bool, cat *logview.Catalog) []string {
	known := map[string]bool{}
	all := maps.Clone(specs)
	if all == nil {
		all = map[*leva.RecordSpec]bool{}
	}
	if spec, _ := cat.Lookup(""); spec != nil {
		all[spec] = true
	}
	for spec := range all {
		cols, _ := logview.Columns(spec) // a clash surfaces when writing
		for _, c := range cols {
			known[c.Key] = true
		}
	}
	var bad []string
	for _, k := range keys {
		if !known[k] && !isMedewiKey(k) {
			bad = append(bad, k)
		}
	}
	return bad
}

// splitBucketLead splits keys into the leading columns of the --every
// table (logview.BucketLeadKeys) and the rest, each in keys' order.
func splitBucketLead(keys []string) (lead, rest []string) {
	for _, k := range keys {
		if slices.Contains(logview.BucketLeadKeys, k) {
			lead = append(lead, k)
		} else {
			rest = append(rest, k)
		}
	}
	return lead, rest
}

// checkKeysEarly reports the keys of flag that cannot be valid, before
// the input is read: a usage error comes before a file error
// (docs/cli-conventions.md). A key in none of the specs the XML at
// xmlPath can give is refused; with stats (runs --stats, events --every
// --fields: report fields only, after the table's leading columns are
// split off), so is a medewi column other than pump,
// which needs no XML. The wording is the later check's (checkStats,
// unknownKeys). A key some XML knows is checked against the input's specs
// after the scan; an XML that does not load is left to loadCatalog.
func checkKeysEarly(flag string, keys []string, xmlPath string, stats bool, stderr io.Writer) int {
	what := "unknown keys"
	if stats {
		what = "unknown report fields"
	}
	var bad []string
	if stats {
		for _, k := range keys {
			if k != "pump" && isMedewiKey(k) {
				bad = append(bad, k)
			}
		}
	}
	if len(keys) > 0 && xmlPath != "" {
		if cat, err := logview.LoadCatalog(xmlPath); err == nil {
			specs := map[*leva.RecordSpec]bool{}
			for _, s := range cat.Specs() {
				specs[s] = true
			}
			if len(specs) > 0 { // no XML loads: loadCatalog and the scan say so
				bad = append(bad, unknownKeys(keys, specs, nil)...)
			}
		}
	}
	if len(bad) > 0 {
		return fail(stderr, 2, "%s: %s %s (see levalog fields)", flag, what, strings.Join(bad, ", "))
	}
	return 0
}

// checkEvery validates --every, --agg and the flags --every excludes; it
// returns the aggregates of --agg.
func checkEvery(o *eventsOpts, every, aggGiven bool, stderr io.Writer) ([]logview.Agg, int) {
	if !every {
		if aggGiven {
			return nil, fail(stderr, 2, "--agg needs --every")
		}
		return nil, 0
	}
	if o.every <= 0 {
		return nil, fail(stderr, 2, "--every: want a span above 0, not %q", systime.FormatSpan(o.every))
	}
	if o.match != "" {
		return nil, fail(stderr, 2, "--match does not apply to --every (buckets aggregate reports)")
	}
	for _, k := range splitList(o.event) {
		if logview.Kind(k) != logview.KindReport {
			return nil, fail(stderr, 2, "--event %s: --every aggregates reports only", k)
		}
	}
	for _, c := range []struct {
		set  bool
		flag string
	}{{o.changes, "--changes"}, {o.hideMasked, "--hide-masked"}, {o.rawValues, "--raw-values"}, {o.showDumps, "--show-dumps"}} {
		if c.set {
			return nil, fail(stderr, 2, "%s does not apply to --every", c.flag)
		}
	}
	aggs, err := logview.ParseAggs(o.agg)
	if err != nil {
		return nil, fail(stderr, 2, "--agg: %v", err)
	}
	return aggs, 0
}

// bucketCols are the columns of events --every: each key with each
// aggregate (plain keys with the default last). Without keys they are
// pump and the XML keys of the input's reports; a text field then gets
// only last, and so does a named one when --agg holds a numeric
// aggregate (notes says so).
func bucketCols(keys []string, aggs []logview.Agg, aggGiven bool, sc scanned, cat *logview.Catalog, stderr io.Writer) (cols []logview.BucketCol, notes []string, code int) {
	implied := len(keys) == 0
	if implied {
		var err error
		if keys, err = logview.ReportKeys(sc.specOrder...); err != nil {
			return nil, nil, fail(stderr, 1, "%v", err)
		}
	} else if code := checkStats("--fields", keys, sc.specs, cat, stderr); code != 0 {
		return nil, nil, code
	}
	last := logview.Agg{Name: "last"}
	perKey, notes := aggsPerKey(keys, aggs, sc.specs, cat)
	if implied { // implied text fields get last without a note
		notes = nil
	}
	for i, k := range keys {
		switch {
		case !aggGiven:
			cols = append(cols, logview.BucketCol{Key: k, Agg: last, Plain: true})
		case implied && isTextKey(k, sc.specs, cat):
			cols = append(cols, logview.BucketCol{Key: k, Agg: last})
		default:
			for _, a := range perKey[i] {
				cols = append(cols, logview.BucketCol{Key: k, Agg: a})
			}
		}
	}
	return cols, notes, 0
}

// eventsEvery streams the input into buckets and writes them.
func eventsEvery(paths []string, stdin []byte, cat *logview.Catalog, sc scanned, sel logview.Selection, o eventsOpts,
	cols []logview.BucketCol, lead []string, byRun bool, f logview.Format, noHeader bool, notes, noRun []string, stdout, stderr io.Writer,
) int {
	out := bufio.NewWriter(stdout)
	w := logview.NewBucketWriter(out, f, cols, byRun, time.Local, noHeader, lead)
	b := logview.NewBucketer(o.every, cols, byRun)
	n := 0
	write := func(rows []logview.BucketRow) error {
		for _, r := range rows {
			if err := w.Write(r); err != nil {
				return err
			}
			n++
		}
		return nil
	}
	selector := logview.NewSelector(sc.runs, sel)
	problems := sc.problems
	var err error
	if !byRun || len(sel.Runs) > 0 || len(sel.RunKinds) > 0 { // --run naming no run prints nothing
		s := logview.Stream{
			Catalog: cat, Stdin: stdin,
			OnSource: func(si logview.SourceInfo) error {
				return write(b.Source(si))
			},
			OnEntry: func(e *logview.Entry) error {
				for _, r := range selector.SelectAll(e) {
					if err := write(b.Add(r)); err != nil {
						return err
					}
				}
				return nil
			},
		}
		err = s.Add(paths...)
		problems = s.Problems
	}
	if err == nil {
		err = write(b.Close())
	}
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	if ferr := out.Flush(); err == nil {
		err = ferr
	}
	warn(stderr, notes)
	warn(stderr, problems)
	warn(stderr, sc.warns)
	warn(stderr, b.Missing())
	warn(stderr, noRun)
	if n == 0 && len(noRun) == 0 && err == nil {
		warn(stderr, []string{dropReason(selector, o, true)})
	}
	if err != nil {
		return fail(stderr, 1, "%v", err)
	}
	return 0
}
