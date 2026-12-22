# Runbook: firmware update

The barista updates the leva! firmware on the controller with the
vendor's tool. medewi does not flash and has no part in the flash
itself. It does what comes before and after: a settings backup, a
reference run on the old firmware, a machine that nothing of medewi
touches during the flash, a read-only first contact, the
conformance suite as the gate, and a diff of the settings before and
after.

An agent may help with the medewi steps, each one only when the
barista asks for it. It never helps with the flash (safety rule 1).

What it costs: the controller restarts at least once, so the machine
comes back as after a power-on: it heats, and cold mode is lost. How
long the machine is away during the flash is not known; note it the
first time. The update may reset every setting; then the license key
and the settings are entered again by hand. Plan a morning in which
nobody needs coffee. Read the whole runbook once before you start,
and section 5 ("If something is wrong") twice.

This runbook covers the controller's firmware (leva!). The Wifi chip
has a firmware of its own (`docs/machine-behaviour.md`, "Web interface
of the Wifi chip"); an update of that one is not covered here.

## When and why

Rarely: when a new release has something the barista wants. An update
can change three things medewi depends on, and none of them is known
before:

- **The protocol and its XML.** The Status-Monitor XML ships with the
  release ([deployment.md](../deployment.md), "Files"). A new XML name
  stops medewid's reports until medewid has the new file; a new report
  layout breaks decoding. The commands medewi sends (`CLAUDE.md`, the
  read-only whitelist) are known for 3.2 only.
- **The EEPROM layout.** medewi knows the layout for firmware 3.2 only
  (`levabak layout`). An image only fits the firmware version it came
  from (firmware manual p. 58, [decision 0007](../decisions/0007-settings-write-mechanisms.md)).
  On a firmware without a known layout `medewictl settings apply` and the machine
  reads are refused, and `levarestore` refuses every image made on
  another version.
- **The settings.** Whether an update keeps them is not known; plan for
  a reset of all of them. The license key is one of them
  ([decision 0008](../decisions/0008-manual-restore-probe.md)).

So before the flash: a fresh backup, checked, and a record of what the
old firmware said and did. After it: the same records again, and a
comparison.

## Safety rules (read first)

1. **The flash is the barista's.** She runs the vendor's tool and
   follows the vendor's instructions. An agent does not flash, does not
   run the vendor's tool, never connects to port 2323, and never types
   into the bootloader by any means. It sends nothing to the Wifi chip's
   web interface (port 80) but GET requests: its POST endpoints reset the
   controller and change Wifi settings
   ([machine-behaviour.md](../machine-behaviour.md), "Web interface of the
   Wifi chip"). If the vendor's instructions use the web interface, the
   barista does that herself.
2. **Nothing of medewi on the line during the flash.** Port 23 and port
   2323 share the controller's serial line, in both directions, and a
   single lower-case byte from port 23 is a bootloader menu key: an `MCr`
   from medewid once typed `r`, `Reset AVR`
   ([machine-behaviour.md](../machine-behaviour.md), "Bootloader port
   (2323)", "The line is shared"). A backup sends `MCb` and `MCf`: `b` and
   `f` are menu keys too, and `f` erases the firmware. So medewid is
   released and stopped (section 2), and no `levacap`, `levarestore`,
   `medewictl settings backup` or `medewictl settings apply` runs until the flash is over.
3. **No old image onto the new firmware.** Not with `levarestore`, not
   with `medewictl settings apply`, not by hand, until a layout for the new
   firmware is known (step 4.6).
4. **Backups and captures are private.** They hold the license key. They
   stay in the gitignored `private/` directory and are never committed.
   The vendor's XML and help text are not committed either.
5. **The hard rules of `CLAUDE.md` hold throughout.** An agent contacts
   the machine only when the barista asks, and asks before every
   `levarestore` run and every `medewictl settings apply --confirm`, `--retry` or
   `--rollback`.

## Prerequisites

- The new release at hand: the firmware file, its Status-Monitor XML and
  the vendor's instructions for the update. The barista keeps them with
  the vendor's manuals, outside the repository.
- The old release at hand as well: its firmware file and its XML. It is
  the way back (section 5).
- The license key on paper or in the vendor's mail, in case the
  settings are reset.
- Machine on, idle; nobody brewing, no program running. Status Monitor
  and phone apps closed.
- The laptop in the repo's root, in `nix develop`, with
  `MEDEWI_MACHINE_ADDR` and `MEDEWI_XML_PATH` set (`.envrc`, see the
  README's Configuration section) and `medewictl` set up for medewid.
  ssh access to brewhost with `sudo`.
- No apply open: `medewictl settings apply --status` shows `no apply` or a
  `closed` apply. An open apply holds images for the old firmware; close
  it first ([eeprom-restore.md](eeprom-restore.md), "An apply is open").

## 1. Before the flash

### 1.1 medewid's state

```sh
medewictl machine status
medewictl settings apply --status
```

Expected: `connected: true`, `spec_ok: true`, `released_until: none`,
the `firmware:` line with the version running now, and no apply open.
medewid holds the machine for steps 1.2 and 1.3.

### 1.2 Fresh backup, checked

```sh
D=private/backups
medewictl settings backup --out "$D" --note pre-flash
levabak check "$D"/*_pre-flash.*
```

Go on only if `check` ends with `ok` and exit code 0; otherwise take a
new one. This backup is the record of every setting on the old firmware.
Its file names carry the old firmware version.

### 1.3 Note the firmware and the XML

```sh
OLD_FW=$(medewictl machine status | sed -n 's/^firmware: //p'); echo "$OLD_FW"
echo "$MEDEWI_XML_PATH"
```

Write both down. The base name of the XML file (without `.xml`) is the
machine's `MC?` answer today. The raw log on brewhost keeps the last
seven days on the old firmware; to keep a shot or an idle stretch as a
baseline for longer, cut it out with `levalog extract` into `private/`
([capture-session.md](capture-session.md), "Fixture from the raw log").

### 1.4 The reference: conformance on the old firmware

The conformance runs need the machine to themselves. Release it from
medewid for long enough to cover the whole update, up to the gate
(section 2 says why the release alone is not enough for the flash):

```sh
medewictl machine release --until=+4h
```

Then, in the repo, on the old firmware:

```sh
OLD_FW=3.2   # the version from step 1.3
go run ./cmd/levacap conform --max readonly
go run ./cmd/levacap conform --max stream
go run ./cmd/levacap capture --commands --out "private/preflash-$OLD_FW"
```

Each `conform` asks `machine idle, nobody brewing? [y/N]`. Expected: one
line per check, every one `ok`, exit code 0. `--max stream` decodes
reports against the XML behind `MEDEWI_XML_PATH`. The capture sends the
whitelist commands once each and keeps the old firmware's banner, `MC?`
name, help text and dumps in `private/preflash-$OLD_FW`
([capture-session.md](capture-session.md), section 2). It refuses to
overwrite an existing capture: pick another directory then.

If a check fails here, on the firmware that has run for months: stop
and find out why first. The gate after the flash means nothing without
a reference that passed.

## 2. Free the machine: release, then stop medewid

The release from step 1.4 holds. Now stop the service as well:

```sh
ssh -t brewhost 'sudo systemctl stop medewid; systemctl is-active medewid'
```

Expected: `inactive`. The alert `MedewidDown` goes off after five
minutes if you set it up ([deployment.md](../deployment.md), "Suggested
alerts"); that is expected until step 4.4.

**Why both, and why the release alone is not enough.** A release ends
at its time by itself, and the length of a flash is not known.
medewid then dials again at once (`daemon/release.go`, the loop in
`daemon/daemon.go`). If it sees the idle banner, it sends `MC?` and,
when the XML name matches, `MCr` (`daemon/daemon.go`). Without
a banner it sends `MC ` if the line shows report records or display
frames, and nothing otherwise (`daemon/daemon.go`). So a
release that runs out while the bootloader is up stays quiet as long as
the bootloader shows no banner. But if the firmware comes up between
two steps of the vendor's procedure, or the barista restarts a step,
medewid takes the machine and sends commands on the shared line, and an
`MCr` that reaches the bootloader menu types `r`. A stopped service
sends nothing, whatever the clock says.

The release comes first for two reasons. A stop of a medewid that holds
the machine sends a last `MC ` on the way out; a released medewid sends
nothing, not even at startup or shutdown
([architecture.md](../architecture.md), "Releasing the machine"). And
the release is stored in medewid's database: if brewhost reboots, or a
`nixos-rebuild switch` starts medewid during the flash, medewid still
stays off the machine until the release ends.

A stop waits for a running bootloader session of an apply
([deployment.md](../deployment.md), "Changing settings with `medewictl
settings apply`"). With no apply open (Prerequisites) there is none.

## 3. The flash

The barista flashes the new firmware with the vendor's tool, following
the vendor's instructions for this release, exactly as written there.
This runbook does not repeat them: they belong to the vendor and change
with the release.

What medewi knows about the machine during a flash is little: the
vendor's flash uses the controller's bootloader, the one behind port
2323 (the restore runbook, "By hand (fallback)", lists what the vendor
documents of it). What the machine does during a flash, how long it
takes, and whether the update keeps the settings are not known. Note on
paper, with the wall-clock time: each step of the vendor's procedure,
what the display shows, beeps, the heating, and when the machine is
back. These notes go into `docs/machine-behaviour.md` afterwards
(section 6).

During the flash:

- Nothing of medewi runs against the machine (safety rule 2). The
  laptop's terminals with `nix develop` stay idle.
- An agent does nothing that reaches the machine, and does not operate
  the vendor's tool or any terminal connected to the machine (safety
  rule 1).
- If the vendor's tool or the machine shows something the vendor's
  instructions do not describe: stop and go to section 5. Do not try
  other keys or other tools.

## 4. After the flash

medewid stays stopped until step 4.4.

### 4.1 Look at the machine

Does the display show the normal start-up? Does it heat? Does it ask
for the license key, or show factory defaults in the menu? Is it back
on the network? A machine that asks for the license key has lost its
settings: enter the key at the machine first (vendor's instructions),
then go on here; the settings come back in step 4.6.

### 4.2 First contact, read-only

Still with the old XML behind `MEDEWI_XML_PATH`:

```sh
go run ./cmd/levacap conform --max readonly
```

It waits for the banner, then sends `MCh` and `MC?`, nothing else.
What the lines mean:

- `banner` `failed: no $id banner within 5s`: the firmware does not show
  its banner. Send nothing more; go to section 5.
- `help` `failed: MCh output does not mention ...`: the new firmware's
  command list differs from what medewi expects. Stop: medewi's commands
  may not mean what they meant on the old firmware. Open an issue and
  keep medewid stopped.
- `xml-name` `failed: machine reports XML "NEW" but loaded spec is
  "OLD" ...`: the release brings a new XML. Expected after most updates;
  the name in the first quotes is the base name the new XML file must
  have. `ok` means the name did not change.

`conform` reads the help text but does not print it, and its `help`
check only looks for `MCu` and `MCr` in it. So at this point nobody has
read what the new firmware says about the other commands. Read it now,
before the capture below sends the dumps and the rest:

```sh
go run ./cmd/levacap help-text | less
```

It waits for the banner, sends `MCh` alone and prints the reply. If the
machine swallows `MCh`, it asks again, at most three times, but only
after 2 s without output, so never into a reply that came late. The
text is the vendor's: read it on screen, do not save it under a
committed path. Are `MCu`, `MCm`, `MCb`, `MCf`, `MCr`, `MC `, `MC?` and
`MC@` still there, with the same meaning? If not, stop as for a failed
`help` above. The next command sends all of them once: `MCh`, `MC?`,
then the dumps `MCu` and `MCm`, then `MCb` and `MCf`. If the help text
leaves a doubt about any of them, read the new release's notes and
manual first; the barista decides whether to go on.

Then record what the new firmware says, as in step 1.4:

```sh
NEW_FW=3.3   # the version in the new banner; see below
go run ./cmd/levacap capture --commands --out "private/postflash-$NEW_FW"
levalog summary "private/preflash-$OLD_FW" "private/postflash-$NEW_FW"
levalog events --event banner,reply "private/postflash-$NEW_FW"
```

`levalog summary` names the firmware and the XML of each capture: take
`NEW_FW` from the second one (the example value is a guess) and, if it
differs, run the capture again into the right directory name. `events`
prints the banner and the help text of `MCh` (the dumps are replaced by
`dump redacted`). Compare the help text with the same output for
`private/preflash-$OLD_FW`, by eye, for changes beyond the commands
checked above.

**The firmware version did not change.** If the new banner shows the
same version as before, medewi's tools cannot tell the two firmwares
apart: `levarestore` and `medewictl settings apply` would take images and the
layout of the old one. Treat it as a new firmware all the same until
step 4.6 shows that the layout holds.

### 4.3 The new XML, and the gate

The new XML file keeps the base name the machine names in `MC?`
(`XML=NAME` → `NAME.xml`; [deployment.md](../deployment.md), "Files").
Copy it next to the old one, outside the repository, and keep both: old
raw logs and captures still need the old one. If you use the vendor's
Status Monitor, give it the new XML too (vendor's instructions).

On the laptop, point `MEDEWI_XML_PATH` at the new file (edit `.envrc`,
then `direnv allow`), check, and run the gate:

```sh
echo "$MEDEWI_XML_PATH"
go run ./cmd/levacap conform --max readonly
go run ./cmd/levacap conform --max stream
MEDEWI_MACHINE_CONFIRM=1 go test -count=1 -run TestMachineConformance -v ./conformance/
```

Each `conform` asks `machine idle, nobody brewing? [y/N]`; the test
asks nothing (both variables set is its yes). This is the
firmware-flash gate: every check `ok`, the test `PASS`, exit code 0.
`--max stream` starts the report stream, decodes three reports with the
new XML and stops the stream again. `-count=1` makes sure `go test`
really contacts the machine and does not print a cached result.

Compare the result with the reference of step 1.4. A check that passed
on the old firmware and fails now: go to section 5. Do not start medewid
with reports on a firmware whose reports do not decode.

### 4.4 medewid back, with the new XML

On brewhost, put the new XML in place
([deployment.md](../deployment.md), "Files": root-owned `0600`, outside
the Nix store) and point the module at it in the host configuration:

```nix
services.medewid.xmlFile = "/etc/medewid/leva!-NEWID.xml";   # the base name the machine names in MC?
```

```sh
ssh -t brewhost 'sudo nixos-rebuild switch; sudo systemctl start medewid; systemctl is-active medewid'
```

Expected: `active`. The release of step 1.4 may still hold: then
medewid starts without touching the machine. Hand it back:

```sh
medewictl machine reclaim
medewictl machine status
```

After `machine reclaim` medewid dials at once. Expected after a few seconds: `connected: true`, `spec_ok: true`,
`firmware:` with the new version, `released_until: none`. In the
journal (`journalctl -u medewid`): `medewid serving … spec=NAME` with
the new name, `connected … firmware=NEW`, `reports started`. A line
`machine XML does not match the loaded spec; not starting reports`
means the XML file's name is wrong: medewid holds the connection, sends
nothing more and refuses power, backup and apply requests until it has
the right file.

For old raw logs on brewhost, keep both XML files in one directory and
give it to `levalog`: `sudo levalog --xml DIR …` reads each session with
the XML it names ([deployment.md](../deployment.md), "Switch and
verify").

### 4.5 New backup, compared with the old

```sh
D=private/backups
medewictl settings backup --out "$D" --note post-flash
levabak check "$D"/*_post-flash.*
OLD=$(ls "$D"/*_pre-flash.mcu.txt | tail -1); echo "$OLD"
NEW=$(ls "$D"/*_post-flash.mcu.txt | tail -1); echo "$NEW"
levabak diff --section setting --limit 0 "$OLD" "$NEW"
levabak diff --section eeprom --limit 0 "$OLD" "$NEW"
```

`check` should say `ok`. On a firmware without a known layout it says
`settings ok, EEPROM ok; not checked against each other: no layout for
firmware V` instead: the two dumps are whole, but medewi cannot check
one against the other. That is expected here.

Read the settings diff first. It compares the menu as the firmware
prints it (`MCu`) and needs no layout. Rows `section only in A` or `only
in B` are menus or settings that the update removed, added or renamed.
Changed values are what the update changed or reset. If it reset
everything, the diff is long: enter the settings at the machine by hand,
reading them from the old backup (`levabak show "$OLD"`), and take
another backup afterwards. Do not restore the old image (safety rule 3).

The EEPROM diff compares the raw images. With two firmware versions it
warns `firmware differs (OLD, NEW): using OLD for the layout`: the names
in its `note` column come from the old firmware's layout and may be
wrong for the new one. Read it as changed bytes, not as named settings.

Keep both backups: the pair is the record of what the update did.

### 4.6 The EEPROM layout

```sh
NEW_FW=3.3   # the version from step 4.2
levabak --firmware "$NEW_FW" layout
```

`no layout for firmware ...` (exit 1) means medewi does not know where
the new firmware keeps its settings. Then, until a layout exists:

- `medewictl settings apply` refuses every plan (`no layout for this firmware`).
- Machine reads (`medewictl machine read`, and the one after each
  backup) are refused with `no layout for firmware ...`; the profile
  library keeps the last read from the old firmware.
- `levarestore` refuses every backup made on the old firmware (`The
  machine runs firmware ..., the image is for firmware ....`). A backup
  made on the new firmware it sends, with the warning `no layout for
  firmware ...: the settings were not checked against the image`.
- `levabak` shows changed EEPROM bytes raw, without names.

Do not restore an image made on the old firmware onto the new one, also
not by hand: the bytes would land where the new firmware may keep
other settings. If the settings checksum no longer fits, the firmware
resets every setting to factory defaults (firmware manual p. 234); if
it happens to fit, the firmware reads the old bytes as whatever it
keeps there now, and nothing warns.
The tools refuse it because the versions differ; when the version did
not change, only this rule stops it.

A layout for the new firmware is code work (`backup/`, by diffing
backups as in [decision 0007](../decisions/0007-settings-write-mechanisms.md)),
in its own issue and pull request; section 6.

### 4.7 What to watch

For the first days on the new firmware:

- Reports decode: `medewi_decode_errors_total` does not grow
  (`MedewidDecodeErrors`), `medewi_spec_mismatch` is 0. The journal at
  medewid's start has no `spec lacks field; its value stays unknown`; a
  field the new XML lacks or renamed shows up there.
- The panel shows temperature, setpoint and mode; a flush and a shot are
  recorded (`medewictl brew list --limit 5`) with sensible curves
  (`medewictl brew show ID`).
- The machine's own behaviour: READY, eco, standby, programs. The facts
  in [machine-behaviour.md](../machine-behaviour.md) were seen on 3.2; a
  difference is a finding for section 6.
- `levalog summary` over the raw logs since the update names the new
  firmware and XML for every session.

## 5. If something is wrong

Stay calm: the pre-flash backup and the old firmware file are at hand,
and the power switch at the machine is always a safe move.

- **The flash fails, or the vendor's tool reports an error.** The
  vendor's instructions apply. The vendor's manual advises repeating a
  failed upgrade (quoted in [eeprom-restore.md](eeprom-restore.md), "What
  we know, and from where"). Nothing of medewi helps here.
- **The machine does not come back** (display dark, no banner, `conform`
  stops at `banner`). Send nothing more from medewi. Switch the machine
  off at its power switch, wait ten seconds, switch it on. If it still
  does not start: the vendor's instructions, with the barista. A
  connection problem without a flash behind it:
  [troubleshoot-connection.md](troubleshoot-connection.md).
- **The settings are gone** (factory defaults, the license key asked).
  Enter the key at the machine, then the settings by hand from the
  pre-flash backup (`levabak show`), then take a new backup (step 4.5).
  Not by restoring the old image (step 4.6).
- **The gate fails** (step 4.3), or the help text lost commands medewi
  uses (step 4.2). Keep medewid stopped, or released if it already runs.
  Keep the output and open an issue: medewi needs a change for this
  firmware first.
- **The new firmware is unusable for this machine.** The way back is
  the old firmware, flashed with the vendor's tool from the old release;
  whether the vendor's tool allows going back is not known (vendor's
  instructions). Then the machine runs the old version again, the
  pre-flash backup fits it, and `levarestore` can put it back
  ([eeprom-restore.md](eeprom-restore.md), "With `levarestore`", with
  the barista's yes). Then the gate of step 4.3 with the old XML, and
  medewid with the old XML.
- **A wrong key reached the bootloader** (a medewi command on the line, a
  key typed by mistake). [eeprom-restore.md](eeprom-restore.md), "A wrong
  key was typed" has what each key does; `c` or `f` means the firmware is
  gone and the vendor's flash is the only way back.

Stop and do not improvise when the vendor's tool, the bootloader or the
machine does something that neither the vendor's instructions nor this
runbook describe. Note what you see, leave the machine on its last good
state (or off), and decide later, calmly. An agent stops at that point
and asks the barista.

## 6. Update the repository afterwards

What the update showed goes into the repository in its own pull request
(one per unit of work). Nothing private: no dumps, no license key, no
vendor XML or help text, no host names.

- **Captures and fixtures.** Record the new firmware's idle stream, a
  warm-up and a shot ([capture-session.md](capture-session.md), section
  2), review them (section 3, the sanitization gate) and add them as
  fixtures. The simulator's default banner (`cmd/levasim`) and the
  synthetic fixtures name 3.2.
- **Machine facts.** [machine-behaviour.md](../machine-behaviour.md) and
  the "Empirical machine facts" of `CLAUDE.md` were seen on 3.2: the
  banner `$id: leva! (3.2)`, the 289-byte report lines and their
  offsets, the pump marker in byte 2, the `~ HH}` checksum, the `MCm`
  form ending in `:00000001F`, the profile slots at 0x04FF, the eco
  setpoint drop. Check each against the new captures and note the
  firmware each fact was seen on. Add what this runbook asked you to
  note: the flash's steps and times, and whether the settings survived.
- **The layout.** A table for the new firmware in `backup/`
  (`LayoutFor`, today 3.2 only; the profile and dose decoding in
  `backup/machine.go` is bound to 3.2 too), found by diffing backups,
  with tests first. Until it is merged, apply and machine reads stay
  refused on the new firmware.
- **The documents.** The XML name and banner in
  [capture-session.md](capture-session.md) ("What the machine does") and
  the examples that name 3.2 where they claim to show the machine as it
  is. Then this runbook: correct whatever the update showed to be
  different.
