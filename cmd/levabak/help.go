package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/pflag"
)

// helpHead opens levabak --help: the synopsis and the subcommands.
const helpHead = `usage: levabak [--firmware V] SUBCOMMAND [OPTIONS] BACKUP ...

levabak reads leva! settings backups offline: the MCu dump (the settings
menu tree, *.mcu.txt) and the MCm dump (the firmware image with the EEPROM,
*.mcm.hex) that "medewictl settings backup --out DIR" writes. write makes a new
MCm file from one, with edited entries. It never talks to the machine.

  check   is the backup whole? problems with line numbers; exit 1 if any
  show    the settings as PATH and VALUE; --eeprom: the known EEPROM entries
  diff    A B: changed settings, then changed EEPROM bytes
  layout  the known EEPROM entries: offset, type, scale, name, confidence
  write   a new MCm file from a backup's EEPROM image; --set edits entries;
          --check: the same refusals and rows, no file

To send an image to the machine, see levarestore --help.

levabak SUBCOMMAND --help prints what that subcommand does, its columns,
its flags and its examples.`

// helpShared is what every subcommand shares.
const helpShared = `BACKUP, for all subcommands, is a *.mcu.txt or *.mcm.hex file, or a
directory (read through its subdirectories). A file's kind comes from its
content (an MCm line starts with ":"), not only its name. Files pair into
one backup: the same name stem TIMESTAMP_FIRMWARE[_NOTE] (TIMESTAMP like
2026-11-10T094200Z, UTC), or for older backups an MCu file and the MCm
file up to 5 minutes after it (same firmware). Files named as arguments
pair the same way ("x.mcu.txt x.mcm.hex" is one backup); a file named
alone takes its other half from next to it; an unpaired file is a backup
of one kind (a warning on stderr). A directory's backups come in the
order of the times in their file names (undated ones last), so "diff DIR"
takes the older as A. Every row carries src (the MCu file's path, else
the MCm file's) and _NOTE as note. Text and stderr shorten src: relative
to the current directory, or the file name alone where that would start
with ".."; jsonl and csv keep the full path.

--format (after the subcommand) is text (default: aligned columns with a
header), jsonl or csv (the same keys; in jsonl numbers are JSON numbers
and an empty cell is null); show also takes apply. Text prints an empty
cell as "·" (a real value can be "-") and, with no rows, no header at
all: use jsonl or csv for exact values. Offsets print as 0x0173. Output
is UTF-8 (the dumps are Latin-1).

Firmware comes from the file name; --firmware V, given BEFORE the
subcommand, overrides it for every backup. The EEPROM layout is known per
firmware (see layout); for a firmware without one, a subcommand that
needs it warns once on stderr and says what it could not do.

Sensitive data: output is NOT redacted; a dump may hold the license key.
Keep dumps and output out of the repo and out of pasted text.

Warnings and errors go to stderr as "levabak: ..." lines; check's
problems are rows on stdout. Exit codes: 0 ok (diff also when the
backups differ), 1 read error (also check finding a problem, write
refusing an edit or a file), 2 usage error (also diff with nothing to
compare).`

// helpNewest is on the pages of the subcommands that take --newest.
const helpNewest = `check, show, write and diff take --newest: of all the backups the
BACKUPs resolve to, only the newest complete one (an MCu and an MCm
file) is used, so "show --newest DIR" reads the last backup of DIR with
no ls (diff: the two newest, the older as A; the same files reached
twice count once).
"Newest" is the time in the file names, not the modification time, so
a copy or a touch cannot change it; of equal times the one later in
BACKUP order (in a directory: by name). Files without a time in their
name and backups of one kind are never picked, which leaves an edited
image out. stderr names the pick: levabak: newest backup: PATH (diff:
newest backups: a PATH, b PATH). Too few complete backups (none; for
diff fewer than two) is an error (exit 1).
Without --newest a directory means every backup in it.`

