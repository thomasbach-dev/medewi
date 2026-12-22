package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/pflag"
)

// helpHead opens levalog --help: the synopsis and the subcommands.
const helpHead = `usage: levalog [--xml F] SUBCOMMAND [OPTIONS] [FILE|DIR ...]

  fields   list the report fields: key, name, unit, factor, offset, source
  runs     list pump runs (shot, flush) and wand draws, numbered
  programs list program runs (warm-up, backflush, descale, ...), numbered
  shots    sum up each shot by phase: pre-infusion, main phase, skips, READY
  events   print events, with selection, projection and formats
  summary  what each source holds: sessions, firmware, XML, events, modes, READY, runs, masked fields, gaps
  extract  cut a window of the raw logs out as a capture (log.jsonl + manifest.json)

levalog SUBCOMMAND --help prints what that subcommand does, its columns, its
flags and its examples.`

// helpTouches is what levalog touches (docs/cli-conventions.md).
const helpTouches = "Touches: nothing on the machine: levalog reads raw logs and captures;\nextract writes a capture directory."

// helpShared is what every subcommand shares: the input, the time forms,
// the formats, --xml and --dir, problems and exit codes.
const helpShared = `Input, for all subcommands: FILE|DIR ... are raw logs (*.jsonl.gz) or captures
(log.jsonl, plain or gzip). A DIR is a capture directory (containing
log.jsonl), a raw-log directory, or else the parent of capture directories:
its subdirectories holding log.jsonl, in name order (others are skipped
with a note). A FILE - reads a capture log.jsonl from stdin, once (events,
runs, summary, fields; not extract): no manifest, no wall time, and its
source prints as -. Captures (and -) come before raw logs, in argument
order among themselves; raw logs in start order. Without FILE or DIR, the
raw logs in --dir that overlap the window. -s/--since T (inclusive) and
-u/--until T (exclusive) take a systemd.time(7) timestamp in local time:
"2026-11-10 10:40", "10:40", "-5min", "yesterday", with an optional " UTC";
they need raw logs. --format is text (default), jsonl or csv.

--xml is a file, used for every source, or a directory of NAME.xml files,
one per XML name a session reports (MC? XML=NAME). It defaults to
$MEDEWID_XML_PATH, then $MEDEWI_XML_PATH. Without it events shows reports
raw; fields, runs and programs need it. --dir defaults to $MEDEWID_RAW_DIR, then
` + defaultRawDir + `. Problems (a missing XML, unparseable values) go to stderr
as "levalog: ..." lines after the output and do not change the exit code;
so does the reason for an empty result (what each filter dropped, a --run
that names no run).
Exit codes: 0 ok, 1 read error, 2 usage error.`

// helpXMLPointer names --xml in each pointer line.
const helpXMLPointer = "--xml F before the subcommand (env MEDEWID_XML_PATH, then MEDEWI_XML_PATH): levalog --help"

// subHelp is one subcommand's part of the help.
type subHelp struct {
	name     string
	text     string   // synopsis and paragraphs
	examples []string // "  levalog ...  # what" lines
	rawOnly  bool     // reads raw logs only: no captures, no -, no --format
	touches  string   // the Touches: line; empty: reads files only
}

// touchesLine is h's Touches: line (docs/cli-conventions.md).
func (h subHelp) touchesLine() string {
	if h.touches == "" {
		return "Touches: nothing: reads files only"
	}
	return "Touches: " + h.touches
}

// pointer is the line ending h's SUBCOMMAND --help: the shared rules it
// uses, found in levalog --help.
func (h subHelp) pointer() string {
	if h.rawOnly {
		return "Input FILE|DIR (raw logs or a raw-log directory), the -s/-u time forms, " + helpXMLPointer
	}
	return "Input FILE|DIR (raw logs, captures, a raw-log or capture directory, - for stdin), the -s/-u time forms, --format, " +
		helpXMLPointer
}

