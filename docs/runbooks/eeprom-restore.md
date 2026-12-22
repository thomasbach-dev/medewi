# Runbook: restore a backup

Two ways to put a backup's EEPROM image back on the machine:

- **With `levarestore`** (the first part): one command sends the image
  to the bootloader on port 2323 and reads it back
  ([decision 0009](../decisions/0009-bootloader-access.md)).
- **By hand (fallback)** (the third part): the vendor procedure with a
  terminal program
  ([decision 0008](../decisions/0008-manual-restore-probe.md)). Use it
  when `levarestore` cannot help.

And one way to change settings: **with `medewictl settings apply`** (the second
part). medewid takes a fresh backup, edits it, sends it to the
bootloader and reads it back. That part also says what to do when an
apply stays open.

All three reset the controller. The machine is away for about a minute and
comes back as after a power-on: it heats, and cold mode is lost. So each
run needs the barista's yes, and she decides when. An agent asks her
first, every time, and says which image, what changes, and what the
restore costs; a yes covers one run.

Plan 30 minutes in which nobody needs coffee (an apply needs about 5).
Read the part you use once before you start, and the section "When
something goes wrong" at the end.

## With `levarestore`

`levarestore` checks the backup as `levabak check` does, prints what
it will do, and asks for the word `restore` on the terminal. Then it
sends the image and reads it back with `MCm`. It sends nothing to a
damaged backup, to a machine with another firmware, or while another
client holds the machine. `levarestore --help` has the flags and the
outcomes.

The examples use `private/backups`; set `D` to your own backup
directory.

### Prerequisites

- Machine on, idle, warmed up or not; nobody brewing, no program
  running. Do not start from cold mode if you want to keep it.
- The machine's Wifi mode is AP or STA, not STA+AP.
- Status Monitor and phone apps closed; no other client on port 23
  except medewid, which step 2 releases.
- The license key at hand on paper or in the vendor's mail, in case the
  settings have to be entered again.
- A computer with a stable connection to the machine (not at the edge
  of the Wifi): brewhost, where the module installs `levarestore`, or
  the laptop in the repo's root, in `nix develop`.
- `MEDEWI_MACHINE_ADDR` set to the machine's port-23 address
  (`echo $MEDEWI_MACHINE_ADDR`). The tool takes the bootloader's
  address from its host, with port 2323.

### 1. Fresh backup, checked

medewid still owns the machine for this step. A fresh backup is the
record of what the machine holds now, whatever you restore.

```sh
D=private/backups
medewictl settings backup --out "$D" --note pre-restore
levabak check "$D"/*_pre-restore.*
```

Go on only if `check` ends with `ok` and exit code 0. A damaged backup
is never sent: take a new one.

Then pick the image to send. The steps below call it `SRC`. A backup
only fits the firmware version in its name; `levarestore` compares it
with the machine's and refuses another.

- **The fresh backup, unedited.** No setting changes.

  ```sh
  D=private/backups
  SRC=$(ls "$D"/*_pre-restore.mcm.hex | tail -1); echo "$SRC"
  ```

- **An older backup**, to get back settings that were lost or changed.
  It also brings back that day's counters and saved setpoint. List the
  backups, and take the newest one from before the trouble that `check`
  calls `ok` (the time in the name is UTC):

  ```sh
  D=private/backups
  levabak check "$D"
  ```

  Then set `SRC` to its `.mcm.hex` file. An example; your name differs:
  `SRC=$D/2026-11-20T081500Z_3.2_weekly.mcm.hex`.

- **An edited image**, to change settings. Make it from the fresh
  backup with `levabak write --set`. Keep the firmware version in its
  name, so `levarestore` can check it. The example sets the eco timer
  to 46 minutes. `--set` takes a setting's path as plain `levabak show`
  prints it (`Eco/Eco`). Only settings with a known EEPROM entry can
  be set, and not those of confidence "guess". `levabak show --eeprom`
  lists those entries with their confidence; its `name` column is
  medewi's own wording, not the path.

  ```sh
  D=private/backups
  ORIG=$(ls "$D"/*_pre-restore.mcm.hex | tail -1)
  SRC=${ORIG%.mcm.hex}-edit.mcm.hex
  levabak write --out "$SRC" --set 'Eco/Eco=46' "$ORIG"
  levabak diff "$ORIG" "$SRC"
  ```

  `write` and `diff` must both show the settings you asked for and the
  checksum byte 0x0087, and nothing else. Stop if there is more. The
  last line of `diff` is its summary, not a row: `settings: not
  compared: b has no MCu file; EEPROM: N rows differ`.

**The machine already shows factory defaults, or my newest backup is
damaged.** Take the fresh backup anyway: it is the record of the bad
state, and `levabak check` must still call it `ok`. Restore the newest
backup from before the trouble that `levabak check` calls `ok` and
that fits the firmware.
What was changed after that backup is entered by hand afterwards;
`levabak show` on a damaged backup's `.mcu.txt` can still show most
of it.

### 2. Release the machine

```sh
medewictl machine release --until=+1h
```

From here on medewid is off the machine. The ops panel shows the
release. If medewid takes the machine back during a restore, its
commands reach the bootloader as menu keys. So before every run of
`levarestore`, check that the release still holds for at least 15 more
minutes; if not, run this step again. See it on the ops panel, or in
the `released_until:` line of `medewictl machine status`. The tool asks for 15
minutes because a run takes about two minutes; the by-hand part asks
for 30, because a session by hand takes much longer.

### 3. Restore

```sh
MACHINE=${MEDEWI_MACHINE_ADDR}
SRC=$(ls private/backups/*_pre-restore.mcm.hex | tail -1)
levarestore --machine "$MACHINE" "$SRC"
```

Set `SRC` as in step 1 if you send another image. The tool first
shows the summary and the question, both on the terminal:

```
image:    2026-12-02T191000Z_3.2_pre-restore.mcm.hex  (check: ok, firmware 3.2)
machine:  machine.example:23, bootloader machine.example:2323
This resets the controller. The machine is away for about a minute
and comes back as after a power-on: it heats, and cold mode is lost.
All settings are overwritten with the image.
medewid must be released for at least 15 more minutes (medewictl machine release).
Type "restore" to go on:
```

Given the `.mcm.hex` file, the tool also reads the `.mcu.txt` file next
to it (same name stem), if there is one, and checks the settings in it
against the image. Without one, it says `levarestore: no MCu file next
to it: the settings were not cross-checked` above the summary and goes
on. That is fine for an edited image, which has no `.mcu.txt` of its
own: `levabak check` in step 1 checked the backup it was made from.

