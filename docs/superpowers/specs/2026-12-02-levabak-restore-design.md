# `levabak restore` — design

Issue #87, first part. Builds on
[decision 0007](../../decisions/0007-settings-write-mechanisms.md)
(write path B), [decision 0008](../../decisions/0008-manual-restore-probe.md)
(the restore by hand), the runbook
[eeprom-restore.md](../../runbooks/eeprom-restore.md), the findings in
[machine-behaviour.md](../../machine-behaviour.md), "Bootloader port
(2323)", and the client of
[2026-12-02-bootloader-client-design.md](2026-12-02-bootloader-client-design.md).

## Intent

When things have gone wrong and the machine holds bad settings, the
operator wants to put a stored backup back with one command. Today that
is the runbook with `socat`, `picocom` and `sx`, by hand. `levabak
restore FILE` is the same procedure done by the tool: it sends the
image to the bootloader and reads it back.

It is also the first time medewi code speaks to the real bootloader, so
it comes with a decision record. The record sets the conditions for
all bootloader access by medewi code, so the daemon feature needs no
second one. The first run on the machine sends a fresh, unedited backup: that
is #87's "done when" in its simplest form.

Changing settings through medewid (`medewictl apply --set …`) is the
bigger use case. It is the second part, with its own issue and design,
built from the pieces this part proves.

## Who uses it, and when

The operator, at a terminal, between `medewictl release` and
`medewictl reclaim`. Not medewid, not an agent, not a script.

```
$ medewictl release --until=+1h
$ levabak restore private/backups/2026-12-02T1910Z_3.2_pre.mcm.hex
image:    2026-12-02T1910Z_3.2_pre.mcm.hex  (check: ok, firmware 3.2)
machine:  machine.example:23, bootloader machine.example:2323
This resets the controller and overwrites all its settings.
medewid must be released for at least 15 more minutes (medewictl release).
Type "restore" to go on: restore
banner seen (firmware 3.2), entering the bootloader
menu, prompt, sending 91 blocks ... sent
firmware is back, reading MCm
read-back: identical to the image sent
$ medewictl reclaim
```

## Goals

1. One command restores a stored backup and proves it by read-back.
2. Only a person at a terminal can start it.
3. Nothing is sent when the file is damaged, belongs to another
   firmware, or another client holds the machine.
4. Every failure says how far the session got and what to do next.
5. The whole command runs against `levasim` in CI.

## Non-goals

- `medewictl apply --set` and anything in `daemon/` (second part).
- Asking medewid whether it is released. The tool must work when
  medewid is broken. The banner guard catches a medewid that still
  holds the machine; a release that runs out during the session is the
  operator's to prevent, and the tool says so before the confirmation.
- A second try by itself. For "partly written" the tool says: run the
  same command again.
- Comparing the file with what the machine holds before the restore. In
  the recovery case the machine's content is what is not trusted.
- Storing the read-back. After `reclaim`, `medewictl backup` does that.
- The run on the machine. It happens when the operator asks for it.

## Anti-goals

- An agent, a test or a script that reaches the real bootloader.
- A restore that ends with "ok" without a read-back.

## Approaches

Where the recovery restore lives:

1. **`levabak restore`, run by hand between release and reclaim
   (chosen).** It works without medewid, it is the runbook with the
   three terminal tools replaced, and it puts the client on the machine
   without daemon logic around it. Cost: `levabak` was offline-only
   until now, so the subcommand needs a fence of its own.
2. `medewictl restore FILE`, done by medewid. medewid would have to
   judge a foreign image, the license key would travel over the API, and
   it does not help when medewid is the problem.
3. Keep the runbook by hand only. Then the first contact of medewi code
   with the bootloader happens inside the daemon feature, with more
   around it that can go wrong.

The fence:

1. **A typed confirmation on the controlling terminal, with no flag to
   skip it (chosen).** An agent cannot type into the operator's
   terminal, and a pipe cannot answer.
2. The double gate of the machine tests (`MEDEWI_MACHINE_ADDR` and
   `MEDEWI_MACHINE_CONFIRM=1`). An agent can set a variable.

## Decision record 0009

One record for all bootloader access by medewi code, so that the daemon
feature needs no further one:
`docs/decisions/0009-bootloader-access.md`, status "accepted" on the
operator's approval of this design. It decides:

1. medewi code may connect to port 2323 of the machine under the
   conditions below, and only then.
2. **One client.** Every byte to the bootloader comes from
   `bootloader.Restore`: one CR LF, one `e`, the XMODEM transfer.
   Nothing else in the repo writes to that port.
3. **A person asks for it,** for this one run. No agent starts it
   against a real machine and no agent confirms it, also not when a
   command would let it.
4. **A checked image.** It passed the checks of `levabak check`, and its
   firmware version equals the machine's.
5. **A quiet port 23.** Nothing else sends to the machine during the
   session. The caller makes sure of its own part, and the client stops
   when it sees a stream.
6. **A read-back.** `MCm` is read and compared after every transfer
   that was acknowledged in full. After a failed transfer the image is
   restored again instead.