var subHelps = []subHelp{
	{
		name: "fields",
		text: `usage: levalog fields [--format F] [FILE|DIR ...]

fields lists the report fields of the XML in effect at the end of the
input (with --xml FILE and no readable input, that file): key, name, unit,
factor, offset, source. Its keys are what events --fields, runs --stats
and the report columns use. It needs the XML. In text, a "# xml: NAME"
line and a header row come first; --no-header leaves them out.`,
		examples: []string{
			"  levalog fields captures/warmup-ready                           # the keys --fields takes",
		},
	},
	{
		name: "runs",
		text: `usage: levalog runs [--kind K] [--stats KEYS [--agg LIST]] [--format F] [FILE|DIR ...]

runs numbers the runs that start in the window, from 1, counting over the
whole input given; events --run N with the same input names the same run,
so to address a run of one capture, pass that capture. Run detection also
reads the raw log just before and after the window, and a selected run is
printed whole. It needs the XML.

runs prints RUN KIND START T DURATION PEAK_BAR VOLUME_ML TRUNCATED XML SRC,
all of the run's first sample (PEAK_BAR is empty for draws). In text, SRC (and
srcmin/srcmax) is relative to --dir for a file under it; csv and jsonl keep
the path. START is
its wall time; for a capture, the manifest's recorded time (taken when levacap
wrote it, just after its last event) less the time from the run to the
capture's last event; empty for a capture without one. runs --stats KEYS
[--agg LIST] appends key_agg columns aggregated over the non-standby
reports of each run window (first to last sample). --agg takes n, first,
last, min, max, mean, median, pNN, sd, tmin, tmax, srcmin, srcmax (default
n,min,max,mean for runs); tmin/tmax are the run_t of the minimum/maximum,
srcmin/srcmax its src, each of the first occurrence on ties, and n counts
the unmasked values. A text field (pump, mode, ...) named with a numeric
aggregate gets only key_last and a note, here and in events --every.`,
		examples: []string{
			"  levalog runs --kind shot --stats pressure --agg max,tmax,srcmax  # peak, when, where",
		},
	},
	{
		name: "programs",
		text: `usage: levalog programs [--settings BACKUP] [--format F] [FILE|DIR ...]

programs numbers the program runs that start in the window, from 1, over the
whole input given (another -s/-u renumbers them): warm-up, autotune,
pressure-test, flow-test, backflush, descale, purge. Detection uses the pump
marker, phase, pressure, setpoint, mode and flow-meter ticks of the reports;
the LCD frames, where the log has them, are a cross-check. It also reads the
raw log just before and after the window, and a program is printed whole. It
needs the XML.

programs prints PROGRAM KIND START T DURATION OUTCOME STATUS EVIDENCE
PULSES PUMP_S VOLUME_ML PEAK_BAR SETTINGS_MATCH NOTES XML SRC (START, T, XML
and SRC as in runs). Text START has a space; scripts want csv or jsonl. STATUS
says how sure the KIND is, OUTCOME says how it ended; they are independent:
  STATUS   confirmed  the rules match; the LCD or the settings agree
           inferred   the rules match; nothing confirms it
           conflict   the LCD or the settings contradict the rules (NOTES)
           lcd        only the LCD names the program
  OUTCOME  finished   the log shows the program's own end
           aborted    the log shows it stopped early
           cut        its start or end is not in the log: the input ends,
                      the connection dropped, or
                      a program that began before the input
           unknown    no evidence; most aborts look like ends
EVIDENCE is report, lcd, settings or several. --settings takes a backup
(MCu dump) that was current for the whole input; levalog
does not check the backup's date. SETTINGS_MATCH is then yes
or no for warm-up, backflush and descale, empty for what cannot be compared.
Settings never add or drop a program; they turn a purge at the temperature
of the descale profile into a descale. VOLUME_ML is empty when a pulse's volume
is unknown. csv adds rule_version; jsonl adds it, pulses_detail (t in s from
the program's start; stage is descaler or purge within a descale) and
figures, by kind:
  pressure-test  steps: [phase in degrees, bar] at the end of each step
  flow-test      steps: [phase in degrees, ml/s]
  autotune       before, after: kc, ti, td; periods_s: the relay cycles
  backflush      hold_bar: median pressure of each pulse's second half
                 (rinse pulses pulsate, so theirs lies below the peak);
                 leak_bar: pressure at both ends of the longest pause
  warm-up        schedule: [s after the ramp's start, duration in s, phase]
A flush, a shot and the valve test are no programs; runs still lists each
pulse of a program as a flush.`,
		examples: []string{
			"  levalog programs -s '2w ago' --format jsonl | jq .figures      # numbers for wear tracking",
		},
	},
	{
		name: "shots",
		text: `usage: levalog shots [--settings BACKUP] [--run N|--run-at TIME] [--format F] [FILE|DIR ...]

shots sums up each shot by phase, one row per shot (runs of kind shot;
flushes and draws are left out): pre-infusion up to the first report of the
profile's shot segment, then the main phase. Run numbers, --run and
--run-at are those of runs and events --run-at. It needs the XML.

The boundary comes from the profile: --settings BACKUP (an MCm dump, or a
pair) must hold the settings the shot ran with; levalog does not check the
backup's date. The profile's clock starts at the first report with
Pressure SP set (the flood pressure reached) and pre-infusion ends when it
reaches the last pre-infusion point's time; a [NEXT] moves the clock to the
next point. Where the clock cannot place a report (line timing, the
unseen start), its Pressure SP decides: the pre-infusion points' value
there against the shot points'. The phase columns stay empty, the reason in
NOTES, when the shot's profile (its label in the reports) is not the
backup's profile in use or the slot labels differ, when the profile uses
what the rule does not model (drop ends PI, pre-infusion repeat or wait,
resize), when Pressure SP does not follow the profile or cannot decide,
and when the shot ends in pre-infusion. Without --settings they stay empty.

Columns; unknown is - in text, empty in csv, null in jsonl:
  run, start, t, duration  as in runs
  profile     the profile label the shot's first report names
  pi_s        run time of the first report of the shot segment
  pi_ml       Volume at that report: ml since pump start, flood included
  pi_gap_s    time since the report before it: how exactly pi_s is known
  skips       run times of the [NEXT] notices (text 2.6,3.1; csv spaces)
  main_s      from pi_s to the shot's last report
  flow_start  mean Flow rate over the main phase's first 2 s (ml/s)
  flow_end    the same over its last 2 s; flow_rise is end minus start
  bar_start   mean Pressure over the first 2 s; bar_end over the last 2 s
  temp_start  Temperature PID1 at the shot's first report; temp_end last
  ready       yes: a [READY] came before the shot and no report since was
              out of mode PID; no: one was (eco, standby, cold, ...)
  ready_s     time from that [READY] to the shot's first report
  notes       why a column is empty
Each 2 s mean needs 4 values, and a main phase shorter than 2 s has none; a
cut shot has no end values. READY is unknown after a pause of over 60 s in
the reports (eco or a power cycle can hide there) and when the input has
no [READY] and no mode change before the shot. On the raw logs of --dir
shots reads back up to 24 logs for one; with FILE only what it holds.`,
		examples: []string{
			"  levalog shots -s today --settings backup.mcm.hex                # how fast was the main phase: flow_start, flow_end, main_s",
			"  levalog shots --run-at 09:00 --settings backup.mcm.hex          # how much went in during pre-infusion: pi_ml, pi_s",
			"  levalog shots -s today --format csv                             # when was the skip: skips, no --settings needed",
			"  levalog shots -s today --format jsonl                           # was the machine READY: ready, ready_s",
		},
	},
	{
		name: "events",
		text: `usage: levalog events [--run N|--run-at TIME|--run-kind K|--program N] [--margin SPAN] [--event KINDS] [--match TEXT]
       [--fields KEYS] [--every SPAN [--agg LIST]] [--format F] [FILE|DIR ...]

events --run N names a run as runs numbers it, over the same input.
events --run-at TIME names the run by its time, not its number, so the window
does not matter: the run holding TIME (first to last sample), else the run
starting at most 1 s after it (60 s when TIME is given to the minute, as
medewictl brew list prints it). Two such runs, or none, exit 1 and name the runs
with their start times. TIME is a -s/-u timestamp ('2026-11-14 13:49:57 UTC' as
brew show prints it); without -s/-u or FILE the raw logs from 15 min before to
2 min after TIME are read, and run and run_t count in them. Not with --run,
--run-kind or --program. extract takes --run-at too; runs does not.
events --program N names a program as programs numbers it; run and run_t are
then the program's number and the time since its first sample. Keep the same
-s/-u: another window renumbers programs.
events --match TEXT keeps only events whose text contains TEXT, ignoring case
(note and notice text, banner and reply lines, a report's raw line, a frame's
rows joined with |); it does not combine with --every.
medewictl machine mark TEXT writes a note "mark: TEXT"; find marks with
levalog events --event note --match TEXT
events --margin SPAN (default 0) widens each run window on both sides; without
--run/--run-kind it widens the -s/-u window instead (an open side stays open),
and it needs one of them. With --run and -s/-u, -s/-u only pick the input and
the margin goes to the run windows.

events --every SPAN [--agg LIST] prints one row per bucket of SPAN instead:
t (bucket start), wall, src (jsonl and csv: the source path), run and run_t
with a run selection, reports (the non-standby reports in it), then each
field's last value under its plain key, or key_agg columns with --agg. Text
starts a table, header repeated, after each "# PATH" and "# xml: NAME" line.
With a run selection a row's source is that of the run's first sample.
Buckets start at run_t 0 per run with a run selection, else per source: for
captures from t 0; for raw logs at multiples of SPAN since the Unix epoch,
so on UTC: --every 1d starts at 00:00 UTC, and a file's first bucket can
start before the file, at a negative t. Empty buckets are left out. Without
--fields: pump and every report field (with --agg, text fields only as
key_last). In text, --fields may name t, wall, run, run_t: then only those
lead the table, in --fields' order, and reports is left out (run and run_t
need a run selection here); naming no report field still shows them all.

events text: T WALL DIR EVENT, then RUN RUN_T with --run/--run-kind; when
--fields names any of t, wall, dir, event, run, run_t, only those lead,
in --fields' order, without padding before the first (run and run_t then
also without a run selection; finding runs needs the XML). Then
src=, src_end=, xml= when --fields names them, then report fields as
key=value (pump and mode first) or the line's text. Comment lines: "# PATH"
when the source changes, followed by "# notes: ..." for a capture with
manifest notes (one comment line per line of notes), and "# xml: NAME"
when the XML changes. --no-header (text only) leaves them out, and with
--every the header row of the table too. --fields selects the data columns;
csv and jsonl always start with t wall src run run_t (run and run_t empty or
null outside a run window), naming them in --fields does not repeat them.
jsonl: one object per event, always with
event and glued too; csv: reports only, with a header row.

Columns medewi adds; everything after them is the machine's data (report
fields from the XML, frame fields, or the raw text of other lines):
  t        seconds since the start of the file (raw log) or session (capture)
  wall     wall clock, raw logs only: local time in text, UTC (RFC 3339 with
           milliseconds) in jsonl and csv
  src      PATH:N, the input file and the 1-based JSON line (decompressed) of
           the event that carried the line's first byte
  src_end  the same for the last byte; empty when equal to src
  dir      rx machine to medewi, tx medewi to machine, note medewi's annotation
  event    report, frame, cmd, reply, banner, notice, note, fragment, partial,
           redacted; a piece of a glued line is marked (text "+", jsonl glued)
  run      number of the run whose window (run +- --margin) holds the line
  run_t    seconds since that run's first sample, negative in the margin before
  pump     report byte 2: * leva! drives the pump, - not, ? standby
  xml      the session's vendor XML name
Report values are parsed (XML factor applied, --raw-values for the raw
text); masked is ? in text, null in jsonl, empty in csv.`,
		examples: []string{
			"  levalog events --event notice captures/warmup-ready            # one event kind: the notices",
			"  levalog events --event notice --match ready                    # the [READY] notices",
			"  levalog events --event report --fields pressure_sp             # only the reports",
			"  levalog events --run 2 --event notice --match next             # the skips ([NEXT]) of shot 2",
			"  levalog events --run 2 --every 0.5s --fields pressure,pressure_sp  # the curve of shot 2, twice a second",
			"  levalog events --run 2 --margin 5s --event report --fields pressure  # the reports 5 s around shot 2",
			"  levalog events --run-at '2026-11-10 10:00:10 UTC' --every 0.5s --fields pressure  # the curve of the shot at 10:00:10",
			"  levalog events --run 2 --every 0.5s --fields pressure --no-header  # the same, rows only, no # lines",
			"  levalog events --run 2 --every 0.5s --fields run_t,pressure --no-header  # the same: seconds into the shot and pressure, nothing else",
			"  levalog events --run 2 --format csv --fields pressure | awk -F, 'NR>1 && $6>=8.5{print $5; exit}'  # time to 8.5 bar",
		},
	},
	{
		name: "summary",
		text: `usage: levalog summary [--format F] [FILE|DIR ...]

summary prints what each source holds: firmware (in this file), XML (in
this file, or in effect when carried over), events, modes, READY, runs,
masked fields and gaps. On raw logs (no capture in the input) it first
prints a sessions: block: one line per raw-log session overlapping the
window, with its start (local, with zone;
"starts before" when its first file is not in the input), its first file,
firmware, XML and the part of the window it covers. jsonl carries the
same as a "sessions" array on every record (start and first_file null
when the first file is not in the input; times UTC); csv has no sessions.
summary reads only the files of the window; extract reads back to the
session's first file, so it can know a firmware that summary shows as
unknown.`,
		examples: []string{
			"  levalog summary captures/                                      # each capture",
		},
	},
	{
		name:    "extract",
		touches: "writes the capture in --out (nothing on the machine)",
		rawOnly: true,
		text: `usage: levalog extract (-s T [-u T] | -u T | --run N | --run-at TIME) [--margin SPAN] --out DIR|-
       [--scenario NAME] [--notes TEXT] [--split-sessions] [FILE|DIR ...]

extract reads raw logs only and keeps every event in the window verbatim
(the first and last rx bytes cut to whole lines, t rebased to 0, the
session's xml note first); one bound is enough, the other end stays open.
With --run N the window is that run's, as events --run N --margin SPAN
prints it; --run-at TIME picks the run by its time as events --run-at does.
--margin widens the -s/-u window, or the run window, on both
sides. The window must lie in one raw-log session: at a reconnect or
restart it exits 1 naming every boundary and the -s/-u of each part
(tagged "# no events" or "# overlapping sessions"), or with
--split-sessions writes one capture per part into DIR/01, DIR/02, ... (a
part without events is skipped; at most 99 parts; notes name the
directory and the window part, as in "01 (window part 2): ..."). For the
firmware banner it reads back to the session's first file in the
directory, and on past the window while the session has shown none (a
stream was on since connect). --out DIR must not exist or be empty; the
manifest gets machine_addr machine.example:23, the XML's sha256 when --xml
names it, and the provenance in its notes. Each capture written prints as
its log.jsonl with its event counts (reports, frames, notes, commands,
other rx; they sum to the total) and its manifest.json. --out - prints the
lines log.jsonl would hold, and no manifest: JSON objects whose data is
base64 (the fixture format); decode with jq -r '.data | @base64d', or read
them back from stdin: extract ... --out - | levalog events --event frame -`,
		examples: []string{
			"  levalog extract -s 09:00 -u 09:05 --margin 30s --out backflush --scenario backflush  # a fixture, 30 s wider",
			"  levalog extract -s today --run 3 --margin 10s --out - | levalog events --event frame -  # its LCD frames",
		},
	},
}

