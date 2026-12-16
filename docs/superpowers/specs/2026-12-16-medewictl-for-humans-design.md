# medewictl for humans: design

Date: 2026-12-16. Extends issue #122 (cli: help messages for humans).
Status: draft, awaiting approval.

## Intent and the why

`medewictl` grew command by command and now reads like a legacy API, not
a tool. The barista (the one person who uses it, plus agents) cannot tell
from `medewictl` alone what the commands are for, where a command lives,
or in what order the inventory commands are used. Concrete symptoms from
a real session:

- Bare `medewictl` prints one 150-line page with every option of every
  command.
- The cut is uneven: `note` (a note on a brew) is top-level, `brews`
  lists while every other group says `list`, `status` shows daemon
  internals (`spec_ok`, `brew_open`, `ready` vs `machine_ready`) and
  machine data but no overview.
- The inventory workflow is not written anywhere. The real flow: open a
  package (`batch open`), weigh single doses until the dose weight is
  right, only then count the doses (`batch portion`). A Sonnet agent
  guessed `batch portion` first, asked for numbers that do not exist yet,
  and proposed commands in the wrong order.
- A shot ran with coffee #3 before it had a batch or a recipe. Nothing
  said so, and nothing explains how to fix it afterwards
  (`brew move`, and that only shots started at or after the batch was
  portioned count against its doses).
- `brews` lists flushes, which cannot take a recipe or weights.

The goal: someone who knows coffee but not this code base finds the
right command from the help alone, and sees at a glance when the
inventory is not in order.

## Goals

1. Bare `medewictl`: the command groups only, one line each.
2. `medewictl GROUP --help` (and bare `medewictl GROUP`): what the group
   is for, how its commands combine and in which order, the commands one
   line each, one or two examples. `medewictl GROUP CMD --help`: usage
   line, options, what it touches (nothing, the store, the machine:
   read / power toggle / restore), 1-3 examples.
3. Regroup so every command sits where a person looks for it.
4. A short `status` for the first glance; a `check` that lists what is
   not in order, with the fix commands.
5. The inventory workflow written down once and linked from the group
   help and the README.
6. One table drives all help output (bare, group, command pages and the
   "moved" hints), so they cannot drift. No generated docs file: the
   README points at the help pages, which are the single source.

7. Tab completion for bash and zsh: `medewictl completion bash|zsh`
   prints the script. It completes the groups, the subcommands of a
   group and the global options, generated from the same command table.

## Non-goals

- Completing options of a subcommand (`--grams-in`), and ids from the
  daemon (a coffee id, a recipe id). Both are a later slice: options
  live in each command's flag set, not in the table, and ids need a
  daemon connection on every tab press.

- No new data model, no schema change, no daemon API change beyond what
  `status` and `check` need (below).
- No change to levabak, levalog, levarestore, levacap in this project.
  #122 lists them; they come after, using the same standard. The
  standard itself goes into `docs/cli-conventions.md` now.
- No new CLI framework (cobra etc.).
- No change to what any command does to the machine or to the store.

## Anti-goals

- `status` growing into a dashboard. The web panel is the morning view;
  `status` stays at about six lines.
- Aliases that keep the old confusing layout alive.
- Help text that restates option defaults the code decides elsewhere
  (it is generated from one place so it cannot go stale).

## Constraints

- pflag and the existing command code stay (decision: a rewrite for
  cobra would touch about 9,000 lines for the same result).
- Every command follows `docs/cli-conventions.md`: `--long` options,
  exit codes 0/1/2, env vars as defaults.
- Hard rules in CLAUDE.md are untouched; help for `apply` must keep
  saying a confirm restarts the controller and needs the person's yes.
- The panel and `export` use the same JSON from the daemon; JSON field
  names in `/api/status` stay (scripts and the panel use them).
- TDD, conventional commits, one branch and PR (see CLAUDE.md).

## Approaches

Where the guidance about problems lives:

- **A. Short `status` plus a `check` command (picked).** `status` ends
  with `N things need attention: medewictl check`; `check` prints each
  problem with its candidate fixes. Cost: one more command. Gain: status
  never grows; rules can be added; an agent can run it.
- B. Problems inline in `status`, no fix hints. Least code, but breaks
  the "too much information" rule once several problems exist, and the
  fixes would live only in help text.
- C. No new command; group help and README carry the guidance. Nothing
  tells you something is wrong, which is the coffee #3 case.

How help is built (my call, not discussed in depth): keep pflag, add one
command table (group, command, one-line hint, usage line, touches,
examples) from which the bare page, the group pages, the per-command
`--help` and the README/doc listing are produced. Alternative: cobra,
rejected for size.

Old names: removed, not aliased. A removed name exits 2 with
`medewictl: note moved to: brew note` (my call; one user and a few
agents).

## The design

### Command layout