// helpPath is on the pages of the subcommands that take --path.
const helpPath = `show and diff take --path PREFIX: keep only rows whose path (diff: setting
key) starts with PREFIX, a plain case-sensitive string prefix. A trailing
"/" selects a whole menu: --path 'PID 1/'. With --eeprom (and in diff's
eeprom rows) the path is the one of the entry's layout MCuPath; unknown
byte runs have none and are dropped. If nothing matches, stdout stays
empty and stderr says: levabak: no rows match --path "PREFIX".`

// subHelp is one subcommand's part of the help.
type subHelp struct {
	name     string
	text     string
	examples []string
	touches  string // the Touches: line; empty: reads files only
	newest   bool   // takes --newest: its page has helpNewest
	path     bool   // takes --path: its page has helpPath
	more     string // a paragraph after the text: rules from the shared part that are this subcommand's
}

// touchesLine is h's Touches: line (docs/cli-conventions.md).
func (h subHelp) touchesLine() string {
	if h.touches == "" {
		return "Touches: nothing: reads files only"
	}
	return "Touches: " + h.touches
}

// helpTouches is what levabak touches (docs/cli-conventions.md).
const helpTouches = "Touches: nothing on the machine: levabak reads backup files; write makes\na new MCm file."

// pointer is the line ending each SUBCOMMAND --help: the shared rules.
const pointer = `BACKUP forms and pairing, --format, --firmware (before the
subcommand), the sensitive-data note and exit codes: levabak --help`