Type `restore` and press Enter. Any other answer ends it, and nothing
is sent. To keep the output, add `2>&1 | tee FILE`: the question still
comes on the terminal, and the summary goes into the file once you
have answered (so the terminal shows it twice). Then:

```
banner seen (firmware 3.2), entering the bootloader
will send 91 blocks
sent
firmware is back, reading MCm
read-back: identical to the image sent
```

The display goes black while the image is sent (about 20 s). The tool
then waits for the firmware to come back, up to 90 s (`--timeout`).
Exit code 0 means the machine holds exactly the image you sent.

An agent that runs the command for the barista, after her yes for this
run, adds `--yes` in place of the prompt. With `--yes`, `--machine`
must be on the command line.

### 4. What the outcome means

Every message starts with `levarestore:` and says how far the run got.
Exit code 1, unless it says otherwise below.

- **Refused before the prompt** (`the backup is damaged: not
  restored`, `no firmware version in the file name; give it with
  --firmware`, `found 2 backups, want exactly one`): nothing was sent.
  Pick another image or fix the argument. For a damaged backup each
  problem line starts with the file it is in, and the last line is
  `Take the newest backup that "levabak check" calls ok.` `--firmware
  V` gives the version only for a file whose name has none; a
  `--firmware` that differs from the name's is refused with exit 2.
- **`not confirmed: nothing was sent`**: the answer was not `restore`.
  Nothing happened.
- **`not started: nothing was sent.`** The controller was not touched.
  The message says why:
  - `Another client holds the machine: release medewid (medewictl
    machine release) and close other apps, then run this again.` Do step 2,
    close the apps, then run the same command again (step 3); it asks
    for the yes again.
  - `The machine runs firmware ..., the image is for firmware ....` An
    image only fits the firmware it came from. Take a backup made on
    the firmware the machine runs now.
  - Anything else (no banner, no connection): check the network and
    the machine, then run the same command again (step 3); it asks for
    the yes again.
  - `bootloader: no idle banner` twice in a row: the firmware may not
    show its normal banner (for example after a factory reset). Restore
    by hand, with the fallback procedure (the third part).
- **`reset only: the controller was reset, nothing was written. You can
  run this again (it asks for the yes again).`** The machine comes back
  with its old settings after about a minute. Then run the same command
  again (step 3); it asks for the yes again. The tool prints the command
  to run again below the message; with `--wire-log` it carries a new
  file name, because the tool refuses a file that exists.
- **`partly written: the image may be stored in part. Run the same
  command again now (it asks for the yes again). Do not reclaim, and do
  not change settings by hand.`** The tool prints the command to run
  again below the message (with `--wire-log`, under a new file name). See "The transfer fails" below.
- **`sent, but not verified: ...`** The image was sent in full, but no
  good `MCm` came back in time. The message ends: `If the machine is
  back (display on, banner on port 23): medewictl machine reclaim, then
  medewictl settings backup and levabak diff against the image. If it is not
  back: docs/runbooks/eeprom-restore.md, "The controller does not come
  back after closing".` If it is back, that is step 5: do it and look
  at the diff there.
- **`read-back: differs from the image sent`**, then one row per
  difference: its offset, what it is, and `sent ..., read ...`. For
  example `0x0037  shot counter? (guess); a counter in the state block
  sent 23, read 24`, or `0x0200  (no known entry)  sent 08, read f7`.
  The last line is the verdict:
  - `Only counters differ. The settings are as sent; the machine
    counted between the restore and the read-back.` and `Exit code 1
    because the read-back is not identical.` The restore is fine; go
    on with step 5.
  - `More than counters differ: run the same command again (it asks
    for the yes again). If it differs again:
    docs/runbooks/eeprom-restore.md, "By hand (fallback)".` Run the
    same command again (step 3); it asks for the yes again. If it
    differs again, restore the same image by hand (the third part)
    and note the rows. One unknown byte matters because the tool
    cannot say what that byte is for, so the stored image is not
    proven to be the one sent. That is why it asks for another run
    and does not guess.

Exit code 2 is wrong usage: a missing argument, a wrong address (port
2323 as `--machine`, or a `--bootloader` that is not on the machine's
host), no terminal to ask on without `--yes`, or `--yes` without
`--machine` on the command line. Nothing was sent.

### 5. Reclaim, back up, compare

Watch the machine first: does it heat, which mode is it in, is it back
on the network? Then hand it back to medewid and compare:

```sh
D=private/backups
SRC=$(ls "$D"/*_pre-restore.mcm.hex | tail -1)
medewictl machine reclaim
medewictl settings backup --out "$D" --note post-restore
POST=$(ls "$D"/*_post-restore.mcm.hex | tail -1)
levabak check "$D"/*_post-restore.*
levabak diff "$SRC" "$POST"
```

Set `SRC` as in step 3 if you sent another image. `machine reclaim` can fail at
first: medewid retries every 30 s. Try the backup again after a minute.

Expected: `check` says `ok`; `diff` shows no `setting` row, and
`eeprom` rows only for the counters of the state block, or none at all.

## With `medewictl settings apply`

`medewictl settings apply` changes settings. medewid takes a fresh backup,
checks it, sets the values in the image, sends the image to the
bootloader, and reads it back with `MCm` and `MCu`. You do not release
the machine: medewid ends its own session for the transfer and takes
the machine back afterwards. `medewictl settings apply --help` has the flags.

It takes the settings that `levabak layout` knows, except those of
confidence "guess". `levabak show --eeprom` lists those entries with
their confidence; its `name` column is medewi's own wording, not the
path (see below for the path).

Write each value as a number, as `levabak show` prints it. The unit
after the number is ignored, so it may be left out: `50` or `50min`.
The menu's forms are taken too:

| Form | Where | Stored |
|---|---|---|
| `-` (also with its unit, `-°`) | the profile points; a profile's `PID 1`, `PID 2`, `Resize PI`, `Resize S`, `Track` (the flow), `Cue`, `Edit PI.../Wait`, `Edit PI.../Repeat`; `PID 1/SP User 1`-`3`; `Profiles/Flood/Pressure`; `Warm-Up/Vent/Duration` | not set, 0 |
| `03m:30s`, `3:30`, `00m:02.5s`, `2.5s` | every time | tenths of a second |
| `STOP`, `SUSTAIN`, `FULL POWER` | a profile's `End` | 0, 1, 2 |
| `BUZZER`, `LED`, `BUZZ+LED` | `Warm-Up/Signal` | 1, 2, 3 |
| `on`, `off` | `Profiles/Execute PI`, `Profiles/Execute shot`, `Profiles/Drop ends PI`, `PID 1/Ramp&Soak/Warm-Up/Enabled` | 1, 0 |

