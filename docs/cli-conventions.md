# CLI conventions

Rules for every medewi command (`levacap`, `levasim`, `levalog`,
`levabak`, `levarestore`, `medewid`, `medewictl`) and for any command added later. They keep the
tools predictable for the operator on brewhost and for scripts.
The shared pieces (`prog: ` messages, flag parsing with its exit codes,
defaults from the environment) live in `internal/cli`; a new command
uses them.

## Options

- GNU style via [`spf13/pflag`](https://github.com/spf13/pflag): long
  options are `--name`, values follow as `--name VALUE` or `--name=VALUE`.
  A single-dash long option (`-name`) is an error, not an alias.
- Short aliases only by intent, where a well-known tool sets the
  precedent. Today that is `-s`/`-u` for `--since`/`--until`. Do not add
  one just to save typing.
- Use the `=` form for a value that starts with a dash in scripts and
  docs (`--since=-5min`), so a reader never wonders whether it is a flag.
- Subcommands: global options come before the subcommand
  (`levalog --xml F events …`, `medewictl --url U status`); the global
  flag set stops at the first non-option (`SetInterspersed(false)`).

## Time ranges

Commands that select a time window take `--since`/`-s` and
`--until`/`-u`, as `journalctl` does, so the same window can be pasted
into both:

```sh
sudo levalog events -s '10:40' -u '10:45'
journalctl -u medewid -S '10:40' -U '10:45'
```

`--since` is inclusive, `--until` exclusive.

## Times and durations

Every time or duration we accept is valid in `systemd.time(7)` with the
same meaning; anything else is rejected, never guessed. The shared parser
is the `systime` package; use it instead of `time.ParseDuration` or a
hand-written format. The supported subset:

- **Spans:** groups of `NUMBER[.FRACTION] UNIT`, adjacent or separated by
  spaces (`1h30min`, `1h 30min`, `2.5s`). A lone number means seconds.
  Units: `us`/`usec`/`µs`, `ms`/`msec`, `s`/`sec`/`second(s)`,
  `m`/`min`/`minute(s)`, `h`/`hr`/`hour(s)`, `d`/`day(s)`, `w`/`week(s)`.
  Months and years (`M`, `y`) and negative spans are rejected.
- **Timestamps:** `YYYY-MM-DD HH:MM:SS`, `YYYY-MM-DD HH:MM`,
  `YYYY-MM-DD`, `HH:MM:SS` and `HH:MM` (today), `now`, `today`,
  `yesterday`, `tomorrow`, and relative `+SPAN`, `-SPAN` or `SPAN ago`.
  Wall-clock times are local time unless followed by ` UTC`, as in
  journalctl.

Examples: `medewictl machine release --until +1h30min`,
`levalog events --since=-10min`, `levalog events -s '2026-11-10 10:40 UTC'`.

## Output format

A command that prints data takes `--format`. `text` is the default: it
is for people, and its layout may be improved. The other formats are for
scripts and are the stable interface: field names and the shape of a
document change only like a flag does, with a note in the commit.

| Tool | What it prints | Formats |
| --- | --- | --- |
| `levabak`, `levalog` | row streams (events, runs, settings) | `text`, `jsonl`, `csv`; `levabak show` also `apply` |
| `medewictl` | records of medewid's API | `text`, `json` |

`medewictl --format json` prints **one JSON document** per call: an
object for one record, an array for a list (`[]` when empty, never
`null`). It uses the daemon's own field names; where a command combines
several API calls, its help says what the object holds. The document is
indented by two spaces, as `medewictl export` writes it: it reads well in
a terminal and `jq` does not mind. A command that has nothing to print as
a record (`machine power|mark|release|reclaim`, `brew note`, `settings backup`,
the confirm forms of `settings apply`) takes no `--format`.

`medewictl settings show` prints a document of its own and takes no
`--format`: the file `settings apply --json` takes, one flat object of strings
in the menu's order, indented by two spaces, as `levabak show --format
apply` writes it from a backup.

Rules for every tool and format:

- Data goes to stdout only. Notes, warnings and progress go to stderr, in
  every format (`medewictl settings apply --dry-run --format json` prints the plan
  on stdout and the backup line on stderr).
- An unknown format is a usage error: exit 2, nothing on stdout.
- A failed command prints no partial document: stdout stays empty and the
  error goes to stderr as text with exit 1, in every format.
- Field names do not change; a field may be added.

## New ids

A command that creates a record (`roaster add`, `coffee add`, `drink add`,
`batch open`, `recipe add`) prints the record on stdout. With
`--format json` that is the record as the daemon stores it, so a script
reads its `id` field. `settings apply --dry-run --format json` prints the plan, and
its `id` is the plan's id. `recipe set` makes a version, not a record with
an id: its document is the new version, with `seq` its number.

```sh
ID=$(medewictl batch open 1 --format json | jq .id)
PLAN=$(medewictl settings apply --dry-run --format json --set 'Eco/Eco=50' | jq -r .id)
```

Without `jq`, the text form keeps working: the **first `#N` on the first
line is the new id** (a word may come before it: `recipe add` starts with
the mark column, `open     #4  …`), and `settings apply --dry-run` prints
`plan ID (firmware …` first. Warnings go to stderr, so they never come
first.

```sh
ID=$(medewictl batch open 1 | sed -n '1s/^[^#]*#\([0-9]*\).*/\1/p')
PLAN=$(medewictl settings apply --dry-run --set 'Eco/Eco=50' | sed -n '1s/^plan \([^ ]*\) .*/\1/p')
```

## Help pages

`medewictl` is the model; the other commands follow it in their own shape
(see the end of this section). The help has three levels, and all three come from one
command table in `cmd/medewictl`, so they cannot drift apart.

- **The bare page** (`medewictl --help`) lists the groups only, one line
  each, in four sections: Overview, Inventory (in the order you set it
  up), Brewing and Machine. Then the exit codes and the connection
  options. It lists no commands.
- **A group page** (`medewictl GROUP --help`) says what the group is for,
  then Workflow (the steps and the rules a person needs), Commands (usage
  line and one line each), Examples (full command lines, copy-pasteable)
  and Output (what `--format json` gives for the group).
- **A command page** (`medewictl GROUP CMD --help`) has a summary, the
  usage line, Notes (the rules of this command), the options, a
  `Touches:` line and Examples. `Touches:` says what the command changes:
  `nothing`, `the store`, `reads the machine`, `power toggle`, `the raw
  traffic log`, `release: ...` or `restore: ...` (the controller resets).
- A removed name does not vanish silently: it prints
  `medewictl: NAME moved to: NEW` on stderr and exits 2 (`brews` moved
  to `brew list`, `apply` to `settings apply`, and so on).
- Tab completion (`medewictl completion bash|zsh`) is generated from the
  same table. The Nix package installs it.
- Every time value in an example is checked by a test: it walks the
  examples and parses each `--since` and `--until` value with
  `systime`, so a help page cannot show a time the command refuses.

The other commands follow the same rules, each in its own shape:

- Every page has a `Touches:` line. `levalog` and `levabak` touch
  nothing on the machine: they read files (`levalog extract` writes a
  capture, `levabak write` an MCm file). `levacap` names it per
  subcommand: `reads the machine`, and whether it toggles the report
  stream or the LCD mirror (global machine state). `levarestore` puts
  `Touches: restore: ...` right after its usage lines.
- `levacap SUBCOMMAND --help` has the usage line, a summary, notes, the
  flags, `Touches:`, examples, and the rule of one client with the
  exit codes and environment variables. Its bare page lists each
  subcommand's summary and what it touches.
- `levalog --help` and `levabak --help` are short: the subcommands one
  line each, `Touches:`, the rules every subcommand shares (input, the
  time forms, formats, the XML or the firmware, exit codes and
  environment variables) and up to three examples. `SUBCOMMAND --help`
  has the rest: that subcommand's part (with the rules only some
  subcommands share, such as levabak's `--newest` and `--path`), its
  examples, its flags, its `Touches:` line and, last, a pointer naming
  the shared rules in the bare page.
- A page never shows the value of an environment variable (it may be a
  private host name), only its name: `(env NAME)` in the flag's text, and
  an `Environment:` line where a page sums them up.

## Environment variables

Environment variables are defaults; a flag always wins. The help text of
each flag names its variable (`(env MEDEWID_RAW_DIR)`), and the usage text
lists the fallbacks. Instance settings that differ per machine (addresses,
paths to secrets) come from the environment or the NixOS module, never
from committed files.

## Exit codes

| Code | Meaning |
| --- | --- |
| 0 | success (also `--help`) |
| 1 | runtime or read error: a file, the network or the machine failed |
| 2 | usage error: unknown flag, bad value, wrong combination of arguments |

Usage errors are found before anything is read, so a bad flag gives
exit 2 even when an input file is missing too. One exception:
`levalog events --fields` and `levalog runs --stats` name keys of the
vendor XML. A key that no XML behind `--xml` knows (or, where only
report fields count, one of medewi's own columns) is a usage error up
front. A key that some XML knows but the input's reports lack is still
exit 2, but only after the input has been read.

Errors go to stderr as `COMMAND: message`, naming the flag in its `--name`
spelling. A missing optional input degrades with one warning instead of
failing (e.g. `levalog` without the vendor XML prints reports raw).