var subHelps = []subHelp{
	{
		name:   "check",
		more:   "Without a known EEPROM layout for the firmware, check does not check the\nsettings against the EEPROM.",
		newest: true,
		text: `usage: levabak [--firmware V] check [--format F] [--newest] BACKUP ...

check asks of each backup: is it whole? It prints one row per problem:
src, note, line, kind, problem. kind is mcu (a line breaking the menu
rules: wrong width, missing Cancel, ...), mcm (a bad checksum, a gap, a
missing or misplaced end record) or pair (an MCu value that disagrees
with the same value in the EEPROM, checked when the firmware's layout is
known). line is the line in the file, empty for a whole-file problem.
src is the file the problem is in: the MCm file for kind mcm, the MCu
file for mcu and pair.

After a backup's problem rows come its damaged regions, one row each
(kind mcu, line = the region's first line): "damaged region: lines F-T,
starting in section S; lines may be lost here and the settings in it may
sit under wrong paths". A lost stretch of lines can leave later settings
under the wrong parent, so show flags such settings damaged and diff
does not trust their paths. Region rows are not counted as problems.

In text format each backup also gets a verdict line at the end. It says
what was checked:
  SRC: ok                         both files, and the one against the other
  SRC: settings ok; EEPROM not checked: no MCm file
  SRC: EEPROM ok; settings not checked: no MCu file
  SRC: settings ok, EEPROM ok; not checked against each other: no layout
       for firmware V
  SRC: damaged, N problems        plus ", M damaged regions (lines F-T,
       ...)" when there are regions, and "; ... not checked: ..." as above
Only "SRC: ok" means the whole backup was checked. Exit 1 if any backup
has a problem, else 0. With --format jsonl or csv there are no verdict
lines; warnings on stderr say what was not checked.

A backup with an MCm file and a known layout also gets a warning on stderr
for each EEPROM entry whose value lies outside the range the menu offers
("Profiles/Limit: 3.0 g is outside 0.2–1.0 g (menu, 2026-12-07)"). It
does not change the exit code; write refuses such values.

"ok" does not mean that the settings checksum in the EEPROM is right.
check does not test it: the layout knows which byte holds it and which
bytes it is known to cover, but not the whole formula. The tools update
that byte when they edit an image, and cannot prove it right. (The "bad
checksum" of kind mcm is the checksum of one Intel HEX line, not this
one.)`,
		examples: []string{
			"  levabak check private/backups/morning/                   # every backup in that directory",
			"  levabak check DIR   # a damaged one ends: x.mcu.txt: damaged, 2 problems, 1 damaged region (lines 5-6)",
			"  levabak check --format jsonl x.mcu.txt | jq -r .problem  # just the problem texts",
		},
	},
	{
		name:   "show",
		more:   "Over many backups, show is the long-term view of a setting. Without a\nknown EEPROM layout for the firmware, show --eeprom shows no entries.",
		newest: true,
		path:   true,
		text: `usage: levabak [--firmware V] show [--format F] [--newest] [--path PREFIX]
             [--hide-unset] [--fields LIST] [--eeprom] BACKUP ...

show lists the settings of each backup's MCu: one row per setting with
src, note, line, path, label, value, number, unit, flag, raw. path is the
menu labels joined with "/" (a label that repeats among siblings gets #2,
#3); label and value are a best-effort split of the 15-character cell,
raw is the cell itself, so a bad split never loses data. number and unit
split the value ("88.0°" is 88.0 and "°"; a JSON number in jsonl); both
are empty when the value is not a plain number ("1:30"). flag is
"damaged" for a setting in a damaged region (see check), "out-of-range"
for one whose value in the backup's EEPROM image lies outside the range
the menu offers (see check; needs the MCm file), else empty.
Text omits number and unit, and flag when no printed row has one. For a
backup with damaged regions show warns on stderr once. When the MCu shows
PID 1/Setpoint without a number ("°"), show says once on stderr that the
menu hides it while the profile in use has its own PID 1 setpoint, and
the stored value (from the MCm file, if the backup has it); the rows stay
as they are. Menus (cells ending in "...") are not listed.

--path PREFIX keeps only the settings whose path starts with PREFIX; end
it with "/" for a whole menu (--path 'PID 1/'). Over many backups, show
is the long-term view of one setting.

--hide-unset leaves out the settings that are not set: those whose value
is "-" (with its unit, "-°"). A profile has nine points per segment and
most are not set, so --path 'Profiles/' with --hide-unset lists the ones
in use. With --eeprom it leaves out the entries that read as not set.
Menus are not listed anyway, so no heading is left standing alone.

--fields LIST keeps only the named columns, comma-separated, in the
order given, in every format ("path,value": the settings and nothing
else). Without it the columns are the ones above, as always. Naming a
column prints it also when text would leave it out (number, unit, flag).
With --eeprom the names are that listing's columns. An unknown name is a
usage error that lists the columns there are.

The settings come from the MCu file and --eeprom reads the MCm file:
give a backup that has the file needed (a file alone is paired with
its other half next to it). A backup without it gets a warning; if no
backup has it, show exits 2.

With --eeprom it lists the known EEPROM entries of each backup's MCm
instead: src, note, offset, type (u8, u16, u24), raw (the integer), value
(raw times the entry's scale), name, confidence (confirmed, likely,
guess), flag ("out-of-range" as above, else empty; text omits the column
when no row has one). Entries that lie past the end of the image are
skipped. The counters and the current setpoints sit in a state block that
the firmware moves: its entries are read where the block is in that image
(so their offsets differ between backups) and are left out when the
image holds no such block. The flow test and the pressure test each
store a curve: one row per phase angle, the angle in name ("flow test
at 5° (ml/min)", "pressure test at 120° (bar)"). A curve is listed
only when its flag byte says the test ran. There
--path selects by the entry's MCu path (entries without one are dropped).

--format apply (show only) prints, for exactly one backup, the settings
its EEPROM image holds that an apply can set: one JSON object, one
"PATH": "VALUE" per line, the form medewictl settings apply --json takes
(medewictl settings show prints the same from the machine). Listed are the
entries with an MCu path, not a guess, with a byte in the region the
checksum covers, in the menu's order (from the MCu file; without one,
in the image's order). Each value is written so that applying the
unedited file changes nothing: every line comes back "already set".
The values are in the menu's forms: a time with its tenths
("00m:02.5s"), a word where the layout knows it ("End": "SUSTAIN"),
"on" or "off" for a switch, "-" where the menu shows 0 as "-", else the
number; a value already outside its range stays as it is. A path two
entries share (a profile's Track: flow and time) is listed once, with
the entry an apply sets (the flow). Profile names are not listed (no
apply sets text). An entry whose bytes no value gives back (a switch at
another value than 0 or 1, say) is left out, with a line on stderr.
--path narrows the object to a menu (--path 'Profiles/'), --hide-unset
leaves out the "-" values; leaving a path out of the file leaves that
setting as it is. --fields and --eeprom are usage errors with it, and
so is more than one backup. A backup without an MCm file, a damaged MCm
dump or a firmware without a layout is an error (exit 1), as for write.`,
		examples: []string{
			"  levabak show x.mcu.txt                                  # the settings of one backup",
			"  levabak show --path 'PID 1/' --format csv BACKUP > pid1.csv  # one menu, as a spreadsheet",
			"  levabak show --hide-unset --path 'Profiles/' x.mcu.txt   # only the points that are set",
			"  levabak show --fields path,value x.mcu.txt              # without src and note",
			"  levabak show --newest --hide-unset --path 'Profiles/' DIR  # the newest backup of DIR",
			"  levabak show --eeprom --format csv private/backups/ | grep 0x0173  # Kc over time",
			"  levabak show --newest --format apply DIR > settings.json  # edit, then medewictl settings apply --json",
		},
	},
	{
		name:   "diff",
		newest: true,
		more:   "A file named alone takes its other half from next to it, so \"diff\na.mcu.txt b.mcu.txt\" compares the EEPROM too when a.mcm.hex and b.mcm.hex\nare there, and says so in one line on stderr; use diff --section setting\nfor the settings alone. Without a known EEPROM layout for the firmware,\ndiff shows changed EEPROM bytes raw.",
		path:   true,
		text: `usage: levabak [--firmware V] diff [--format F] [--path PREFIX]
             [--section S] [--limit N] A B
       levabak [--firmware V] diff --newest [OPTIONS] BACKUP ...

diff compares exactly two backups (after resolution: two files, two pairs,
or a directory holding two; anything else is a usage error that lists what
it found; with more than two, of them at least two complete, it offers
--newest), or with --newest the two newest of BACKUPs. Rows: section, key,
a, b, note. Section setting: first one row per menu section that has
settings on one side only (key "Label/", a or b "N settings", note
"section only in A" or "section only in B", plus " (damaged)" when either
backup is damaged; its paths are not listed; top-level leaves like Cancel
are no sections), then the changed settings, key is the path, a and b the
values (empty: absent on that side). --path PREFIX keeps only rows whose
key starts with PREFIX ("PID 1/" for one menu), a section row when either
path starts with the other, and eeprom rows of entries whose MCu path
starts with it. Section eeprom: the changed bytes, key is the offset;
known entries first, with the layout's name in note and the decoded
values, then the unknown changed bytes as runs of hex. The state block
(counters, current setpoints) is compared by meaning: if it sits at
different places in A and B, the first eeprom row says so (note "state
block moved", a and b its offsets), and the block's rows have B's offset
as key and "at 0x.... in A" in note. A test curve is compared point by
point when the test ran on either side; a side where it never ran is
empty, with "no test data in A" (or B) in note. A setting whose value
changes between a phase angle ("85°") and a flow rate ("3.6ML/S") has
"display format changed" in note: after a flow test the firmware shows
pump power as a flow rate; the stored value is not compared. A setting in
a damaged region of a damaged backup (see check) is marked damaged in note
instead of being reported as added or removed; with any damage a path on
one side only is "damaged; only in A" or "damaged; only in B". Damaged
input still diffs, with a warning. A blank PID 1/Setpoint ("°") in either
backup's MCu gets the note show gives (on stderr, once per backup); its
row stays, since the shown value did change, and its note says which side
hides it and what that side stores ("b hides it; stored 91.0°:
unchanged").

A summary line says per section what was compared, after the rows in
text and on stderr in jsonl and csv:
  settings: 3 rows differ; EEPROM: no differences
  settings: no differences; EEPROM: not compared: b has no MCm file
"no differences" is said only of a section that was compared. A section
is compared when both backups have its file (setting: the MCu file,
eeprom: the MCm file). If no section can be compared (one backup has
only an MCu file, the other only an MCm file), diff says "nothing to
compare" and exits 2.

--section setting or --section eeprom keeps only that section's rows
(in every format). Text prints at most --limit rows (default 50; 0: all)
and then says how many it left out; jsonl and csv always print every
row, and --limit with them is a usage error. In text a long run of
changed bytes is cut after 32 hex digits, with its length: "0a1b…
(1024 bytes)"; jsonl and csv print it whole.

If the two backups' firmware differs (file names), diff warns and
uses A's for the layout; --firmware (before the subcommand) chooses the
layout and also silences that warning. Both that warning and the one
about a missing layout come only when EEPROM bytes changed. Exit 0
whether or not the backups differ.`,
		examples: []string{
			"  levabak diff \"$D\"/*_pre-x.* \"$D\"/*_post-x.*   # two pairs, A = pre",
			"  levabak diff --newest DIR   # what changed since the backup before",
			"  levabak diff --format jsonl a.mcu.txt b.mcu.txt | jq -r '.key'     # changed keys",
		},
	},
	{
		name: "layout",
		text: `usage: levabak [--firmware V] layout [--format F] [BACKUP ...]

layout lists the known EEPROM entries: firmware, offset, type, scale (the
factor from raw to value), name, confidence, evidence (why we believe
it), range (the values the menu offers, where known: "0.2–1.0 g", or
named values "0 STOP, 1 SUSTAIN") and range_source ("menu, DATE": the
lowest and highest value the encoder offered; or a manual page). write
refuses a value that would change the entry to one outside the range.
Without BACKUP it lists the layout
for --firmware, default 3.2. With BACKUPs it lists the layout of each
distinct firmware among them. A firmware without a layout is an error
(exit 1). These entries are what
show --eeprom reads and diff names. The entries of the state block come
first; the block moves, so their offset counts from its start
("state+0x06"). The points of the test curves come last.`,
		examples: []string{
			"  levabak layout                                          # the entries for firmware 3.2",
			"  levabak --firmware 3.2 layout --format csv > layout.csv",
		},
	},
	{
		name:    "write",
		newest:  true,
		touches: "writes the MCm file --out names, none with --check (nothing on\n         the machine)",
		text: `usage: levabak [--firmware V] write (--out FILE | --check)
             [--newest] [--set PATH=VALUE ...] [--allow-out-of-range]
             [--standard-eof] [--force] [--format F] BACKUP

write takes the EEPROM image of exactly one backup (its MCm file) and
writes it as a new MCm file to --out FILE. It writes that file and
nothing else: no byte goes to the machine, and putting an image on the
machine is not levabak's job. Without --set the new file equals the
source byte for byte (16-byte records, LF line ends, the firmware's end
record ":00000001F"); --standard-eof ends it with the Intel HEX end
record ":00000001FF" instead.

--set PATH=VALUE (repeatable) sets the EEPROM entry that belongs to an
MCu path, as show --eeprom --path PATH lists it, and fixes the settings
checksum (it XORs the change into the checksum byte). VALUE is a number
in the entry's unit; a unit after it is ignored ("3.3b"), and "-" means
not set where the entry knows that, also with its unit ("-°"): the
profile points, and 0 where the menu shows 0 as "-" (a profile's PID 1,
PID 2, Resize PI, Resize S, Track, Cue, PI Wait and PI Repeat; PID 1/SP
User 1-3; Profiles/Flood/Pressure; Warm-Up/Vent/Duration). A word
stands for its number, in any case, where the layout knows it: a
profile's End (STOP, SUSTAIN, FULL POWER), Warm-Up/Signal (BUZZER, LED,
BUZZ+LED), and "on" (1) and "off" (0) for the switches Profiles/Execute
PI, Profiles/Execute shot, Profiles/Drop ends PI and PID 1/Ramp&Soak/
Warm-Up/Enabled (the MCu shows them as "/" and "-"; "/" is no value).
Some entries have a text form of their own (show --eeprom's type
column): mmss16 a time, "03m:30s", "3:30", with tenths "00m:02.5s", or
seconds "2.5s"; angle8 a pump power as a phase
angle, "88" or "88°" (a flow rate is refused); target16 a Ramp & Soak
target, "PID", "-", an output "40%" or a setpoint "105.0°". The result differs
from the source only in the entries' bytes and the checksum byte; write
prints these changes like diff does (section, key, a, b, note), with
the values of the entries set in the menu's forms, as the plan of
medewictl settings apply shows them: "-", a word with its number ("SUSTAIN
(1)"), on or off, else the number, without a unit.

write refuses (exit 1, no file written): a path without an EEPROM
entry, an entry of confidence guess, a value that is no multiple of the
entry's scale, is negative or does not fit, a value that would change
the entry to one outside the range the menu offers (layout's range
column), a change to a byte outside
the region the checksum is known to cover (the state block with the
current setpoints lies outside), a table left in another order than
the firmware keeps it (warm-up flushes, Ramp & Soak points: the active
ones first, sorted by time), a damaged MCm dump, and an existing
--out file unless --force. A range is checked only where the layout
knows one; nothing else checks that a value makes sense to the firmware
(a profile point with a time but no pressure): compare with show
--eeprom of a backup where the menu set such a value.

--allow-out-of-range takes a value outside the range: how the firmware
treats it is not known. Each such value gets a warning on stderr and
"OUT OF RANGE" with the range in its row's note. It lifts the range
check only; every other refusal stays. A value already outside its
range in the source is no refusal, whether it is not set or set to the
value it holds (no change).

--check does everything write does (the same edits, refusals, change
rows and exit codes) and writes no file, not even a temporary one. It is
the offline check of the plan for medewictl settings apply: the --set paths and
values the plan will take, against a backup. --check with --out is a
usage error (exit 2); without --check, --out is required.

The image holds everything the source holds, the license key included:
keep FILE out of the repo. It is created with mode 0600. Name it like a
backup (TIMESTAMP_FIRMWARE_NOTE.mcm.hex) and check, show --eeprom and
diff read it.`,
		examples: []string{
			"  levabak write --check --set 'Eco/Eco=50' x.mcm.hex       # check a plan for medewictl settings apply; no file",
			"  levabak write --check --newest --set 'Eco/Eco=50' DIR    # the same against DIR's newest backup",
			"  levabak write --out copy.mcm.hex x.mcm.hex               # the same image again",
			"  levabak write --out \"$D\"/2026-11-10T094200Z_3.2_edit.mcm.hex --set 'Eco/Eco=50' \"$D\"/2026-11-10T094200Z_3.2.mcm.hex",
		},
	},
}

