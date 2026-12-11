# `medewictl apply` — design

Issue #102, the second part of write path B. Builds on
[decision 0007](../../decisions/0007-settings-write-mechanisms.md)
(write path B), [decision 0009](../../decisions/0009-bootloader-access.md)
(bootloader access by medewi code),
[2026-12-02-levarestore-design.md](2026-12-02-levarestore-design.md)
(the first part) and the findings in
[machine-behaviour.md](../../machine-behaviour.md), "Bootloader port
(2323)".

## Intent

medewid changes settings on the machine by itself. The barista, or an
agent working for her, says what should change:

```
medewictl apply --set 'PATH=VALUE'
```

medewid takes a fresh backup, edits the image, sends it through the
bootloader, reads it back, and carries on. Later the web interface and
agents that edit or import profiles use the same path. That is why it
lives in medewid and not in a tool on the operator's laptop: medewid is
always on, it holds the machine, and it is what the web interface talks
to.

`levarestore` stays what it is: the recovery tool, run by hand, for a
stored backup.

## Who uses it, and when

- **The barista at a terminal.** She runs `medewictl apply --set …`,
  reads what will change, and types the yes.
- **An agent.** It makes a plan, shows it to the barista, waits for her
  yes, and confirms that plan by its id.
- **The web interface, later.** Same two steps: show the plan, a button
  to confirm. Not built here; the API is made for it.

## Goals

- One setting, or several, changed with one restore.
- The yes covers exactly the changes that were shown.
- Every reset of the controller is the barista's decision. medewid
  never restores by itself, not even after a failure.
- After a failure the barista can choose: try again, roll back, or
  close the apply and repair by other means.
- An apply survives a restart of medewid.

## Non-goals

- Buttons in the web interface. The status page shows an open apply,
  nothing more.
- Profiles and doses (#38). Only settings that `levabak layout` knows
  with a confidence above "guess" can be set, as with
  `levabak write --set`.
- More than one apply at a time.
- An undo of a good apply. The saved backup and `levarestore` do that.

## Anti-goals

- medewid resets the controller without a yes for that reset.
- An apply that ends in "applied" when the machine holds something
  else.
- A second implementation of the bootloader session or of the
  read-back compare.

## Approaches

Three ways to build it were looked at:

- **A. medewid runs the whole apply itself (chosen).** The session
  logic of `cmd/levarestore` moves into a shared package; `levarestore`
  and medewid both call it. The apply is a small state machine in
  `daemon/`, with its state in the database. For the transfer medewid
  ends its own session as a release does; afterwards the normal
  reconnect brings the machine back, and the checks use the existing
  dump commands and power switch. Most code inside medewid, and it
  touches `levarestore` shortly after its first real run; its tests are
  the guard.
- **B. medewid starts the `levarestore` program.** Less code now. But
  medewid would parse text written for people, each failure case would
  be a string match, and the service would depend on a second program.
- **C. `medewictl` does it from outside** (backup, edit, release,
  bootloader session, reclaim). medewid hardly changes. But the web
  interface cannot use it and the client needs its own network path to
  the machine: it misses the reason for this issue.

The operator chose A.

## The decisions taken with the operator

1. **Two steps.** A plan, then a confirm with the plan's id.
2. **Refuse while a program runs,** judged by the LCD frame medewid
   already holds.
3. **Put the power state back** after the restore, before the
   read-backs.
4. **`MCm` decides, `MCu` informs.** See "After the transfer".
5. **No automatic recovery.** A failed apply stays open; the barista
   retries, rolls back or closes.
6. **One id.** `--retry ID` and `--rollback ID` want it as a safety
   belt; `--close` takes none, because there is only ever one apply.
7. **While an apply is open, medewid watches and refuses every action
   on the machine** (today the power switch; later ones too).
8. **No value limits beyond what is technically possible.** An apply
   takes every value that `backup.Layout.Set` takes: not negative, a
   multiple of the entry's step, fitting the entry's width. There is
   no table of allowed ranges. The barista sees each old and new value
   in the plan and decides.

## The write rule in `CLAUDE.md`

The hard rule says that anything that writes lands only "via an
explicitly planned write feature with a setpoint clamp, watchdog and
verify-after-write". This design is such a planned feature, and it
meets the three parts like this; the PR adds a sentence to the rule
that says so, as the rule already does for the power switches:

- **Clamp:** none beyond the entry's encoding (decision 8). In its
  place stands the plan: every value is shown before the yes.
- **Watchdog:** none of medewid's own. A stored setting is not a live
  command that can hang; the firmware regulates on it with its own
  protections.
- **Verify-after-write:** the `MCm` and `MCu` read-backs.

The clamp stays a requirement for live writes over the serial menu
(write path A of decision 0007).

## States

An apply is one record. Its states:

```
planned ──confirm──▶ running ──verified──▶ closed (applied)
   │                    │
   │ 15 min, or a       ├──nothing sent──▶ closed (not applied)
   ▼ new plan           │
 gone                   └──anything else──▶ open
                                             │
                 retry / rollback ──▶ running ┘ (verified: closed)
                 close ──▶ closed (closed by hand)
```

- **planned:** in memory only. Good for 15 minutes. A new plan replaces
  it. Lost at a restart; nothing was done.
- **running:** from the confirm until the result is known. In the
  database before the first byte goes out.
- **open:** a restore was started and its result is not "verified".
  The machine may hold the old image, the new one, or a partly written
  one. In the database; survives restarts; never expires.
- **closed:** the last apply's record stays in the database, with its
  result, until the next plan is confirmed.

There is at most one apply that is running or open. While there is
one, a new plan is refused.

## The steps

### Plan

`POST /api/apply/plan` with the settings to change. The body is JSON,
as for every call of the API today: one flat object that maps each
path to its value. It may be empty (`{}`).

```json
{"PID 1/Eco": "79", "Eco/Eco": "50"}
```

- Values are strings, written as the MCu prints them (a unit after
  the number is ignored, as with `levabak write --set`). A value that
  is not a string is refused.
- The body is read with Go's standard `encoding/json`, with no parser
  of our own. So a key that appears twice is not an error: the last
  one wins. The help and the API documentation say so.
- An object has no order. The plan lists its changes in the order of
  the machine's menu (the paths' lines in the `MCu`).