Groups (bare `medewictl` lists these under four headings, commands in
the order you would use them, not alphabetically; headings live in the
command table):

```
medewictl: espresso machine recipes, shots and settings

Overview
  status       the first glance: connection, machine, default recipe, counters
  check        what is not in order, and how to fix it
  export       everything as one JSON document

Inventory (set up in this order)
  roaster      who roasts
  coffee       what you bought
  batch        a package you opened: portioning, doses left

Brewing
  drink        what you make (cappuccino, ...)
  profile      the pressure profiles you use
  recipe       a drink from one batch: temperature, grind, output, profile
  brew         the shots: list, show, curve, notes, weights, move to a recipe

Machine
  machine      status, power, release, read, mark
  settings     show, back up and change the machine's settings
  maintenance  log of backflushes, descales, part changes
```

Moves (old, new):

| old | new |
|---|---|
| `brews` | `brew list` |
| `note ID TEXT`, `note --clear` | `brew note ID TEXT`, `brew note --clear ID` |
| `status` (machine part) | `machine status` |
| `power` | `machine power` |
| `release`, `reclaim` | `machine release`, `machine reclaim` |
| `mark` | `machine mark` (raw log marker) |
| `recipe` (bare = list) | `recipe list` also bare |
| `backup`, `settings`, `apply` | group `settings`: `settings backup`, `settings show` (was `settings`), `settings apply ...` |
| `machine read/show/history` | unchanged |