// bareExamples are levabak --help's examples; each subcommand's own are
// on its page.
var bareExamples = []string{
	"  levabak check private/backups/           # is every backup whole?",
	"  levabak show --newest --path 'PID 1/' DIR  # one menu, newest backup",
	"  levabak diff \"$D\"/*_pre-x.* \"$D\"/*_post-x.*  # what changed",
}

// usage prints levabak --help: the synopsis and the subcommands, what
// levabak touches, the rules all of them share and a few examples. Each
// subcommand's part is on its own page (SUBCOMMAND --help).
func usage(w io.Writer) {
	_, _ = io.WriteString(w, helpHead+"\n\n"+helpTouches+"\n\n"+helpShared+"\n\nExamples:\n"+strings.Join(bareExamples, "\n")+"\n")
}

// subUsage prints the help of subcommand name: its part, its examples, its
// flags and a pointer to levabak --help.
func subUsage(w io.Writer, name string, fs *pflag.FlagSet) {
	for _, h := range subHelps {
		if h.name != name {
			continue
		}
		text := h.text
		if h.more != "" {
			text += "\n\n" + h.more
		}
		if h.newest {
			text += "\n\n" + helpNewest
		}
		if h.path {
			text += "\n\n" + helpPath
		}
		_, _ = fmt.Fprintf(w, "%s\n\nExamples:\n%s\n\n%s flags:\n", text, strings.Join(h.examples, "\n"), name)
		fs.PrintDefaults()
		_, _ = fmt.Fprintf(w, "\n%s\n\n%s\n", h.touchesLine(), pointer)
		return
	}
}