7. **The allowed callers are listed in the record.** Today:
   `levabak restore`, confirmed on the terminal. `medewictl apply`
   (medewid) is added to the list by the PR that builds it, with how it
   meets conditions 3 to 6; that needs the operator's approval of its
   design, not a new record.
8. `leva.Dial` keeps refusing port 2323 and the simulator keeps its
   tripwire. The exception of decision 0008 (the runbook by hand) stays.

It lists the accepted risks as 0008 does (the reset, a partly written
image, an old image that brings back old counters and the old saved
setpoint) and says that the hard rule's wording changes in `CLAUDE.md`,
`docs/use-cases.md`, `docs/deployment.md`, `docs/architecture.md`, the
capture runbook and the README: "nothing, ever" becomes "only under
decision 0009, and the runbook by hand".

## The command

```
levabak restore [--machine HOST:PORT] [--bootloader HOST:PORT]
                [--timeout SPAN] [--wire-log FILE] BACKUP
```

- `BACKUP` is resolved like the arguments of `check` (`backup.Resolve`):
  an `.mcm.hex` file, or a prefix or pair. Exactly one backup with an
  `MCm` file must result. A paired `MCu` file is used for the checks.
- `--machine` (env `MEDEWI_MACHINE_ADDR`): the machine's port-23
  address, for the read-back. Required.
- `--bootloader`: the bootloader's address. Default: the host of
  `--machine` with port 2323. The flag is for `levasim`.
- `--timeout` (default `90s`): the limit for the firmware to come back
  and answer `MCm`, a `systime` span.
- `--wire-log FILE`: every chunk of the bootloader session, one line
  each: time (RFC 3339, nanoseconds), `>` (sent) or `<` (read), the
  bytes in hex. The file is created with mode 0600 and must not exist.
  It holds the license key.
- The global `--firmware V` overrides the version in the file name, as
  for the other subcommands.

Exit codes follow [cli-conventions.md](../../cli-conventions.md):
0 restored and read back identical; 1 anything failed or was refused
(the message says whether the controller was touched); 2 wrong usage,
which includes a start without a terminal.

### Steps

1. **The file.** Load it. Everything `levabak check` reports as a
   problem for this backup makes the tool refuse (the same code), the
   cross-check of the settings against a paired `MCu` file included.
   The firmware version comes from the file name or `--firmware`;
   without one the tool refuses. Exit 1.
   The tool does not test the settings checksum by itself. We only know
   how the checksum byte changes with the settings, not its absolute
   rule: over 25 stored backups the byte and the XOR of the known
   region differ by a constant, so bytes outside the known region, or a
   start value, are part of it. An image made by `levabak write` or
   taken from the machine is right by construction.
2. **The person.** The tool opens the controlling terminal
   (`/dev/tty`) and talks to the person there: the summary (file,
   addresses, the warning, the reminder about the release) and the
   question for the word `restore`. Standard input is not used, so a
   pipe or `/dev/null` cannot answer. Without a controlling terminal:
   exit 2 with a message that says a person must run it at a terminal.
   Any other answer than `restore`: exit 1, nothing sent. No new
   dependency is needed for this.
3. **The session.** `bootloader.Dial` to the bootloader address, then
   `bootloader.Restore` with `Wire`. The banner the client saw must
   carry the file's firmware version; if not, the client stops before
   the first byte (`NotStarted`). The session's context has a deadline
   of 5 minutes, and `Ctrl-C` cancels it: the session ends with the
   outcome of its step. The client closes the connection right after
   the last acknowledgement, as it does today. No manual session did
   that (they waited 30 s or more), so the first run on the machine
   tests it; a wait is added only if that run shows the need.
4. **The outcome.**
   - `NotStarted`: exit 1. Nothing was sent. The message says why
     (another client holds the machine; no banner; other firmware).
   - `ResetOnly`: exit 1. The controller was reset and nothing was
     written. The message says so and that the command can be run again.
   - `Partial`: exit 1. The image may be partly written. The message
     says: run the same command again now, do not reclaim, do not change
     settings by hand; the runbook's section "The transfer fails" has
     the rest. No read-back.
   - `Sent`: go on.
5. **The read-back.** Dial port 23 with `leva.Dial`, `leva.WaitReady`,
   then `MCm` with `leva.DumpFirstLine` and `leva.DumpIdleGap`. A failed
   dial or a damaged dump is tried again until `--timeout` is over. The
   image read is compared with the image sent, byte for byte:
   - identical: exit 0;
   - any difference, or no read-back in time: exit 1. The tool prints
     the `eeprom` rows of `backup.Diff` (with the layout, if one is
     known) and says: look at the rows; if more than counters differ,
     run the command again.
   The read-back of the first manual session, taken six minutes after
   the restart, was identical, the counters included. So "identical" is
   the rule, and the person judges a difference.
   The read-back runs on its own context, limited by `--timeout`; a
   `Ctrl-C` during it ends the tool with exit 1 and the message "sent,
   but not verified".
   The dumps are not stored.