`recipe`, `profile` and `maintenance` keep their bare form as an alias
for `list`/`last`, as now. `brew list` hides flushes unless `--all`.
`profile import` (#180) and other open issues are not touched.
The old `settings` becomes `settings show`. The old call
`medewictl settings --path X` (a flag right after `settings`) exits 2
with the "moved" hint; `settings` alone prints the group page. The
`apply` mode flags (`--confirm`, `--retry`, `--rollback`, `--status`,
`--close`) stay flags under `settings apply`, with one help page.

### Help pages

Group page layout:

```
medewictl batch: one portioning of a coffee, and the doses left

Workflow
  1. coffee add / coffee list        the coffee exists
  2. batch open COFFEE_ID            you opened a package
  3. recipe add --batch ID ...       a first-guess recipe, on the open batch
     recipe default ID               shots now link to it
     (pull trial shots; weigh the doses on your scale; adjust with
      recipe set ID --grind ...: each change is a new version, and
      every trial shot keeps the version it was pulled with)
  4. batch portion ID --grams-in G --basket TEXT --doses N
                                     you counted the doses; trial shots
                                     before this do not use up doses

Commands
  list      ...one line each
Examples
  ...
Run 'medewictl batch CMD --help' for the options.
```

The `batch` page is where the opened-before-portioned order is written
down. Dialing in is not a special state: a recipe can be added to a batch
that is open but not yet portioned (`AddRecipe` only requires an
unfinished batch), so trial shots link to a recipe, its version and its
batch like any shot, and are recorded against the coffee. The builder
confirms with a test that such a shot is not counted against the doses
and words the page after it. The `brew` page says how to link a shot to a recipe afterwards
(`brew move`) and that a shot counts as a dose only if it started at or
after the portioning. The builder verifies this rule in `store/` and
words the page after the code, not after this document.

Per-command page: summary line, usage line, options with their help
text, "Touches:" line, examples. Exit codes and env vars: one shared
paragraph, printed on the bare page's footer and `--help` of bare
`medewictl`.

### status

```
medewid     connected
machine     hot and ready            (or: heating 71/91 °C | eco | standby | released until 15:00 | not connected)
recipe      #4 Avenir cappuccino (default)   (or: none set)
brews       212 shots, last 08:12 today
inventory   3 coffees, 2 batches open
attention   2 things: medewictl check
```

- `ready` and `machine_ready` collapse to the one "hot and ready" state.
  The builder checks what `ready` adds in `daemon/` and decides which
  flag the line uses; if both mean different things to a human, the
  doc explains both in `machine status` only.
- `spec_ok` false, an open apply or a stale machine read count as
  attention items; `brew_open` is "brewing" in the machine line.
- `status --format json` is a superset: today's fields unchanged plus
  `counts` and `attention`. `machine status --format json` is today's
  output exactly. Scripts keep working either way.
- medewid unreachable: `status` prints `medewid     not reachable: ERR`
  and exits 1, as today (liveness probes keep working); no partial
  overview.
- The counters and the attention count come from the daemon: a new
  endpoint (working name `GET /api/overview`) returns the counts
  (shots, coffees, open batches), the default recipe, and the number of
  problems. `status` makes one request to it plus the existing
  `/api/status`; it does not page through list endpoints.

### machine status

Today's `status` output, human-formatted: power, temp and setpoint,
firmware, LCD, release and apply state, stale read. JSON unchanged.

### check

Prints each problem as a heading and its candidate fixes, likeliest
first, using the real ids. Exit code 0 when nothing found, 1 when
there are problems (script-friendly; 2 stays usage errors).

Scope: `check` looks at open (not finished) batches, coffees that have
no batch at all, and shots of the last 14 days (`--since` changes it);
old history and finished batches never count, so a clean inventory
exits 0. A coffee whose batches are all finished is not a problem (it
is used up); a coffee with no batch ever is. One entry per batch or
coffee: the rules below merge into the entry of their batch, never
repeat a shot. Flushes and open brews are ignored. `check` uses the
a daemon endpoint (working name `GET /api/check`) that returns the
problems as data: kind, the ids involved (batch, coffee, shots, the
batch's only recipe if any) and the reason. The rules run in the daemon,
next to the store; the CLI only renders the fix commands from those ids.
The same data can later feed the panel. `status`'s attention count is
the length of that list, so the two cannot disagree.

Rules in this slice:

1. Coffee without a batch: `batch open ID`.
2. Open batch, portioned, 0 or fewer doses left: the likeliest cause
   first. If closed shots from the last 14 days started before the
   portioning and carry no recipe, name the newest five and print
   `brew move ID --to RECIPE`, where RECIPE is the batch's recipe if it
   has exactly one, else the literal word RECIPE and a pointer to
   `recipe list`. Then `batch correct ID --by=N` (N stays a
   placeholder: only the person knows it), then `batch finish ID`.
3. Batch opened but not portioned: say so (`batch portion ID ...`); not
   a problem within 14 days of opening, since dialing in takes a while.
4. Open batch without a recipe: `recipe add --batch ID ...`.
5. Closed non-flush shots of the last 14 days linked to no recipe, not
   already named under rule 2: list the newest five (and "and N more");
   `brew move ID --suggested | --to RECIPE`.
6. Daemon problems from status: `spec_ok` false, an apply left open,
   a stale machine read, each with its command.

Rules are small functions in the daemon over the store.
`check` is read-only and touches neither the machine nor the store.
Further rules are added later without redesign.

### Workflow guide

New `docs/inventory-workflow.md` (operator guide, linked from README,
the `coffee` / `batch` / `recipe` group pages): new coffee, opening a
package, finding the dose weight, portioning, first recipe, first shots,
and "a shot ran before the batch existed". README's command block is
rewritten to the new names and shortened to a pointer plus the common
commands. `docs/cli-conventions.md` gets the help standard from #122
(top-level, group, command pages; "Touches:" line; moved-name hint).

### Flushes

Unchanged in the database and metrics (flush counter, pump seconds,
volume). Only listing changes: hidden by default in `brew list`, shown
with `--all`, and the docs say what a flush is and why it is kept.

## Decided by Thomas

- Tab completion in zsh and bash (asked for 2026-12-16; its scope above
  is my call).
- Dialing in is a normal recipe on the open batch (option A); trial shots
  are recorded against the coffee and its recipe version.
- The four headed sections above; `drink` sits under Brewing, `profile`
  too (it writes nothing to the machine), `maintenance` under Machine.
- Layout moves as in the table above (as stated: `note` under `brew`,
  `status` to `machine status` plus an overall `status`, `brews` becomes
  `brew list`).
- `status` shows daemon, machine, default recipe; counters and a problem
  count; detail goes to `check`.
- Approach A for guidance.
- A problem in the inventory (zero doses left) lists the fixes: re-open,
  correct the doses, finish (archive), correct a brew in the history,
  the last one being the right fix in his case.

## My calls (please check)

- Old names removed with a "moved to" hint, no aliases.
- Single command table drives help and docs; pflag kept.
- `settings`, `backup`, `apply` regrouped under `settings`; `power`,
  `release`, `reclaim`, `mark` under `machine`.
- `check` exits 1 when it finds problems.
- `brew list` hides flushes unless `--all`.
- `check` scope: open batches and the last 14 days; exit 1 on problems.
- The daemon provides the data for `status` and `check` (two new
  endpoints); the CLI formats it.
- `status` JSON is a superset; unreachable medewid exits 1.
- No generated docs file; README points at the help pages.
- Completion covers groups, subcommands and global options only (see
  non-goals); the Nix module installs the scripts if it already installs
  other shell files, else the README says how to load them.
- Order of work: table and generated help first, then renames, then
  `status`/`check`, then docs.

## Left to the builder

- Exact wording of every help page (after the code and decision 0010).
- The format of the table and how tests pin the help (golden files are
  fine).
- The endpoints' exact names, shapes and their place in the API docs.
- Whether any of the renamed commands' tests and the README/docs
  references need grouping into several commits.
- Checking the dose-counting rule and `ready` semantics in the code.
- A usability run with fresh agents afterwards (see memory: agent
  usability runs), including the "new coffee" scenario, with fixes for
  what they trip on.