// bareExamples are levalog --help's examples; each subcommand's own are
// on its page.
var bareExamples = []string{
	"  levalog summary captures/                      # what each capture holds",
	"  levalog runs -s today                          # today's shots, flushes and draws",
	"  levalog events --run 2 --every 0.5s --fields run_t,pressure  # the curve of shot 2",
}

// usage prints levalog --help: the synopsis and the subcommands, what
// levalog touches, the shared rules and a few examples. Each subcommand's
// part is on its own page (SUBCOMMAND --help).
func usage(w io.Writer) {
	_, _ = io.WriteString(w, helpHead+"\n\n"+helpTouches+"\n\n"+helpShared+"\n\nExamples:\n"+strings.Join(bareExamples, "\n")+"\n")
}

// subUsage prints the help of subcommand name: its part, its examples,
// its flags and a pointer to levalog --help.
func subUsage(w io.Writer, name string, fs *pflag.FlagSet) {
	for _, h := range subHelps {
		if h.name != name {
			continue
		}
		_, _ = fmt.Fprintf(w, "%s\n\nExamples:\n%s\n\n%s flags:\n", h.text, strings.Join(h.examples, "\n"), name)
		fs.PrintDefaults()
		_, _ = fmt.Fprintf(w, "\n%s\n\n%s\n", h.touchesLine(), h.pointer())
		return
	}
}