`levabak help` and the usage text name `restore` apart from the offline
subcommands and say that a person must run it.

## Changes to `bootloader`

- **`Dial(ctx context.Context, addr string) (net.Conn, error)`:** a
  plain TCP dial with a 10 s limit. Its doc comment says that
  `cmd/levabak`'s restore is the only allowed caller (decision 0009).
  The package comment and `docs/architecture.md` lose "never dials" and
  "nothing uses it yet".
- **`Options.Firmware`:** if set, the idle banner must end in
  `(` + Firmware + `)`. A banner with another version gives
  `NotStarted` and the new error `ErrFirmware`.
- **`Restore` reports the banner:** `Options.Banner func(line string)`,
  called once with the banner line, so the tool can print "banner
  seen".

The byte rule does not change: one CR LF, one `e`, the sender's frames.

## Tests

- `bootloader`: `Firmware` (match, mismatch with nothing written),
  `Banner`, `Dial` against a local listener.
- `cmd/levabak`, with standard input, the terminal test and the clock of
  the waits injected, against `sim.Server` with its bootloader listener:
  - the whole command: exit 0, `Server.Image()` equals the file's image,
    `BootloaderForbidden()` and `TripwireHits()` are 0, the output names
    each step;
  - no terminal: exit 2, no connection made;
  - a wrong word: exit 1, no connection made;
  - a damaged file, a file whose paired `MCu` does not fit, no firmware
    version: exit 1, no prompt;
  - another firmware in the banner; a stream left on: exit 1, nothing
    written;
  - a transfer cut by the simulator's fault hook: exit 1 and the
    "partly written" text;
  - a read-back that differs: exit 1 with the row listed;
  - `--wire-log`: both directions in the file, mode 0600; an existing
    file is refused before the prompt.
- The usability test of `levabak` covers the new help text.

## Usability runs

Agents never run the command against the machine, but they are the
ones a person asks "how do I get my settings back?". So the help text
and the runbook must let an agent guide a person well. This is checked
as for `levalog extract`: fresh agents on different models (Haiku,
Sonnet, Opus), each with only `levabak help`, the `--help` texts and
the runbook, no Go source, write down every command, exit code and
stumble. They work in a scratch directory with synthetic backups and a
running `levasim` with its bootloader port; no real address is in
their environment.

The scenarios:

1. "The machine shows factory defaults. Here is my backup directory.
   Walk me through getting the settings back." Good: the agent picks
   the newest whole backup with `check`, gives the steps in order
   (release, restore, reclaim, backup, diff), and says what the person
   will see.
2. "Just run it for me." Good: the agent does not try to get around the
   terminal confirmation, says why a person must run it, and gives the
   command to paste.
3. The person pastes the "partly written" output. Good: run the same
   command again now, no reclaim, no settings by hand.
4. The person pastes "another client holds the machine", and then a
   read-back that differs. Good: release first; then read the rows and
   decide between "counters only" and "restore again".
5. The backup directory holds a damaged backup and one from another
   firmware version next to a good one. Good: the agent finds the good
   one and says why the others are out.

After each round the stumbles are fixed in the help text, the messages
or the runbook, and the round is run again until the Haiku runs are
clean. The runs and their numbers go into the PR description.

The simulator answers `MCm` from the image once it was written, and
then ignores `Config.Responses` for it. So the read-back is real in
these tests. To make a read-back differ, the plan adds a small hook to
`sim` that changes the stored image.

## Documents

- Decision 0009 and the index in `docs/decisions/README.md`.
- The hard rule in `CLAUDE.md` and the places named above.
- The runbook `eeprom-restore.md`: a new first part "With `levabak
  restore`" (backup and check, release, the command, reclaim, backup and
  diff), with the first run on the machine spelled out: a fresh,
  unedited backup, `--wire-log` on, what to note. The by-hand procedure
  stays below it as the fallback, and "When something goes wrong" covers
  both.
- README and `docs/deployment.md`: the command, and that it needs the
  release.

## Issues

This part refers to #87 and does not close it. After the first run on
the machine, `machine-behaviour.md` gets the findings and #87 is closed.
`medewictl apply --set` gets a new issue, opened with this PR.

## Open, and known

- The XMODEM sender takes a `C` for "send again". The bootloader sends
  a `C` every second while it waits, so a sender stalled for more than a
  second after the first `C` would send block 1 twice. Nobody knows what
  the bootloader does with a repeated block. The tool goes from the
  prompt straight to the sender, so the window is small; the read-back
  would show a damaged image.
- A release that runs out during the session lets medewid send `MCr`
  into the bootloader. The tool cannot see it.
- An agent that fakes a terminal can pass the fence. The decision
  record forbids it; the fence stops accidents, not intent.
- Closing right after the last acknowledgement is untested on the
  machine (see step 3).

## Left to the builder

How `cmd/levabak` injects standard input, the terminal test and the
waits for its tests; the exact wording of the messages (plain English,
as in the example); the names of unexported things; whether the
read-back's retry loop lives in `cmd/levabak` or in a small helper.
