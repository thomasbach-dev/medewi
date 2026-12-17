# Runbook: probe the serial-menu writes

One planned session at the machine that answers what
[decision 0007](../decisions/0007-settings-write-mechanisms.md) left open
about write path A, the serial menu on port 23
([#81](https://github.com/thomasbach-dev/medewi/issues/81)). Two features
wait for these answers: selecting the recipe's profile
([#133](https://github.com/thomasbach-dev/medewi/issues/133)) and the
guarded setpoint write
([#84](https://github.com/thomasbach-dev/medewi/issues/84), then the
steam-assist [#6](https://github.com/thomasbach-dev/medewi/issues/6)).

Each probe is one command, typed by the barista, with its read-back from
the report stream. medewid stays connected the whole time and records the
stream in its raw log. A second connection records the bytes typed and
the replies.

Plan about 45 minutes for parts 1 to 7, in which nobody needs coffee.
Part 8 waits for moments that come anyway: a shot, a power-on. Read the
whole runbook once before you start, including "When something goes
wrong" at the end.

The first session ran on 2026-12-15 (parts 1 to 7, and part 8's shot).
Its answers are in [machine-behaviour.md](../machine-behaviour.md),
"Serial-menu writes"; the steps below carry what it taught. Run the
runbook again for part 8's open probes, after a firmware update, or to
check an answer.

## What the session answers

| Question (#81) | Part |
|---|---|
| Is a reply to one client seen by the others? | 2 |
| The spelling of `MCc` + `PROFILE n`, and what a write replies | 3 |
| Does a selected profile's own temperature become the stream's setpoint? | 3 |
| Is the selection stored (`Profiles/Use` in the EEPROM)? | 7 (the backup diff) |
| `MC#`: does it cycle, and in which order? | 4 |
| Is the setpoint saved on every step, or once after the last one? | 5 |
| The spelling of `SP USER n` and `TEMP RESET` | 6 |
| What happens with the `Serial menu` permission off? | 7 |
| How do writes behave in eco and in standby? | 7 |
| …during a shot, during a program; the step size after a restart | 8 |

Not answered here, on purpose:

- **The spelling of the dose names.** Every dose function starts the
  pump. Part 3 shows how `MCc` parses a name with a space, and the dose
  names follow the same parser.
- **Whether `MC#` takes a value.** If part 4 shows that it cycles, a value
  is not needed.
- `P.PROF +`, `P.PROF OFF`, selecting an empty slot, `MC2` and the PID
  constants. #133 and #84 do not need them.

## Rules for the session

1. **The barista types, nobody else.** Every command on port 23 in this
   session is typed by the barista, in the probe terminal of step 2. An
   agent can read along, run the `medewictl` and `levalog` commands below
   and set the marks, but it never types into the probe terminal, and no
   code sends these strings. This runbook is the one exception to the
   read-only whitelist in `CLAUDE.md`, and it holds only for the session
   the barista asked for.
2. **Only these strings.** `N` is the slot number from step 1, `O` or `T`.

   | String | Part |
   |---|---|
   | `MC?` | 2, 7 (read-only) |
   | `MCcPROFILEN` (`MCcPROFILE N` only if that one fails) | 3, 7, 8 |
   | `MC1` | 4 |
   | `MC-`, `MC+` | 4, 5, 7, 8 |
   | `MC#` | 4 |
   | `MCcSP USER1` (`MCcSP USER 1` only if that one fails) | 6 |
   | `MCcTEMP RESET` (`MCcTEMPRESET` only if that one fails) | 6 |

   The first form of each worked on 2026-12-15: the space inside a
   function name stays, and there is none before the digit.

   Nothing else. In particular never: any `MCc` function that runs the
   pump (`PUMP PB`, `WARMUP`, `FLUSH`, `DOSE`, a dose name, `SKIP`),
   `MENU`, `COLD`, `PID1 ON`, `PID2 ON`, `MC2`, the PID constants
   (`MCp`, `MCi`, `MCd`, `MCw` and their capitals), `MCe`, `MCE` and `MCa`
   (part 7 uses `medewictl machine power`), `MCr`, `MC ` and `MC@` (they would
   change medewid's stream: stream toggles are global), `MCu` and `MCm`
   (part 5 fetches `MCm` through medewid), and
   `MC` with a raw key byte.
3. **The clamp.** `S0` is the machine-wide PID 1 setpoint at the start
   (step 1). No step may set a value above `S0 + 1.0 °C` or below
   `S0 − 10.0 °C`. A lower setpoint only lets the boiler cool, so the
   lower bound leaves room for one unknown step of 10. A higher one
   heats, so the upper bound is tight. Every value the session can reach
   is checked against the clamp in step 1: the step sizes, `T`'s own
   setpoint, `SP User 1`, the reset value.
4. **Down first.** While the step size is not known, the first step is
   always `MC-`, and the step back up follows it at once.
5. **One string, then look.** Type one string and press Enter. Wait
   3 s and read the result (step 2 says where) before the next one. The
   exception is part 5, which pairs a typed string with a fetch in a
   second terminal.
6. **A typo is a finding.** If anything else goes out, stop, note the
   time and what went out, and check the stream before you go on.
7. **Stop at anything unexpected:** a beep series, the pump, a program
   on the display, a menu opening. Stop typing, note the time, read
   `medewictl machine status` and the display, and go to "When something goes
   wrong".
8. **Wear.** The firmware saves setpoint changes to the EEPROM. The
   session changes the setpoint about 25 times, which is nothing against
   the cell's 100,000 cycles. A profile selection is stored too. Do not
   repeat parts in a loop.
9. **Machine values stay out of the repo.** `S0`, the slot names and
   the probe logs stay on paper, in `private/` and in the backup
   directory, never in commits or issues.

## Prerequisites

- Machine on, warmed up, awake (not eco, not standby), idle, no
  program running.
- medewid running and connected, not released, no apply open:
  `medewictl machine status` shows `connected: true` and `released_until` not
  in the future;
  `medewictl settings apply --status` shows nothing open.
- Status Monitor and phone apps closed. No `levacap` running.
- A laptop near the machine, so that the barista can type and watch the
  display at the same time. In the repo's root, in `nix develop`, with
  `MEDEWI_MACHINE_ADDR` set to the machine's port-23 address
  (`echo $MEDEWI_MACHINE_ADDR`). The dev shell brings `socat`.
- `MEDEWICTL_BACKUP_DIR` set to your backup directory
  (`echo $MEDEWICTL_BACKUP_DIR`); the backups of steps 1 and 7.4 go there.
- The raw logs readable from the laptop: mirrored with rsync and
  `MEDEWID_RAW_DIR` pointing at the copy
  ([deployment.md](../deployment.md)), or `levalog` run on the host.
- Paper for the values and the times.

## 1. Baseline backup and the values for the clamp

medewid reads the machine. Nothing is typed yet.

```sh
D=$MEDEWICTL_BACKUP_DIR
medewictl settings backup --note pre-probe
PRE=$(ls "$D"/*_pre-probe.mcu.txt | tail -1); echo "$PRE"
levabak check "$PRE"
levabak show "$PRE" | grep -E 'PID 1/(Setpoint|Eco|Reset|SP User 1)|PID 2/(Control|Setpoint|SP User 1)|Profiles/Use|Serial menu'
medewictl machine read
medewictl machine show
medewictl machine status
```

Go on only if `check` ends with `ok`. Then write down:

- **`S0`**, the machine-wide PID 1 setpoint (`PID 1/Setpoint`). The
  cell can be blank while the profile in use has its own setpoint (see
  [machine-behaviour.md](../machine-behaviour.md), "A profile's own
  setpoint"); then read it from the image:
  `levabak show --eeprom "${PRE%.mcu.txt}.mcm.hex" | grep 'PID 1 setpoint' | grep -v Profile`.
- **The setpoint the stream shows** (`medewictl machine status`, `setpoint:`).
  Call it `SP`. It is `S0`, or the own setpoint of the profile in use.
- `Eco`, `Reset` and `SP User 1` of PID 1, whether PID 2 is on
  (`PID 2/Control`), and PID 2's setpoint: `SP USER1` changes it (part
  6).
- **`O`**, the slot in use, with its profile's name, and the names in the
  four slots (`medewictl machine show`).
- For each slot's profile, its own PID 1 setpoint, if it has one
  (`medewictl profile show ID`: a `PID 1:` line).
- **`T`**, the target slot: a slot other than `O` that holds a profile
  **without** its own PID 1 setpoint. Parts 3 to 6 run with `T`
  selected: `MC-` and `MC+` act on the setpoint in effect, so on a
  profile with its own setpoint they would change the profile. If no
  slot fits, skip part 3 and run parts 4 to 6 on `O`, knowing that.
- **`P`**, optional: a slot whose profile has its own setpoint inside the
  clamp and other than `SP`. Selecting it (3.3) shows whether the
  stream's setpoint follows the selection. On 2026-12-15 no slot fitted.

Check against the clamp `[S0 − 10.0, S0 + 1.0]`: `T`'s own setpoint and
`Reset` must lie inside, or part 6's `TEMP RESET` is skipped. Part 6
sets `SP User 1` itself.

Check `Wifi/Permissions/Serial menu`: it must show `/` (on). If it shows
`-`, every write will be refused; turn it on at the machine first
(Setup, Wifi, Permissions), or treat the whole session as part 7's
"permission off" probe.

## 2. The probe terminal, and where to read results

Make a session directory, then open two terminals in the repo's root.

```sh
W=private/serial-probe/$(date -u +%Y-%m-%dT%H%M%SZ)
mkdir -p "$W"; echo "$W"
```

Terminal 1 holds the connection to port 23 and logs both directions with
timestamps:

```sh
W=$(ls -d private/serial-probe/*/ | tail -1); W=${W%/}; echo "$W"
MACHINE_HOST=${MEDEWI_MACHINE_ADDR%:*}
socat -x -v PTY,link="$PWD/$W/tty",rawer TCP:"$MACHINE_HOST":23 2> "$W/wire.log"
```

(`MACHINE_HOST`, not `HOST`: zsh sets `HOST` to the laptop's name.)
Port 23 only; never 2323.

Terminal 2 is the barista's keyboard. It sends a whole line at once,
when Enter is pressed:

```sh
W=$(ls -d private/serial-probe/*/ | tail -1); W=${W%/}; echo "$W"
socat READLINE,history="$W/history" OPEN:"$W/tty",crnl
```

Nothing goes out while you type, so typos can be fixed before Enter, and
Enter sends the line with CR+LF. `Ctrl-C` quits. Neither socat sends
anything when it connects. medewid's report stream and every reply reach
this connection too (seen 2026-12-15): report lines scroll by four times
a second. Type anyway.

Not picocom: it sends every key as it is typed. medewid's display
sampling sends `MC@` and `MCr` every 5 s, and a command typed over a
second or two can be cut in two by one of them on the shared serial
line.

A third terminal, for whoever reads along (an agent may run these):

- **Before each probe, a mark** in medewid's raw log, with the step's
  number and the string:

  ```sh
  medewictl machine mark "probe 3.1 MCcPROFILET"
  ```

- **The setpoint and the power state now:** `medewictl machine status`
  (`setpoint:`, `power:`).
- **The selected profile now:** the display, first row of the main
  screen. The report's `selected_profile` field has it too (see below).
- **The reply to a typed string:** terminal 2, and later
  `$W/wire.log`. medewid's raw log keeps only report
  lines, banners, short `[…]` notices and replies to medewid's own
  commands, so a reply to the barista's string will not be in it.
- **The evidence afterwards** (step 7.4): the raw log with the marks.

Write down for every probe: the time, the string, the reply (or "none"),
`setpoint:` before and after, and what the display showed.

### 2.1 Does a reply reach every client?

```sh
medewictl machine mark "probe 2.1 MC?"
```

Type `MC?`.

Expected in terminal 2: `XML=leva!-…`, as on every connection. Then
look at what medewid saw in the same minute:

```sh
levalog events -s -2min --event note,reply,redacted
```

If the raw log notes lines it did not keep right after the mark, the
reply went to medewid's connection too (the Wifi chip sends the
controller's output to every client). If not, only the client that
asked sees replies. Write down which: it decides whether medewid can see
what another client does to the machine. On 2026-12-15 the reply reached
medewid too ("dropped 1 line", 200 ms after the reply).

## 3. Select a profile

Questions: the spelling of `PROFILE n`, what a write replies, whether
the setpoint follows the profile. Undo: select `O` again, here or at the
machine (Setup, Profiles, Use).

**3.1** `medewictl machine mark "probe 3.1 MCcPROFILET"`, then type
`MCcPROFILET` (no space; `T` is the digit).

Expected: within about 0.3 s the report's `selected_profile`, and soon
the display's first row, name `T`'s profile. No reply line comes
(2026-12-15); the machine clicks if "Button clicks" is on in the Buzzer
menu.

**3.2** Only if 3.1 changed nothing: mark, then type `MCcPROFILE T`
(with the space). On 2026-12-15 this form got a long beep and no change.

If neither works, stop part 3: note what happened and go on with part 4
on `O`. Do not try other spellings; they go into the write-up as the
next question.

**3.3** Only with a `P` (step 1): mark, type `MCcPROFILEP`, note whether
`setpoint:` moves to `P`'s own setpoint, then mark and select `T` again.

Stay on `T` until the end of part 7; step 7.4 selects `O` again. Write
down how long the stream took to show the change, and what the machine
sounded like.

## 4. Step the setpoint, and the step size

Questions: what `MC-`/`MC+` reply, which step size is set now, how
`MC#` cycles. Undo: the opposite step, or set `S0` at the machine
(`PID 1/Setpoint`).

With `T` selected the stream's setpoint is the machine-wide one, and each
step shows in it. On a profile with its own setpoint the step changes
that profile's setpoint instead (seen on 2026-12-15).

**4.1** Mark, type `MC1`. Expected: the display shows PID 1 (it most
likely did already). `MC+` and `MC-` act on the PID selected here.

**4.2** Mark, type `MC-`. Expected: `setpoint:` drops by the current
step size `s0`: 0.1, 1.0 or 10. Write down `s0`.

**4.3** Mark, type `MC+`. Expected: `setpoint:` is back where it was.

**4.4** Mark, type `MC#`. Note the reply and the display. Then `MC-`
(mark first) and `MC+` (mark first), as in 4.2 and 4.3: the drop is the
new step size `s1`.

**4.5** Repeat 4.4 until the step size is `s0` again; at most three
rounds. Expected (manual p. 222, seen on 2026-12-15): a cycle
1.0 → 10 → 0.1 → 1.0, one step per `MC#`, no reply. A step of
10 drops the setpoint by 10 °C for a few seconds; the boiler only
cools, so that is inside the clamp.

End of part 4: `setpoint:` reads as at the start, and the step size is
`s0`. If the step size is 0.1 at some point in the cycle, part 5 needs
it: stop the cycle there and note that you did, and set it back to `s0`
at the end of part 5 with more `MC#`.

## 5. When the setpoint is saved

Question: does the firmware write the setpoint to the EEPROM at once, or
after the last change, as the manual's "power must stay on for about 2 s
after a change" (p. 53, 234) suggests?

The image's `state+0x02` entry is the machine-wide PID 1 setpoint
([machine-behaviour.md](../machine-behaviour.md), "Settings dumps"). An
`MCm` read right after a step shows whether the step is in the EEPROM
already. This part assumes that `MCm` reads the EEPROM cells and not a
copy in RAM; if 5.1 shows the new value at once, that reading cannot be
told apart from "saved at once", and the write-up says so.

The step size must be 0.1 (part 4).

The dump comes through medewid, not from terminal 2. medewid's display
sampling sends `MC@` and `MCr` every 5 s, and a command sent into a
running dump restarted the controller once. medewid never sends into its
own dumps. So `MCm` is not typed in this part; the barista fetches it in
terminal 3 with the command below. `medewictl settings backup` would read `MCu`
first, which takes too long here, so the command fetches medewid's `MCm`
alone. (The `curl` is a stopgap: `medewictl` has no way to fetch one dump
alone.) The image goes into `$W`, under `private/`: it holds the license
key.

Prepare terminal 3 once:

```sh
W=$(ls -d private/serial-probe/*/ | tail -1); W=${W%/}; echo "$W"
C=${XDG_CONFIG_HOME:-$HOME/.config}/medewi
mcm() { curl -sS --fail --cert "$C/client.crt" --key "$C/client.key" \
  --cacert "$C/ca.crt" "$MEDEWID_URL/api/backup/mcm" -o "$W/$1.mcm.hex" &&
  chmod 600 "$W/$1.mcm.hex" &&
  levabak --firmware 3.2 show --eeprom "$W/$1.mcm.hex" 2>/dev/null |
  grep 'PID 1 setpoint' | grep -v Profile; }
```

**5.1** In terminal 3, type `mcm 5.1` without Enter. Mark
(`medewictl machine mark "probe 5.1 MC- then MCm"`). Then the barista types
`MC-` and Enter in terminal 2, and right away presses Enter in terminal
3, within a second or two. The output is the
image's PID 1 setpoint. If `levabak` reports a damaged dump, repeat 5.1
once at most.

The exact times come from the logs afterwards: the `MC-` from
`$W/wire.log`, the start of the dump from medewid's raw log (`tx MCm`).
The gap between them is what 5.1 measured.

**5.2** Wait 10 s, mark, run `mcm 5.2`.

Reading 5.1 and 5.2:

| 5.1 | 5.2 | Meaning |
|---|---|---|
| new value | new value | saved within the gap (or `MCm` reads RAM) |
| old value | new value | saved later: go on with 5.3 |
| old value | old value | not saved within 10 s: note it, skip 5.3 |

**5.3** Only if the save came later. Mark, type `MC+` three times about
a second apart, and right away run `mcm 5.3`. The setpoint is now 0.3
above where it was, inside the clamp. Then wait 10 s, run `mcm 5.4` (it
must hold the final value), and step back with `MC-` three times.

Found on 2026-12-15: a step was not in the image after 1.1 s nor after
2.6 s; a single step was in within 5.2 s. Of three steps about 2 s
apart, only the first was saved by 1 s after the last; of three about
1 s apart, none by 2.6 s after the last. That rules out a 2-s timer that
each step restarts. Left: a delay of about 5 s per step, or a periodic
save every 5 s or more. A re-run that wants to tell them apart needs
single steps with fetches at fixed delays from 3 to 6 s.

Set the step size back to `s0` with `MC#` if part 4 changed it.

## 6. User setpoint and reset

Questions: the spelling of `SP USER n` and of `TEMP RESET`, and whether
either changes the stored machine-wide setpoint. Undo: set
`PID 1/Setpoint` to `S0` at the machine.

**6.0** At the machine, set `PID 1/SP User 1` to `S0 − 0.5`, so that
`SP USER1` has a value inside the clamp and its effect is plain to see.
`SP USER1` switches both PIDs: on 2026-12-15 PID 2's setpoint took PID
1's user value, with PID 2's own `SP User 1` unset. If PID 2 is on, set
`PID 2/SP User 1` to PID 2's current setpoint first.

**6.1** Mark, type `MCcSP USER1`. Expected: `setpoint:` reads
`S0 − 0.5` within 1 s. The value is stored as the machine-wide setpoint.

**6.2** Only if 6.1 changed nothing: mark, type `MCcSP USER 1`. If
neither works, note what happened and go on with 6.3.

**6.3** Only if `Reset` lies inside the clamp (step 1): mark, type
`MCcTEMP RESET`. Expected: `setpoint:` reads `Reset`, stored as the
machine-wide setpoint; PID 2 is not touched. If nothing changes, mark
and type `MCcTEMPRESET`.

**6.4** Back: mark, then `MC+` or `MC-` until `setpoint:` reads `S0`
(this also checks the step size left by part 5), or set it at the
machine. At the machine: `PID 1/SP User 1` back to what step 1 noted,
and `PID 2/Setpoint` back to the value step 1 noted.

## 7. Permission off, eco, standby, and the end

### 7.1 With the `Serial menu` permission off

Question: what a refused write looks like. Undo: the permission on
again.

1. At the machine: Setup, Wifi, Permissions, `Serial menu` off.
2. Mark, type `MC?`. Expected: the usual reply. Read-only commands are
   always permitted (manual p. 220).
3. Mark, type `MCcPROFILEO` (the spelling from part 3). Expected: no
   change. Note the reply.
4. Mark, type `MC-`. Expected: no change. Note the reply.
5. At the machine: `Serial menu` on again.
6. Mark, `MC-`; mark, `MC+`. Expected: the setpoint drops and comes back,
   so writes work again.

Seen on 2026-12-15: `MC?` was answered, without a click; each write got
the long beep and changed nothing, with no reply line. A refusal sounds
like an unknown command, and the sounds are Buzzer settings.

### 7.2 In eco

Questions: does a write in eco wake the machine (the manual says no,
p. 238), and what does it change: the eco setpoint, the brew setpoint,
nothing?

Seen on 2026-12-15: every write wakes the machine and takes effect. In
eco, `MC-` lowered the **eco** setpoint by one step (seen at the next eco
entry, and in the image), not the brew setpoint; `MCcPROFILEn` selected
the profile.

1. `medewictl machine power eco`. Expected: `power: eco`, `setpoint:` reads the
   eco value.
2. Mark, type `MC-`. Note `power:` and `setpoint:`. Then
   `medewictl machine power eco` again: `setpoint:` shows whether the eco value
   moved.
3. Mark, type `MCcPROFILEO`. Note the display and `power:`. (`O` was
   the target on 2026-12-15, because `T` was in use; any slot other
   than the one in use shows whether the selection takes effect.)
4. Undo: `medewictl machine power eco`, mark, `MC+` (puts the eco value back;
   the machine wakes again). Check the eco value in an image (`mcm`, part
   5). Select `T` again if 3 changed the profile.

### 7.3 In standby

As 7.2, with `medewictl machine power standby`. Nearly all report fields are
masked in standby; the write wakes the machine, so the read-back comes
from the reports after it. Keep the standby short (a few minutes): the
boiler cools.

Seen on 2026-12-15, with `O` (a profile with its own setpoint) selected:
`MC-` woke the machine and lowered **that profile's** setpoint by one
step; the machine-wide setpoint stayed. The display briefly showed the
old value. Undo with `MC+` once awake, and check in an image that the
profile's setpoint is back. `MCcPROFILEn` woke the machine and selected
the profile.

### 7.4 The end

1. Select `O` again if it is not selected: mark, type `MCcPROFILEO`.
   Check: `setpoint:` reads `SP`, the display shows `O`'s profile, the
   step size is `s0`, `Serial menu` is on, and the Buzzer settings are
   as before.
2. Stop socat in terminal 2, then in terminal 1 (`Ctrl-C` each).
3. A backup after, and the diff:

   ```sh
   D=$MEDEWICTL_BACKUP_DIR
   medewictl settings backup --note post-probe
   PRE=$(ls "$D"/*_pre-probe.mcu.txt | tail -1)
   POST=$(ls "$D"/*_post-probe.mcu.txt | tail -1)
   levabak check "$POST"
   levabak diff "$PRE" "$POST"
   ```

   Expected: no changed settings. The counters (shots, flow-meter ticks)
   may differ. If a setting changed, a probe stored more than it showed:
   find which one with the images of part 5 and the marks, and set it
   back at the machine. On 2026-12-15 that was PID 2's setpoint
   (`SP USER1`, part 6).
4. The evidence from the raw log, between the first and the last mark:

   ```sh
   SINCE='2026-12-20 10:00'      # a minute before the first mark, local time
   UNTIL='2026-12-20 11:00'      # a minute after the last mark
   levalog events -s "$SINCE" -u "$UNTIL" --event note --match probe
   levalog events -s "$SINCE" -u "$UNTIL" --event report,note \
     --fields mode,setpoint_pid,setpoint_pid2,selected_profile > "$W/stream.txt"
   ```

## 8. Later, at moments that come anyway

Each of these is one probe at a time of its own, with a backup before
it, and it runs only when the barista says so for that moment. The probe
terminal and the marks are as in step 2.

- **During a shot** (done on 2026-12-15 with a blind basket: accepted,
  the pressure target ran on without a restart). In the main phase of a
  shot, mark and type `MCcPROFILEO`: the profile that is already in use, so a selection
  that takes effect changes no curve. Does the firmware refuse it, ignore
  it, or start the profile again? Afterwards, `medewictl brew points`
  shows `pressure_sp` for that shot. Be ready to lose the shot. #133
  will not select while the pump runs anyway; this probe shows what a
  race would do. Give the brew a note afterwards
  (`medewictl brew note ID TEXT`) if it was no real coffee.
- **During a program.** While the warm-up program runs after a power-on
  (the setpoint ramps down from 110 °C), mark and type `MC-`, then `MC+`.
  Does the stream's setpoint move during the program, and is the setpoint
  `S0` when the program ends? With a profile in use that has its own
  setpoint, the steps go to that profile (part 7.3): `MC+` puts it back.
- **Step size after a restart.** The first setpoint probe after a
  power-on (or an apply): mark, `MC-`, then `MC+`. The drop is the step
  size after a restart: always the same, or what it was before? Compare
  with `s0` of the last session.

## After the session

1. Put the answers into [machine-behaviour.md](../machine-behaviour.md),
   in a new section "Serial-menu writes", with the evidence (dates,
   marks, the read-backs). Machine values stay out: write "a slot
   without its own setpoint", not its name, and steps relative to `S0`.
2. Answer #81's questions in a comment, in the same words, and note
   there what this session did not answer.
3. Teach the simulator the same replies (#81, step 3), test first.
4. Then the features: #133 (select the profile) and #84 (the setpoint
   write). Which value #133 and #84 set waits for the temperature
   decision ([#132](https://github.com/thomasbach-dev/medewi/issues/132)).
5. Keep `$W` (in `private/`) and the backups; never commit them.

## When something goes wrong

- **The pump starts, a program starts, or a menu opens.** Do not type
  again. Stop the pump or the program at the machine as usual, close the
  menu with the encoder. Note the time and the last string. Then look in
  `$W/wire.log` for what went out exactly.
- **The setpoint leaves the clamp.** Set `PID 1/Setpoint` back to `S0`
  at the machine at once, then find the string that did it in
  `$W/wire.log`. Do not go on with the part.
- **medewid's stream stops** (`medewictl machine status` shows
  `connected: false`, or the reports stop in terminal 2). Something sent
  `MC ` or the controller restarted. Do not send `MCr` from the probe
  terminal: medewid restarts its own stream after its stall timeout.
  Wait for `connected: true`, note what happened, and go on only after a
  look at `wire.log`.
- **The controller restarted** (the display starts over, the machine
  heats as after a power-on). Stop the session. Take the post-probe
  backup (step 7.4) and diff it. A restart drops cold mode; it costs
  nothing else.
- **A dump came out damaged** (part 5). Repeat the fetch once at most.
- **The probe terminal lost the connection.** Stop terminal 2's socat,
  restart both socats as in step 2 (same `$W`: socat's `2>` starts a new
  `wire.log`, so rename the old one first).
- **A write had no effect and you do not know why.** Look in
  `$W/wire.log` at the bytes that went out: a typo (`MCs` for `MCc`) gets
  the same long beep as a refusal. Check the permission (part 7.1), and
  check that no apply or release is in effect (`medewictl machine status`).