Words match in any case. The `MCu` dump (and `levabak show`) shows a
switch as `/` (on) or `-` (off); the machine's menu shows a check mark
for on. Write `on` or `off`: `/` is refused. For any other setting that the menu shows as a word, write
the number behind it (the `value` of `levabak show --eeprom`). Every value must fit the
entry (not negative, a multiple of the entry's step, not too wide).
Where the layout knows the range the menu offers (`levabak layout`,
column `range`, with its source), a value that would change the entry
to one outside it is refused:

```
plan refused (400 Bad Request): daemon: the plan cannot be made: Profiles/Limit: 1.5 g is outside 0.2–1.0 g (menu, 2026-12-07)
```

`--allow-out-of-range` takes such a value. How the firmware treats it
is not known; use it only when you know why. The plan marks the line and
warns, in `--dry-run`, in the question and at `--confirm ID`:

```
  Profiles/Limit   0.2g -> 1.5g   OUT OF RANGE: the menu offers 0.2–1.0 g (menu, 2026-12-07)
warning: 1 value outside the range the menu offers (--allow-out-of-range); how the firmware treats it is not known
```

The flag lifts the range check only, and belongs to the plan it is
given with. A value already outside its range on the machine is no
refusal when the plan leaves it as it is: not set, or set to the value
it holds (shown as `already set`, without a mark). Most settings have no known range: for them read
the plan, it shows each old and new value.

A path is the one that `levabak show` prints for a setting. Take a
backup and list it:

```sh
D=private/backups
medewictl settings backup --out "$D"
levabak show --path 'PID 1/' "$D"    # the settings of one menu, with their paths
levabak show --newest --hide-unset --path 'Profiles/' "$D"   # the newest backup; only what is set
```

To check the plan's paths and values offline first, against the newest
backup, with no image written:

```sh
levabak write --check --newest --set 'PID 1/Eco=79' "$D"
```

It prints the change rows or refuses as the apply would, ranges
included (`levabak write --allow-out-of-range` is the same override).
The rows show the menu's forms as the plan does (`SUSTAIN (1)`, `on`,
`-`), without units.

Some names appear in more than one menu; the unit tells them apart
(minutes, degrees).

### Prerequisites

- Machine on, idle; nobody brewing, no program running. medewid refuses
  while a brew is open or the display names a program. It may miss a
  program that started in the last few seconds.
- medewid connected and not released: `medewictl machine status` shows
  `connected: true` and `released_until: none`.
- No apply open: `medewictl settings apply --status` shows `no apply`, or an
  apply that is `closed`.
- A directory for the backup: `MEDEWICTL_BACKUP_DIR` set, or `--out DIR`
  on the command line.
- The license key at hand on paper or in the vendor's mail, in case the
  settings have to be entered again.

### 1. The plan and the question

The barista runs it at a terminal. The paths are those of `levabak
show`.

```sh
D=private/backups
medewictl settings apply --out "$D" --set 'PID 1/Eco=79'
```

Give `--set` once per setting; all of them go in one restore. Or give a
file with `--json FILE` in place of `--set` (`-` reads standard input):

```sh
D=private/backups
F=private/settings.json
printf '%s\n' '{"PID 1/Eco": "79"}' > "$F"
medewictl settings apply --out "$D" --json "$F"
```

The file is one flat JSON object. It maps each path to its value, and
both are strings. It is read with Go's standard JSON decoder, so a path
that appears twice is not an error: the last value wins. Check your
file for that. A file can list many settings: those that already have
the value are shown as `already set` and are no change.

To edit the settings as they are, let `medewictl settings show` write the
file: every setting an apply can set, read from the machine now, one
per line, in the menu's order. Change the values you want and apply
the file; the lines you left alone show as `already set`. Delete a line
to leave that setting out of the plan.

```sh
D=private/backups
F=private/settings.json
medewictl settings show > "$F"            # or: --path 'Profiles/' for one menu
"$EDITOR" "$F"
medewictl settings apply --out "$D" --json "$F"
```