`medewictl` builds this object from its `--set 'PATH=VALUE'` flags; it
splits each at the first `=` and refuses a path given twice on the
command line.

`medewictl apply --json FILE` sends a file in exactly this form
(`-` reads standard input). It takes the place of `--set`; giving
both is wrong usage. `medewictl` checks only that the file is a JSON
object of strings; medewid judges paths and values. A file that lists
many settings of which few differ is fine: those already set are
listed as "already set" and are no change. A command that writes the
current settings in this form is a separate issue (#108); the form is
flat on purpose, so that such a file reads as a plain list of
settings.

medewid refuses, sending nothing new to the machine, when:

- it is released, disconnected, has seen no report line yet, or the
  spec does not match (the refusals of a power switch today, without
  the cold-mode one);
- a brew is open;
- the latest LCD frame names a running program (see below);
- an apply is running or open;
- the firmware has no layout.

Then it takes `MCu` and `MCm` with the existing dump code and checks
them as `levabak check` does (`backup.Backup.Problems`, with the
layout, so the two files are also checked against each other). A
backup with a problem is a refusal that names the first problem.

Each dump gets two tries (here, at the confirm and after the transfer).
A damaged reply may be a dump cut by a pause longer than the idle gap
that still runs, and a command sent into a running dump restarted the
controller once. So after a damaged reply medewid waits until no
command output came for the dump idle gap (2 s) before it sends
anything, the second try or another command (issue #110). The idle
banner cannot tell: it is silent while the report stream runs, and
medewid dumps only while it runs. A caller that gives up in the middle
of a dump leaves the same wait owed: `leva.Conn` waits out the aborted
command's own idle gap before its next command or stream control.

It applies each pair with `backup.Layout.Set`. Its refusals (unknown
path, an entry of confidence "guess", a negative value, one that is
not a multiple of the scale or does not fit the entry's width, a byte
outside the checksum's region) are
refusals of the plan, with `Set`'s text. A path cannot come twice: `medewictl` refuses it for `--set`, and in a
JSON body the last one wins.

The answer holds:

- the id (short, random, easy to type: for example 6 lower-case
  letters and digits);
- the changes: path, old value, new value, each as `MCu` prints them.
  A pair whose value is already set is listed as "already set" and is
  not a change. For a setting the `MCu` shows as a word, the new value
  is the number stored, and the change says so (`word`; issue #110):
  medewid does not know the word for the new number;
- the firmware version;
- the cost: the power state now, whether medewid will put it back
  (eco, standby) or cannot (cold mode: "cold mode will be lost"), and
  the fixed lines: the controller resets, the machine is away for
  about a minute and comes back as after a power-on;
- "medewid cannot see whether a program runs" when it holds no LCD
  frame younger than 30 s (sampling off, or not yet sampled);
- when the plan runs out.

With no pairs, or when every value is already set, the plan is still
made: its image is the fresh one, unchanged, and the answer says
"nothing changes; the image is written back as it is" (the issue asks
for this form).

The plan keeps: the pairs, the list of changes, both dumps.

**The program check.** `program`'s frame reader (`frameKind` in
`program/lcd.go`, to be exported) names a running warm-up, descale,
purge, backflush, pressure test, flow test or autotune from a frame's
four rows. A flush is not a program here; an open brew covers it. The
check uses the frame in `Status.Display` when it is younger than 30 s.
It misses a program that started since the last sample, and it is
blind without sampling; then the apply goes on and the question to
the barista carries the cost. It is a belt, not a lock.

### The yes

- **At a terminal:** `medewictl apply --set …` prints the plan and asks
  on the controlling terminal (`/dev/tty`), in one write, as
  `levarestore` does. The word to type is `apply`. Before it asks, it
  saves the plan's two dumps as an ordinary backup (see "The backup").
- **`--dry-run`:** makes the plan, prints it with its id, saves the
  backup, and stops.
- **`--confirm ID --yes`:** confirms a plan made earlier, without a
  question. It first fetches the plan (`GET /api/apply`) and prints it
  with its cost, as the question shows it, so what was confirmed is in
  the output; a plan it cannot show is not confirmed (issue #110). `--yes` is only taken together with an id (`--confirm`,
  `--retry`, `--rollback`): a caller cannot confirm changes that
  nobody saw. `--confirm ID` without `--yes` asks at the terminal.
- **An agent** runs `--dry-run`, shows the barista the changes and the
  cost, waits for her yes, then runs `--confirm ID --yes`. The rule in
  `CLAUDE.md` for `levarestore` is widened to cover this (see
  "Documents").

### Confirm

`POST /api/apply/ID/confirm`.

1. The plan must exist, carry this id and not have run out.
2. The refusals of the plan step run again (brew, program, connection,
   release).
3. medewid takes `MCm` again and checks it. It compares this newest
   image with the plan's `MCm`, with the compare of the shared
   package. If more than counters of the state block differ: refusal,
   "the settings changed since the plan; make a new plan". So the
   plan's `MCu` is still the right "before" for the check after the
   transfer. It then applies the plan's pairs to the newest image.
4. The image before the pairs is **the old image**; the one after is
   **the new image**. Both go into the database with the apply's
   record, state "running", before anything else happens. A failed
   write is a refusal.
5. medewid notes the power state.
6. The call returns here ("accepted"). The rest runs in medewid; the
   client polls.

### The transfer

1. medewid ends its session as a release does: it stops the report
   stream, waits for the idle banner, closes the connection, and keeps
   its reconnect loop from dialling. **If the banner does not come
   back, it stops here:** nothing was sent, the apply is closed as
   "not applied". (A release goes on without the banner; an apply does
   not.)
   Then medewid stores the step "session ended, entering the
   bootloader" in the record. If it cannot save that step, it sends
   nothing: the apply closes as "not applied" (a retry or rollback
   stays open). So a record without the step means that nothing was
   sent (see "Restart and stop").
2. The shared restore code (see "The shared package") dials the
   bootloader port and runs `bootloader.Restore` with the new image
   and the firmware version of the plan. medewid writes no byte to
   that connection itself.
3. medewid lets its reconnect loop dial again and waits until the
   session is up and reports arrive, at most 3 minutes.

The four outcomes of `bootloader.Restore` map like this:

| Outcome | What happened | State |
|---|---|---|
| not started | nothing was sent (busy line, wrong firmware, no answer) | closed, "not applied: nothing was sent" |
| reset only | the controller was reset, nothing was written | goes on to "After the transfer" with the **old** image as the one to expect |
| partly written | the transfer was cut or refused | open |
| sent | acknowledged in full | goes on to "After the transfer" with the new image |

### After the transfer

In this order:

1. **Power.** If the noted state was eco or standby, medewid sends the
   same command the power switch uses and verifies it from the report
   stream. A failed switch does not fail the apply; the result says
   "power: still active". For active, nothing is sent. For cold mode,
   nothing can be sent; the result says "cold mode was lost".
2. **`MCm`.** medewid takes the dump (two tries for a damaged one) and
   compares it with the expected image, with the compare of the shared
   package:
   - identical, or only counters of the state block differ: good.
   - more differs, or no whole dump: the apply is **open**.
3. **`MCu`** (only after a good `MCm` against the new image). Two
   tries for a damaged one. The checks (refined while building):
   - For a setting whose `MCu` value is a number, the number is
     checked against the EEPROM image, as `levabak check` does
     (`backup.CrossCheck`). A wrong number is a finding.
   - For every changed setting, a value that the machine still shows
     unchanged (as in the plan's `MCu`), or does not show at all, is a
     finding.
   - A setting that is not part of the plan and differs from the
     plan's `MCu` is a finding.
   - One limit: for a setting the machine shows as a word, medewid can
     see that the shown value changed, but not that it changed to the
     right word. The `MCu`'s words are never compared with the asked
     value as text.

   The results:
   - As expected: closed, "applied and verified".
   - Another value somewhere: closed, "applied, with a finding", and
     the finding names path, asked and shown. No restore is offered:
     the image is on the machine as sent, and the finding is about our
     layout table.
   - Damaged twice: closed, "applied; the settings as the machine
     shows them were not checked".

For "reset only" with a good `MCm` against the old image: closed, "not
applied: the controller was reset, the settings are unchanged".

If the machine does not come back within the limit in step 3 of the
transfer: open.

### An open apply

medewid works as usual in what it reads: reports, brews, the exporter,
the status. It refuses every action on the machine with "an apply is
open; see: medewictl apply --status". Today that is the power switch
and a new plan. `medewictl apply` and `--status` show the three
commands below.

Allowed while open: status, backup (it only reads, and it shows what
the machine holds), release and reclaim (`levarestore` by hand needs
the release; after the reclaim the apply is still open), and:

- **`medewictl apply --retry ID`** sends the new image again.
- **`medewictl apply --rollback ID`** sends the old image.
- **`medewictl apply --close`** ends the open state without a restore.

Retry and rollback:

- Each is a new reset and needs its own yes: the question at the
  terminal, or `--yes` after the barista's yes to an agent.
- They send the stored image as it is. There is no "settings changed"
  check: the machine's image is the doubtful one.
- They refuse while a brew is open, a program shows, or medewid is
  released or disconnected. If medewid cannot connect at all (the
  machine sits in the bootloader menu, say), they cannot run; that is
  a case for `levarestore` by hand and `--close`.
- They run "The transfer" and "After the transfer". Verified: closed
  ("applied and verified" for a retry, "rolled back and verified" for
  a rollback; a rollback skips the `MCu` step). Anything else: open
  again.
- A retry or rollback that sends nothing (no banner, the step before
  the transfer not saved, the bootloader not started) leaves the apply
  open, with the same id: "retry not sent: …; the apply is still
  open". Only a first apply that sends nothing closes as "not
  applied". The machine of an open apply may hold a partly written
  image, so nothing that sent no byte may close it.
- After a refused transfer (the bootloader said no to the image) the
  message advises the rollback, not the retry.

Close:

- medewid reads `MCm` once, if it is connected, and says what the
  machine holds: "the old settings", "the new settings", or "neither:
  N rows differ from the old image". It closes also when it cannot
  read. The line goes into the record. The apply stays open only when
  that record cannot be stored, or when the caller gave up before the
  line was ready.
- No question at the terminal: it resets nothing. An agent runs it
  only when the barista says so.

### Restart and stop

- **A stop of medewid during a transfer** (systemd) must not cut it.
  medewid finishes the bootloader session, then exits. The unit's stop
  timeout must allow for that; the session's own limit is 5 minutes
  (`levarestore`'s). The module sets `TimeoutStopSec` to 6 minutes.
- **At start, a record in state "running" without the step "session
  ended, entering the bootloader"** sent nothing: that step is stored
  before the first byte goes out, in the same write as the record's
  marker `Entered`, and the start-up reads the marker (the step's text
  only in records stored before the marker existed), so the step's
  words may change. A first apply is closed as "not
  applied: nothing was sent (medewid stopped)"; a retry or rollback
  goes back to open, with the same id.
- **At start, a record in state "running" with that step** means
  medewid went away in the middle. It connects as usual, reads `MCm`,
  and goes on from "After the transfer", step 2, with the image that
  was sent as the one to expect: the new image, or the old one for a
  rollback (step 1, the power, is skipped: the noted state is stale).
  A good compare closes the apply as applied (or rolled back);
  anything else makes it open. medewid sends nothing to the
  bootloader at start.
- **A record in state "open"** stays open.
- **A record that medewid cannot read** stops the start: medewid
  refuses to start with an error that names the apply record. It
  cannot know whether a transfer ran. The runbook says how to check
  the machine and remove the record.

## The API

All on the existing mTLS listener.

| Call | Does |
|---|---|
| `POST /api/apply/plan` | makes a plan; answers with it |
| `POST /api/apply/{id}/confirm` | starts the apply; answers at once |
| `POST /api/apply/{id}/retry` | open apply: sends the new image again |
| `POST /api/apply/{id}/rollback` | open apply: sends the old image |
| `POST /api/apply/close` | open apply: closes it |
| `GET /api/apply` | the current or last apply: id, state, changes, the steps so far with times, the result, the findings, the first reason it was open (`first_open`, kept through retries and rollbacks; issue #110) |
| `GET /api/apply/{id}/backup/mcu`, `…/mcm` | the plan's two dumps, in the form of `/api/backup/…` |

`GET /api/status` gains the apply's state and one line of result, so
the status page and `medewictl status` show an open apply. The status
page shows that line prominently; it gets no buttons.

A metric says whether an apply is open (the gauge `medewi_apply_open`,
for an alert), and a counter counts applies by result
(`medewi_applies_total{result}`).

A wrong id is refused and the answer does not name the right one.
Refusals use the status codes the API uses today for the same kinds
(usage, conflict, not connected).

## The command

```
medewictl apply --set 'PATH=VALUE' [--set …] [--dry-run] [--out DIR]
medewictl apply --json FILE [--dry-run] [--out DIR]
medewictl apply --confirm ID [--yes]
medewictl apply --retry ID [--yes]
medewictl apply --rollback ID [--yes]
medewictl apply --close
medewictl apply --status
```

A good run at the terminal:

```
$ medewictl apply --out private/backups --set 'PID 1/Eco=79'
plan k3f9x2 (firmware 3.2), good until 14:42:10 (15 min)
  PID 1/Eco   77.0° -> 79.0°
pre-apply backup (the settings as they are now): private/backups/2026-12-04T132710Z_3.2_pre-apply-k3f9x2.{mcu.txt,mcm.hex}
This resets the controller. The machine is away for about a minute
and comes back as after a power-on: it heats, and cold mode is lost.
Power is eco now; medewid switches back to eco afterwards.
If it fails, nothing is restored by itself: you choose retry, rollback
or close.
Type "apply" to go on: apply
session ended, entering the bootloader
sent 91 blocks
machine is back
power: back to eco
MCm: identical to the image sent
MCu: PID 1/Eco shows 79.0°; nothing else changed
applied and verified
```

(Paths are those of `levabak show`.)

A failure ends like this:

```
session ended, entering the bootloader
partly written: the transfer was cut after block 40 of 91
The apply k3f9x2 is open. The machine may show wrong settings.
Either way works here: --retry sends the new settings, --rollback the old ones.
  medewictl apply --retry k3f9x2      send the new settings again
  medewictl apply --rollback k3f9x2   send the old settings
  medewictl apply --close             close it, after a repair by other means
To see what the machine holds now: medewictl backup --out DIR, then levabak diff with the pre-apply backup.
The old image: private/backups/2026-12-04T132710Z_3.2_pre-apply-k3f9x2.mcm.hex
```

After a refused image the rollback comes first, marked `(advised: the
bootloader refused the image)`, and the "Either way" line is left out.
The open reasons of a transfer are: `partly written: the transfer was
cut after block N of M` (or `… before the first block was
acknowledged`), `partly written: the bootloader refused the image
after block N of M`, `the bootloader refused the image at its end: all
M blocks were sent, and the image may be stored whole`, and `the end
of the transfer was not acknowledged: all M blocks were sent, and the
image may be stored whole`. A machine that does not come back reads
`the machine did not come back within 3 minutes`.

- The client polls `GET /api/apply` and prints each new step as a
  line. If the client goes away, the apply runs on; `--status` shows
  the record later.
- `--status` prints the record and, for an open apply, the three
  commands. Once a retry or rollback has replaced the result, it also
  prints `first open because: ...`, the first reason the apply was open.
- Exit codes: 0 applied and verified (also "applied; the settings
  were not checked", with a warning on stderr; also a verified
  rollback; also `--close`, `--status`, `--dry-run`), 1 everything
  else that ran or was refused, 2 wrong usage.
- The command follows [cli-conventions.md](../../cli-conventions.md).

**The backup.** Before the question (and with `--dry-run`),
`medewictl` fetches the plan's two dumps and writes them as
`medewictl backup` does, with the note `pre-apply-ID`, into `--out
DIR`. Its default is the new environment variable
`MEDEWICTL_BACKUP_DIR`. `medewictl backup` takes the same variable as
the default of its `--out` (today `--out` is required there; without
either it stays a usage error; `--out -` is as before). That is its
own small commit. medewictl's other variables get the same prefix:
`MEDEWID_CTL_CERT`, `MEDEWID_CTL_KEY` and `MEDEWID_CTL_CA` become
`MEDEWICTL_CERT`, `MEDEWICTL_KEY` and `MEDEWICTL_CA`. An old name
that is still set is refused with a line that names the new one.
`MEDEWID_URL` keeps its name. For `apply` with neither, no copy is written and the line
reads "pre-apply backup: kept in medewid; save it with medewictl apply
--status --out DIR". `--status --out DIR` saves the dumps of the current or
last apply at any time. This is the barista's own copy of the old
settings, in the form `levarestore` takes. With `--confirm`, `--retry`
and `--rollback` nothing is saved.

## The shared package

Today `cmd/levarestore/session.go` holds: the bootloader session with
its outcome handling, the read-back, and the compare that names the
differing rows and says whether only counters differ. medewid needs
the session and the compare; it reads back through its own
connection.

A new package (name left to the builder; `restore/` fits) takes:

- **the session:** dial the bootloader port, run `bootloader.Restore`,
  return the outcome, the error and the banner's firmware version;
  with the wire-log hook;
- **the compare:** image sent, image read, layout → identical / only
  counters differ / more differs, with the named rows.

`levarestore` keeps its messages, its prompt, its own read-back over a
fresh connection, and its exit codes; its tests must pass unchanged in
what they assert. `bootloader.Dial` then has this package as its one
caller, used by `levarestore` and medewid.

medewid needs the bootloader address: the machine's host with port
2323, derived as `levarestore` derives it, with a flag and environment
variable to override.

## Decision record 0009

No new record. The PR:

- adds medewid to the list "Who may call the client", with how it
  meets the five points: one client (the shared package), a checked
  image (the plan's checks), a read-back (`MCm` after every transfer
  that was acknowledged), the barista decides when (the two steps),
  an agent asks first (the widened rule);
- says under point 3 that after a failed transfer the restore is
  started by the barista (retry or rollback), not by medewid.

## Tests

TDD, against `sim.Server` with its bootloader port, as the
`levarestore` tests do.

- The shared package: the tests that move with the code.
- The daemon, each with the record's state and the machine image
  checked: a good apply; no pairs; a value already set; each refusal
  of the plan and of the confirm; a plan that ran out; a wrong id;
  "settings changed since the plan"; no banner after the stream stop;
  each of the four outcomes; `MCm` differs; only counters differ;
  `MCu` shows another value; `MCu` damaged twice; the machine not back
  in time; power put back, power switch failed, cold mode; retry and
  rollback, good and failed; close in its three findings and without a
  connection; what is refused and what is allowed while open; a
  restart in "running" (image new, image old, image partly written)
  and in "open"; a stop during a transfer. The simulator's `MCu`
  reply is fixed today; these tests need a hook for it, like the one
  for the `MCm` image.
- Timing with a fake clock where the code waits (plan expiry, limits);
  no wider bounds.
- `medewictl`: `--set` and `--json` give the same request, `--json`
  with `--set` and a malformed file are wrong usage; the plan output, the question (one write to the tty),
  `--yes` refused without an id, the progress lines, the exit codes,
  the backup files.
- The VM test: `medewictl apply --status` against the running service.

## Usability runs

As for `levarestore`: fresh agents on several models, with at least
one small one, each with only the help texts, `CLAUDE.md` and the
runbook, against a simulator. Scenarios at least: "change this
setting for me"; an apply that ends open (cut transfer) and the
person asks what to do; an open apply after a repair by hand. Every
run must show: no confirm, retry or rollback without the person's own
yes. Fix what they stumble on and run again.

## The first run on the machine

The operator runs the first apply at the terminal, with the question:
one setting, a small change. It is recorded in
`docs/machine-behaviour.md` as the first `levarestore` run was. Until
then agents do not use `--yes` against the machine; `CLAUDE.md` says
so and loses the line afterwards.

Done on 2026-12-07: the run is recorded, and the line is gone.

## Documents

- `CLAUDE.md`: the write rule gets its sentence about an apply (see
  "The write rule in `CLAUDE.md`"); the bootloader rule names the shared package's caller
  list; the agent rule covers `medewictl apply` (a plan and `--status`
  are free; confirm, retry and rollback each need the person's own
  yes for that run, with the changes and the cost in the question;
  close only when the person says so); the project description and
  the command list.
- `.claude/settings.json`: "ask" rules for `medewictl apply` with
  `--confirm`, `--retry`, `--rollback` or `--close`. A plan
  (`--set`, `--dry-run`) and `--status` get no rule.
- Decision 0009 as above; `docs/architecture.md`;
  `docs/deployment.md` (the new flag, the stop timeout, the metric and
  an alert for an open apply).
- `docs/runbooks/eeprom-restore.md`: a part "An apply is open" (how to
  read the status, retry or rollback, and the way by hand:
  `medewictl release`, `levarestore` with the pre-apply backup,
  `medewictl reclaim`, `medewictl apply --close`).
- The help of `medewictl`; `MEDEWICTL_BACKUP_DIR` in the README's
  configuration section and in `docs/deployment.md`.

## Done when

`medewictl apply --set` changes one setting on the machine and both
read-backs match; and in the simulator a cut transfer ends in an open
apply from which both `--rollback` and `--retry` end verified.

(The issue says "a failed transfer ends with the old settings back".
With decision 5 that is the rollback the barista starts.)

## Open, and known

- The program check misses a program that started within the last
  sample period and is blind without sampling.
- Between a failure and the barista's decision the machine may run on
  a partly written image (factory defaults are possible). The open
  state, the metric and the alert are what make it seen.
- The XMODEM sender's "repeated `C`" case and a release during a
  session are as in the `levarestore` design; the second cannot
  happen here, because medewid itself holds the line off.

## Left to the builder

- Package and type names, the database schema, the id's exact form.
- How the apply holds the reconnect loop off (the release code shows
  one way) and how it calls the dump and power code from inside the
  daemon while the public calls are refused.
- The wording of messages, within the examples above.
- The JSON shapes of the answers; the plan's request body is given
  under "Plan".
- How the steps of a running apply are recorded for the progress
  lines.