`settings` only reads: two dumps (`MCu`, `MCm`), as a backup takes,
a few seconds on the line. It refuses where a plan refuses. Offline,
from a backup, `levabak show --format apply --newest "$D"` writes the
same file. The values are in the menu's forms, which an apply takes
back unchanged: a time with its tenths (`00m:02.5s`), a word where the
layout knows it (`SUSTAIN`, `LED`), `on` or `off` for a switch, `-`
where the menu shows `-`. A switch that holds another value than 0 or
1 is left out, with a line on stderr. Profile names are not in the file
(an apply cannot set text yet, #128); a profile's `Track` is its flow
(the track time shares the path and cannot be set by path).

The plan shows old and new values as the menu does, from the image's
bytes: `-` rather than `0.0°`, a word with its number (`STOP (0) ->
SUSTAIN (1)`), `on -> off` for a switch, times with tenths. A setting
the menu shows as a word the layout does not know shows the `MCu`'s
word and the number stored, with a note.

medewid makes the plan. `medewictl` saves the plan's two dumps as a
backup (note `pre-apply-ID`), then shows the plan and the question on
the terminal:

```
plan k3f9x2 (firmware 3.2), good until 14:42:10 (15 min)
  PID 1/Eco   77.0° -> 79.0°
pre-apply backup (the settings as they are now): private/backups/2026-12-04T132710Z_3.2_pre-apply-k3f9x2.{mcu.txt,mcm.hex}
This resets the controller. The machine is away for about a minute
and comes back as after a power-on: it heats, and cold mode is lost.
Power is eco now; medewid switches back to eco afterwards.
If it fails, nothing is restored by itself: you choose retry, rollback
or close.
Type "apply" to go on:
```

For a setting that the menu shows as a word, the line shows the word
now and the number that will be stored, with a note:

```
  Menu/Setting   STOP -> 1 (the number stored; the menu shows a word for it)
```

medewid does not know which word the menu shows for the new number;
`levabak show --eeprom` lists the number behind the word of today. A
value that is already set reads `STOP (already set: stored as 0)`.

Read each line of the change list. The plan is good for 15 minutes; a
new plan replaces it. `good until` is local time (backup names carry
UTC); the minutes in brackets are what is left, rounded up, or `ran
out`. They are counted on your computer's clock against medewid's
expiry time, so they are right when both clocks agree. If the plan
shows `medewid cannot see whether a program runs`, look at the display
yourself. In cold mode the cost line says `cold mode will be lost`.

Type `apply` and press Enter. Any other answer ends it, and nothing is
sent. The `.mcm.hex` file of the backup is the old image: keep it. It
is the way back with `levarestore`.

### 2. The run

medewictl prints each step as medewid reports it:

```
session ended, entering the bootloader
sent 91 blocks
machine is back
power: back to eco
MCm: identical to the image sent
MCu: PID 1/Eco shows 79.0°; nothing else changed
applied and verified
```

The display goes black while the image is sent (about 20 s). The whole
run takes about two minutes. If medewictl stops (Ctrl-C, a lost
network), the apply runs on in medewid; `medewictl settings apply --status`
shows it later.

### 3. What the end means

Exit code 0:

- **`applied and verified`**: the machine holds the new image, and the
  menu shows the new values.
- **`applied; the settings as the machine shows them were not checked`**:
  the image was read back right, but `MCu` failed twice. medewictl
  warns on stderr. Look at the settings: `medewictl settings backup`, then
  `levabak show`.

Exit code 1:

- **`applied, with a finding`**, then one `finding:` line per path. The
  image was read back right, but the menu does not show what was
  expected: a changed setting is not shown, or still shows its old
  value, or a number differs from the image, or another setting
  changed. Nothing is restored: the image on the machine is the one
  that was sent, and the finding is about medewi's table of the EEPROM.
  Keep the lines and tell the operator. To go back, restore the pre-apply backup
  with `levarestore` (the first part).
  `PID 1/Setpoint` shown as `°` alone is no finding when the profile in
  use has its own PID 1 setpoint, equal to the machine-wide one or not;
  nor is the image's number coming back. The menu does not always blank
  the cell then (`docs/machine-behaviour.md`, "A profile's own
  setpoint"; #177).
- For a setting that the menu shows as a word (not a number), medewid
  sees only that the word changed, not that it changed to the right
  word. After such an apply, check that setting on the machine, also
  after `applied and verified`.
- **`not applied: nothing was sent (...)`**: the controller was not
  touched. The text in brackets says why; for example `the machine did
  not go idle`, or `another client holds the machine`. Fix that and make
  a new plan.
- **`not applied: the controller was reset, the settings are
  unchanged`**: the bootloader started but wrote nothing. The machine
  comes back with its old settings. Make a new plan if you want to try
  again.
- **`... refused (409 Conflict): ...`**, before the question or after
  it: medewid refused, and nothing was sent. The text says why: a brew
  is open, a program runs, the settings changed since the plan (make a
  new plan), an apply is open (see "An apply is open"), or medewid has
  no bootloader address (`docs/deployment.md`). A refused confirm can
  also say `the apply was not started: ...; nothing was sent`.
- **`The apply ID is open.`** See "An apply is open" below.

Exit code 2 is wrong usage. Nothing was sent.

### An agent runs it

An agent may make a plan and read the status freely. It never confirms
by itself:

1. It runs `medewictl settings apply --dry-run --set ...`. That makes the plan,
   prints the plan with its id and the cost, and stops. It saves the
   backup only with `--out DIR` or `MEDEWICTL_BACKUP_DIR`; otherwise it
   prints `pre-apply backup: kept in medewid; ...`.
2. It shows the barista the changes and the cost, and asks.
3. Only after her own yes for this plan: `medewictl settings apply --confirm ID
   --yes`. It prints the plan and its cost first, then confirms. If
   the plan is gone (ran out, replaced) it says so and confirms nothing.
   Without `--yes`, `--confirm ID` asks at the terminal.

The same holds for `--retry ID` and `--rollback ID`: each is a new
reset and needs its own yes. `--close` resets nothing, but an agent runs
it only when the barista says so.

### An apply is open

An apply is open when a restore started and its result is not
"verified": the transfer was cut, the bootloader refused the image,
the end of the transfer was not acknowledged, the `MCm` read back
differs, or the machine did not come back within 3 minutes. The
machine may hold the old image, the new one, or a mix. A mix can mean
factory defaults. medewid never restores by itself.
Meanwhile it keeps dialling port 23. It sends nothing there until it
sees a banner or a report stream, so a bootloader still up gets no keys
from it (`docs/machine-behaviour.md`, "Connection").

What you see:

- medewictl ends with `The apply ID is open.` and three commands.
- `medewictl machine status` shows the apply's line. The ops panel shows it on
  a red box: `Apply ID is open: ... See: medewictl settings apply --status`.
- The metric `medewi_apply_open` is 1, and the alert
  `MedewidApplyOpen` goes off (if you set it up, `docs/deployment.md`).
- medewid refuses the power switch and new plans: `an apply is open;
  see: medewictl settings apply --status`.
  It still reads: reports, brews, status, backup. Release and reclaim
  work.

**Read the status.**

```sh
medewictl settings apply --status
```

```
apply k3f9x2 (firmware 3.2): open, apply
  PID 1/Eco   77.0° -> 79.0°
13:27:41 session ended, entering the bootloader
13:28:02 partly written: the transfer was cut after block 40 of 91
The apply k3f9x2 is open. The machine may show wrong settings.
Either way works here: --retry sends the new settings, --rollback the old ones.
  medewictl settings apply --retry k3f9x2      send the new settings again
  medewictl settings apply --rollback k3f9x2   send the old settings
  medewictl settings apply --close             close it, after a repair by other means
To see what the machine holds now: medewictl settings backup --out DIR, then levabak diff with the pre-apply backup.
```

The first line has the id, the state and the action (`apply`, `retry`
or `rollback`). Then the changes, then the steps with their times. The
last step says why it is open. Add `--out DIR` to save the plan's two
dumps, if you have no copy yet. They are the pre-apply backup: the
settings from before the apply, not a new read of the machine. The line
reads `pre-apply backup (the settings from before the apply): ...`. To
see what the machine holds now, take a new backup with `medewictl
settings backup`.

**Choose: retry or rollback.**

- After a cut transfer (`partly written: the transfer was cut ...`), a
  read-back that differs, or a machine that did not come back: either
  works. A retry sends the new settings again, a rollback the old ones.
- After `the end of the transfer was not acknowledged: all M blocks were
  sent, and the image may be stored whole`: every block arrived, but the
  bootloader did not answer the end. Either works here too; the new
  image may already be stored whole.
- After the bootloader refused the image (`partly written: the
  bootloader refused the image after block N of M`, or `the bootloader
  refused the image at its end: all M blocks were sent, and the image
  may be stored whole`): roll back. The status then lists
  the rollback first, with `(advised: the bootloader refused the
  image)`. The same image would likely be refused again. One exception
  follows.

**After a refused image: look first.** The bootloader may refuse the
image only after the last block. Then the reason reads `the bootloader
refused the image at its end: all 91 blocks were sent, and the image
may be stored whole` (with the real count): the whole image may have
landed.
Before you roll back, look at what the machine holds: take a backup and
compare it with the pre-apply backup.

```sh
ID=k3f9x2
D=private/backups
OLD=$(ls "$D"/*_pre-apply-"$ID".mcu.txt | tail -1); echo "$OLD"
medewictl settings backup --out "$D" --note "after-$ID"
NEW=$(ls "$D"/*_after-"$ID".mcu.txt | tail -1); echo "$NEW"
levabak diff "$OLD" "$NEW"
```

- The diff shows exactly the plan's changes and nothing else (the
  settings checksum row belongs to them): the image landed whole.
  `medewictl settings apply --close` is enough. `--close` also reads `MCm` and
  says what the machine holds (see "Close" below).
- The diff shows anything else, or you are unsure: roll back.

**A cut transfer and the settings checksum.** After a cut transfer the
bootloader has stored the first blocks of the new image. Among them is
the new settings checksum byte, which no longer fits the old settings
in the rest of the image. `levabak check` does not see that: its `ok`
does not test the settings checksum. So do not switch the machine off,
and do not change settings by hand on the machine. Retry or roll back.

```sh
ID=k3f9x2
medewictl settings apply --rollback "$ID"     # or: medewictl settings apply --retry "$ID"
```

Each one is a new reset and asks for the word `apply` again. It sends
the stored image as it is; there is no "settings changed" check. It runs
the same steps as an apply and ends the same way: `applied and
verified` after a retry, `rolled back and verified` after a rollback (a
rollback does not read `MCu`). Anything else leaves the apply open
again, with the same id. If a retry or rollback sends nothing (for
example, the machine did not go idle), the apply stays open as it was:
`retry not sent: ...; the apply is still open`. From then on
`medewictl settings apply --status` adds the line `first open because: ...`:
the reason the apply was open in the first place (a cut transfer, a
refused image, ...). Choose between retry and rollback by that reason,
as above.

A retry or rollback is refused while a brew is open, a program shows,
or medewid is released or not connected. Right after medewid connects
again (for example after a failed transfer), it counts as not connected
until the machine has named its XML and sent a report, about a second:
wait a moment and try again.

**The way by hand.** When medewid cannot reach the machine (it may sit
in the bootloader menu), or a retry and a rollback both fail: restore
the pre-apply backup with `levarestore`, then close the apply.

```sh
ID=k3f9x2
D=private/backups
MACHINE=machine.example:23
SRC=$(ls "$D"/*_pre-apply-"$ID".mcm.hex | tail -1); echo "$SRC"
medewictl machine release --until=+1h
levarestore --machine "$MACHINE" "$SRC"   # asks: Type "restore" to go on:
medewictl machine reclaim
medewictl settings apply --close
```

If you have no `pre-apply` file, save it first with `medewictl settings apply
--status --out "$D"`, or take the newest backup from before the apply
that `levabak check` calls `ok`. The first part of this runbook explains
each step of `levarestore`, and what to do when it fails. After the
reclaim the apply is still open; `--close` ends it.

**Close.** `medewictl settings apply --close` ends the open state without a
restore. It asks nothing, because it resets nothing. Use it after a
repair by other means. If medewid is connected, it reads `MCm` once and
says what the machine holds:

- `the machine holds the old settings`
- `the machine holds the new settings`
- `the machine holds neither: N rows differ from the old image`: the
  repair did not bring back either image. Check the settings
  (`medewictl settings backup`, `levabak diff` against the pre-apply backup).
- `not read: ...` (released, not connected, a brew is open, a damaged
  dump): it closes anyway. Check the settings when medewid is back.

The line stays in the record (`medewictl settings apply --status`).

### The power switch after a restore

After an apply, a retry or a rollback the controller has just
restarted. medewid refuses a power switch (`medewictl machine power ...`) until
two signs hold:

- `medewictl machine status` shows `connected: true` and `power:` as `active`,
  `eco` or `standby` (not `unknown`).
- No apply is open: `medewictl settings apply --status` shows `no apply` or a
  `closed` apply. An open apply refuses the power switch until it is
  closed, however long you wait.

If both hold and the switch is still refused or times out, wait a
minute and try again.

## By hand (fallback)

The barista sends the machine a backup of its own EEPROM, with a
terminal program, and keeps a log of every byte. The image is a fresh
backup, either unedited (then no setting changes) or edited with
`levabak write --set` (then exactly those settings change). This is
the procedure of [decision 0008](../decisions/0008-manual-restore-probe.md)
(issue #83), and the way back when `levarestore` cannot help.

### Safety rules (read first)

1. **A person does this, by hand.** No agent types into the session.
   Do not run `levarestore` or `medewictl settings apply` at the same time: they
   are the only medewi code that connects to port 2323
   ([decision 0009](../decisions/0009-bootloader-access.md)).
2. **Three keys only: RETURN, lower-case `e`, lower-case `q`.** Check
   that Caps Lock is off. The neighbours are destructive: `E` clears the
   EEPROM, `c` clears flash and EEPROM, `f` erases the firmware (ito
   module manual p. 34). Type nothing else, and paste nothing, into the
   bootloader session.
3. **Only the backup taken in this session**, as it is or edited with
   `levabak write --set`. Not an older one: it would bring back old
   counters and the old saved setpoint. Not an image edited by any
   other means: `write` fixes the checksum, and a wrong checksum costs
   every setting. This rule is the by-hand procedure's own (decision
   0008); `levarestore` may send an older backup (decision 0009), at
   the cost named there: the old counters and saved setpoint come back.
4. **The first byte resets the controller.** Heating stops, a running
   program ends, cold mode is lost. While the bootloader runs, nothing
   regulates the boiler as far as we know: if the machine heats or
   builds pressure in a way you do not like, switch it off at its power
   switch. That is always allowed and loses nothing: the image is on
   the laptop.
5. **No connection to port 2323 before `medewictl machine release` has
   succeeded.** The Wifi chip passes what medewid sends on port 23 on to
   the controller, and the bootloader reads it as menu keys: `MCr`
   typed an `r` (reset) in a session by accident. `MCb` and `MCf` hold
   the keys `b` and `f`, and medewid's power commands `MCe` and `MCE`
   hold `e` and `E`. Release the machine first (step 3), then open the
   session (step 4).
6. **Everything this session writes is private.** The backup and the
   wire log hold the license key. They stay in the gitignored
   `private/` directory.

### What we know, and from where

Two programs are involved, on the two chips of the ito module.

**The Wifi chip (ESP8266)** runs a firmware based on the open-source
[esp-link](https://github.com/jeelabs/esp-link). Port 2323 is esp-link's
"programming port". The module's own web page says so too: based on
esp-link, and port 2323 resets the controller on the first received
character and is then a transparent bridge for flashing. In the stock
source (`serial/serbridge.c`), which the vendor may have changed in
details:

- Connecting does nothing. The first data received resets the
  controller, and the chip holds a "stay in the bootloader" signal for
  as long as the connection lives. That first data is not passed on.
- When the connection closes, the chip releases the signal and resets
  the controller once more. So closing the connection should bring the
  firmware back, whatever state the bootloader is in.
- Port 23 has a trap of the same kind: a connection whose first bytes
  are `0 ` (zero, space) or `?` and a line end also resets the
  controller. medewi's commands all start with `MC`.

**The controller (ATmega1284)** holds the vendor's own "ito bootloader".
It is closed: no source, and the chip is read-protected. All we have is
the ito manual (p. 31, 34):

- After the reset it prints

  ```
  Connected to AVR
  (q)uit or (c)lear (f)lash (e)eprom (r)eset
  (p)ass-through (b)ootloader (s)ignal
  ```

- A command is its letter; the manual says "enter f (and press
  RETURN)". Whether RETURN is needed is not known.
- `e` answers `Waiting for XMODEM-CRC transfer...` and a growing row of
  `C`. It takes "data in hex format (up to 4KB)" within 60 seconds.
- `q` leaves the bootloader; pressing the encoder does the same.
- "If a firmware upgrade fails, just repeat the process."
- The vendor's terminal settings: raw TCP (not Telnet), RETURN sends
  CR+LF, local echo on (so the bootloader does not echo).
- Transfers fail in the Wifi mode STA+AP; use AP or STA.

From the firmware manual: an image only fits the firmware version it
came from (p. 58), and a bad settings checksum resets all settings to
factory defaults (p. 234).

Not known from any source: what the bootloader does with the heater
outputs. Seen since: it refuses a file without an end record (see
below), and nothing is known about other checks.

**Seen on the machine** in the first session (2026-11-30; details in
[machine-behaviour.md](../machine-behaviour.md), "Bootloader port"):

- Before the first byte the port shows the idle banner, like port 23.
- The menu comes 0.3 s after RETURN and repeats about once a second.
  Its text differs a little from the manual's (no "or").
- `e` needs no RETURN and answers `Waiting for XMODEM...`, then one `C`
  a second.
- The transfer of a backup takes 18 s.
- The display is black while the bootloader runs.
- After the transfer the bootloader is silent and does not react to
  `q`, RETURN or the encoder, pressed short or long. Closing the
  connection brings the firmware back at once, like a power-on.
- The image read back afterwards was identical to the one sent. A
  second session the same day sent an image with one edited setting;
  it was stored and accepted.

**Seen on the machine** in the sessions of 2026-12-01:

- The serial line is shared between port 23 and port 2323, in both
  directions. A `q` sent from port 23 reached the bootloader menu.
- `q` from the menu prints `Exit` after 5 ms, and the firmware starts
  0.4 s later. Closing the connection afterwards resets it once more.
- The machine beeps twice, pauses and repeats this from the start of
  the menu until `e` is typed (operator).
- Records are stored before the transfer ends. In both a refused file
  (`BAD FORMAT`) and a cut transfer, the changed bytes were stored.
  They lie in the first 8 blocks. All later blocks equalled what the
  machine already held, so these sessions cannot show whether those
  were written.
- The bootloader waits in silence for a sender that stops (30 s seen).

Tried on a laptop against a local stand-in, not on the machine:

- `socat` and `picocom` send nothing when they connect; with the
  options below the Enter key sends CR+LF, like the vendor's terminal.
- `sx` sends 128-byte blocks with CRC and pads the last one with 0x1A,
  like the vendor's terminal program. A backup file is about 11.5 kB of
  text: 91 blocks.

### Prerequisites

- Machine on, idle, warmed up or not; nobody brewing, no program
  running. Do not start from cold mode if you want to keep it.
- The machine's Wifi mode is AP or STA, not STA+AP.
- Status Monitor and phone apps closed; no other client on port 23
  except medewid, which step 3 releases.
- The license key at hand on paper or in the vendor's mail, in case the
  settings have to be entered again.
- The laptop on mains power and on the same network as the machine,
  with a stable connection (not at the edge of the Wifi).
- In the repo, in `nix develop`, with `MEDEWI_MACHINE_ADDR` set
  (`echo $MEDEWI_MACHINE_ADDR`). The dev shell brings the terminal
  tools: `socat`, `picocom` and `sx` (from `lrzsz`).

  Open two terminals this way, both in the repo's root. Terminal 1 will
  hold the connection and the log, terminal 2 is where you type.

### 1. Fresh backup, checked

medewid still owns the machine for this step.

```sh
D=private/backups
medewictl settings backup --out "$D" --note pre-restore
levabak check "$D"/*_pre-restore.*
```

Go on only if `check` ends with `ok` and exit code 0. A damaged backup
is never restored: take a new one.

### 2. The file to send

The stored backup has LF line ends. A dump saved from a terminal, which
is what the vendor's procedure sends, has CRLF. Send a CRLF copy:

```sh
D=private/backups
W=private/restore-probe/$(date -u +%Y-%m-%dT%H%MZ)
SRC=$(ls "$D"/*_pre-restore.mcm.hex | tail -1)
mkdir -p "$W"
sed 's/$/\r/' "$SRC" > "$W/restore.hex"
levabak check "$W/restore.hex"
levabak diff "$SRC" "$W/restore.hex"
echo "$W"
```

`check` must say `EEPROM ok`, and `diff` must say `EEPROM: no
differences`. `restore.hex` stands alone and has no firmware version in
its name, so some output is fine here: the warning `unpaired mcm file`,
check's `settings not checked: no MCu file` and diff's `settings: not
compared: b has no MCu file`.
The last line prints the session directory; the next steps find it by
themselves (the newest one).

**To change settings**, make the edited image now and send it in place
of the copy. Keep the unedited copy as `orig.hex`: it is the way back.
The example sets the eco timer to 46 minutes. `--set` takes a
setting's path as plain `levabak show` prints it (`Eco/Eco`). Only
settings with a known EEPROM entry can be set, and not those of
confidence "guess"; `levabak show --eeprom` lists those entries with
their confidence (its `name` column is not the path).

```sh
D=private/backups
W=$(ls -d private/restore-probe/*/ | tail -1); W=${W%/}
SRC=$(ls "$D"/*_pre-restore.mcm.hex | tail -1)
mv "$W/restore.hex" "$W/orig.hex"
levabak write --out "$W/edit.mcm.hex" --set 'Eco/Eco=46' "$SRC"
sed 's/$/\r/' "$W/edit.mcm.hex" > "$W/restore.hex"
levabak check "$W/restore.hex"
levabak diff "$SRC" "$W/restore.hex"
```

`write` and `diff` must both show the settings you asked for and the
checksum byte 0x0087, and nothing else. Stop if there is more. The
last line of `diff` is its summary, not a row.

### 3. Release the machine

```sh
medewictl machine release --until=+1h
```

From here on medewid is off the machine. The ops panel shows the
release. Open the session (step 4) only after the release has succeeded
(safety rule 5).

The release ends by itself after the hour. If medewid takes the machine
back while a session is open, its commands reach the bootloader (safety
rule 5). So before every return to step 4, check on the ops panel that
the release still holds for at least 30 minutes. If it does not, run
this step again first.

### 4. Open the session

Terminal 1 holds the TCP connection and logs both directions with
timestamps. `W` is the session directory from step 2; check the path it
prints:

```sh
W=$(ls -d private/restore-probe/*/ | tail -1); W=${W%/}; echo "$W"
MACHINE_HOST=${MEDEWI_MACHINE_ADDR%:*}
socat -x -v PTY,link="$PWD/$W/tty",rawer TCP:"$MACHINE_HOST":2323 2> "$W/wire.log"
```

The variable is called `MACHINE_HOST` and not `HOST`, because zsh sets `HOST`
to the name of the laptop. A session once dialled the laptop itself that
way.

It prints nothing and stays in the foreground. It has sent nothing: the
controller still runs, the display is as before.

Terminal 2 is the keyboard:

```sh
W=$(ls -d private/restore-probe/*/ | tail -1); W=${W%/}; echo "$W"
cd "$W"
picocom --noinit --noreset --echo --omap crcrlf --send-cmd "sx -vv" --logfile screen.log tty
```

picocom says `Terminal ready`, and the banner `$id: leva! (3.2)` scrolls
by once a second: the firmware is still running. Still nothing was
sent. picocom's own keys:
`C-a C-s` sends a file, `C-a C-q` quits. Everything else you type goes
to the bootloader, and you see it because of `--echo`.

Note the wall-clock time of each step below on paper, and what the
machine does: beeps, display, pump, heating lamp.

### 5. Enter the bootloader

Press RETURN once.

Expected: the display goes black, and terminal 2 shows
`Connected to AVR` and the menu line `(q)uit (c)lear (f)lash
(e)eprom (r)eset (p)ass-through (b)ootloader (s)ignal`. The menu line
repeats every second, and the machine beeps twice, pauses and beeps
again until you type `e`. Both are normal.

If nothing appears within 10 s: press nothing more. Go to "No answer
after RETURN" below.

### 6. Send the image

1. Check Caps Lock. Type a lower-case `e`. Do this only after the menu
   has appeared (step 5). An `e` typed first, without a RETURN before
   it, is the first data on the connection: it only resets the
   controller and never reaches the menu. Then no `C` comes and the
   terminal program waits.
2. Expected, at once and without RETURN: `Waiting for XMODEM...`, then
   a row of `C` that grows by one a second.
3. Within 60 s, press `C-a C-s`. picocom asks `*** file:`. Type
   `restore.hex` and press Enter.
4. `sx` counts the bytes it sends and ends with `Transfer complete` and
   `exit status: 0`. It takes about 20 seconds.

Do not type while the transfer runs.

If `sx` ends with `Transfer incomplete`, the terminal shows `BAD
FORMAT`, or no `C` ever appears: go to "The transfer fails" below.

### 7. Leave the bootloader

After a transfer the bootloader prints nothing and does not react to
`q` or RETURN (first session). The way out is to close the connection:

1. Wait 30 s after `Transfer complete`. Type nothing.
2. Quit picocom with `C-a C-q`.
3. Stop socat in terminal 1 with `Ctrl-C`.

Expected: the Wifi chip resets the controller, and the display shows
the normal start-up. Note how long that takes.

If you leave without a transfer, from the menu: type a lower-case `q`.
The bootloader prints `Exit`, and the firmware starts about 0.4 s later
with its greeting (`PID #1` and the help text). Closing the connection
afterwards restarts the controller once more; the greeting comes within
about 1.2 s. Close the connection the same way as above.

### 8. Read back

Watch the machine first: does it heat, which mode is it in, is it back
on the network? Then hand it back to medewid and compare:

```sh
D=private/backups
medewictl machine reclaim
medewictl settings backup --out "$D" --note post-restore
levabak check "$D"/*_post-restore.*
levabak diff "$D"/*_pre-restore.* "$D"/*_post-restore.*
```

`machine reclaim` can fail at first: the controller needs a moment, and medewid
retries every 30 s. Try the backup again after a minute.

Expected: `check` says `ok`; `diff` shows no `setting` row, and `eeprom`
rows only for the counters of the state block, or none at all. That is
the proof that the restore changed nothing. After an edited image:
`diff` shows the settings you set, their bytes and the checksum byte,
as in step 2.

If other settings differ, or the machine shows factory defaults: go to
"The settings are gone" below.

### Afterwards

- Files in `private/restore-probe/<time>/`: `restore.hex`, `wire.log`
  (both directions, hex, timestamps), `screen.log` (what the terminal
  showed). Add your paper notes as `notes.txt`. Nothing of it is
  committed.
- The questions the session should answer (#83):
  - the bootloader's greeting, menu, prompts and line ends;
  - the timing: RETURN to menu, `e` to the first `C`, the pause between
    `C`s, the transfer, `q` to the display coming back, and to the first
    banner on port 23;
  - whether the counters and the test tables survive, and whether the
    bootloader checks the image at all;
  - what the machine does afterwards: heating, mode, Wifi.
- Review `wire.log` like a capture
  ([capture-session.md](capture-session.md), "Sanitization gate"). The
  answers go into `docs/machine-behaviour.md`; a fixture for the
  simulator gets a synthetic image in place of the real one.

## When something goes wrong

Stay calm in every case: the image and the `MCu` text are on the laptop,
and the power switch is always a safe move.

Each section says what to do with `levarestore` and by hand. "Step N"
of `levarestore` means the steps of the first part; the other step
numbers are those of the part "By hand (fallback)". For an apply that
did not end verified, see "An apply is open" in the second part.

### No answer after RETURN (by hand)

The byte may not have arrived, or the menu may be slow. Do not press
RETURN again and again. Wait a full minute, look at the machine. If the
display is unchanged, quit picocom (`C-a C-q`), stop socat, and check
the network (`ping`, then the banner on port 23 via `medewictl
machine reclaim`). Start again at step 3 once the machine answers on port 23.
If the display shows the bootloader but the terminal shows nothing, type
`q` once, quit, and note it: that is a finding too.

### The transfer fails

**With `levarestore`.** The tool ends with `partly written: the image
may be stored in part. Run the same command again now (it asks for the
yes again).` Below it the tool prints the command to run again (with `--wire-log`,
under a new file name). The
bootloader may have stored part of the image, and the
firmware may show factory defaults until the next restore. That is
expected here.

1. Do not reclaim the machine, and do not change settings by hand.
2. Check on the ops panel that the release still holds for at least 15
   more minutes; if not, release again (step 2 of `levarestore`).
3. Run the same command again now (step 3 of `levarestore`); it asks
   for the yes again. It ends with a read-back.
4. If it ends in `partly written` again, or the same failure keeps
   coming, restore the image by hand (below) and keep the messages.

**By hand.** Follow these points for every transfer that does not end
with `Transfer complete`:

1. What you may see: `sx` gives up (`Transfer incomplete`), or the
   terminal shows `BAD FORMAT`, or nothing more happens for a full
   minute. In each case the bootloader may already have stored part of
   the file: records are stored as they arrive (seen for the first
   blocks). Type nothing into the bootloader.
2. Close the connection as in step 7: quit picocom with `C-a C-q`,
   then stop socat in terminal 1 with `Ctrl-C`. If picocom does not
   react, stop socat in terminal 1 first; picocom then ends by itself
   or with `C-a C-q`. The firmware then starts on what is stored. It
   may show factory defaults if the stored image is mixed
   (firmware manual p. 234). That is expected here: do not change
   settings by hand.
3. Do not reclaim the machine. Check that the release still holds
   (step 3). Open a new session (step 4). Press
   RETURN and wait for the menu (step 5). Then type `e` and send the
   unedited file (step 6): at picocom's `*** file:` prompt type
   `orig.hex` if you edited, otherwise `restore.hex`.
4. Then go on with steps 7 and 8. If this transfer fails too, repeat
   from point 2 of this list. If the controller does not come back
   after closing, see the sections below.

What was seen: after a refused file (`BAD FORMAT`) the bootloader was
silent and took no keys. A sender that stopped with the connection held
made the bootloader wait in silence (30 s seen). Closing the connection
after a cut transfer brought the firmware back. What is not known: what
the bootloader does after `sx` sends a cancel. Do not try other files
or other tools.

### The settings are gone

A damaged image makes the firmware reset every setting to factory
defaults (firmware manual p. 234). The machine may then ask for its
license key.

1. Restore again, with the unedited image. With `levarestore`: run
   the same command again (step 3); it asks for the yes again. If you
   sent an edited image, send the fresh backup of step 1 instead. By
   hand: run the whole procedure again from step 3, with `orig.hex` if
   you edited, otherwise `restore.hex`. The bootloader does not live in
   the EEPROM, so it is still there.
2. If the second restore also ends in defaults: stop. Enter the license
   key at the machine, then the settings by hand, reading them from the
   backup: `levabak show "$D"/*_pre-restore.mcu.txt`. Keep the wire
   logs and the messages; they say what the bootloader did with the
   file.

### The controller does not come back after closing

With `levarestore` it looks like this: the tool ends with `sent, but
not verified: no good read-back within ...`, and the display stays
dark or the machine does not answer.

Wait a minute. Then switch the machine off at its power switch, wait
ten seconds, switch it on. The encoder is no help: it did nothing in
the bootloader, pressed short or long.

If it starts normally: with `levarestore`, go to its step 5 and look
at the diff; by hand, go to step 8. After a failed transfer by hand, go
to point 3 of "The transfer fails" instead. If the display stays dark,
connect again by hand (step 4), press RETURN, and note what the
terminal shows.

### medewid does not start: the apply record

medewid keeps the last apply in its database. If it cannot read that
record at start, it does not start: it cannot know whether a transfer
ran. The journal shows an error with `reading the apply record`, and
systemd tries again every few seconds.

1. Stop the service, so it stops trying:

   ```sh
   sudo systemctl stop medewid
   ```

2. Read the record's id and state:

   ```sh
   DB=/var/lib/medewid/medewi.db
   sudo nix shell nixpkgs#sqlite --command sqlite3 -readonly -header -column "$DB" \
     "SELECT apply_id, state, updated FROM apply;"
   ```

3. Look at the machine's settings by hand, in its menu. Does it show
   factory defaults, or ask for the license key? Does the setting of
   the apply show the old or the new value?
4. If the settings are wrong: restore the pre-apply backup of that id
   with `levarestore` (the first part, steps 3 and 4). medewid is
   stopped, so no release is needed. `levarestore` asks for the yes.

   ```sh
   ID=k3f9x2
   D=private/backups
   MACHINE=machine.example:23
   SRC=$(ls "$D"/*_pre-apply-"$ID".mcm.hex | tail -1); echo "$SRC"
   levarestore --machine "$MACHINE" "$SRC"
   ```

   No `pre-apply` file: take the newest backup from before the apply
   that `levabak check` calls `ok`.
5. Copy the database, then remove the record:

   ```sh
   DB=/var/lib/medewid/medewi.db
   sudo nix shell nixpkgs#sqlite --command sqlite3 "$DB" ".backup '$DB.before-apply-delete'"
   sudo nix shell nixpkgs#sqlite --command sqlite3 "$DB" "DELETE FROM apply;"
   ```

6. Start medewid and check the settings:

   ```sh
   D=private/backups
   sudo systemctl start medewid
   medewictl machine status
   medewictl settings backup --out "$D" --note post-repair
   levabak check "$D"/*_post-repair.*
   ```

Keep the journal lines and the copy of the database, and tell the
operator. The copy holds the machine's settings and its license key:
it stays private.

### A wrong key was typed (by hand)

- `E`: the EEPROM is empty. Send the unedited image: `e`, then step 6
  with `orig.hex` if you edited, otherwise `restore.hex`.
- `r`: the bootloader prints `Reset AVR` and is silent from then on
  (seen). Close the connection, wait for the firmware, then start again
  at step 4. An upper-case key did nothing where it was tried (`C`);
  `R` was not tried.
- `c` or `f`: the firmware is gone. Do not improvise. The way back is
  the vendor's firmware update (ito manual p. 31–34) with the 3.2
  firmware file, then this restore. Stop the session and plan that
  calmly.
- Anything else: type nothing more, note the key and what the terminal
  shows, then leave by step 7.

### The connection drops mid-session (by hand)

socat ends, picocom reports the lost tty. If it dropped while a file
was sent, the transfer has failed: go to "The transfer fails", point 2
(socat has ended already).
Otherwise start again at step 4. If the bootloader was already
running, RETURN may only print the menu again.
