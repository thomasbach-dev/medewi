# Machine behaviour (observed)

What the machine does on the wire, from real captures. CLAUDE.md lists the
short facts; this file has the detail and the evidence. Extend it with each
capture that teaches something new, and mark hypotheses as such.

## Display mirror (`MC@`)

- One frame every 100 ms, always 69 bytes: `<`, three header characters,
  four 16-character LCD rows, `>`. Header: backlight (`0`/`1`), pressed key
  (`0` none; `9` while the encoder was held, 2026-11-05), layout (`2` main
  screen, `1` menu).
- Main screen rows: profile name; `1:` boiler temperature and setpoint;
  heat output (with a bar); pressure, shot time, volume. During a shot the
  first row becomes the timer and volume, during programs the program name
  (`WARM-UP`, `FLUSH`) and a countdown.
- Custom characters (HD44780 CGRAM codes in the rows) and how `leva.ParseFrame`
  shows them (2026-11-15): `0x01` `▍`, `0x02` `▋`, `0x03` `█` are the bar's
  cell fills (partial, partial, full; the heat bar and the `PUMP` bar);
  `0x04` is a dash `–` (operator-confirmed for an empty menu shortcut slot;
  the same code also appears between temperature and setpoint on the main
  screen, assumed to be the same dash); `0x05` is a check mark `✓` after the
  pressure on the main screen (look operator-confirmed; meaning unknown).
  In the menu, a switch's row ends in its 16th column in `0x05` for on
  (seen for `Execute PI`, `Execute shot`, `Drop ends PI`, `Enabled`) and
  in `-` for off (seen for the first three), in the frames of the raw
  logs; the `MCu` dump shows the same switch as `/` and `-`. `0xDF` is `°`. Other bytes below `0x20`
  (`0x00`, `0x06`, `0x07`) are not seen and stay spaces. Rows are 16 runes,
  no longer 16 bytes.
- `MCr` and `MC@` replace each other; the switch can cut the current line
  off without its CRLF and glue the next record onto it (report after
  report, frame after frame, report after frame). `leva` splits such lines
  and counts the cut-off part as a fragment.
- `levasim` replays recorded reports after `MCr` and holds the current
  LCD: the latest whole recorded frame its timeline has passed (in every
  mode; before the first, the stream's first frame). After `MC@` it
  mirrors that LCD at once and then every 100 ms (divided by `--speed`,
  at least 1 ms), so a client sampling out of phase with the recording
  still sees the display. As on the machine, the last of `MCr`/`MC@`
  sent wins.

## READY

- The machine sends an unsolicited line **`[READY]`** in the stream, in
  report mode too (not a report, not a reply). Seen 2026-11-05 at 582.7 s
  into a warm-up from 80 °C and about 7 minutes after the warm-up program
  ended.
- At the same moment READY replaces the setpoint on the main screen
  (`1: 91.0ß   READY`) for about 10 s, with the beeps; the backlight comes
  on.
- The manual: READY means the whole machine (not just the boiler) is warm,
  decided by steady-state detection over the last three minutes.
- `Heat PID (average)` in the reports updates once a minute. Both READY
  events appeared within about 1 s after such an update.
- Hypothesis (two positive examples): READY when the last three one-minute
  averages agree and the temperature stayed in a narrow band.

  | Capture | Last three averages | Temperature range (3 min) | READY |
  | --- | --- | --- | --- |
  | warm-up, 522 s | 8.7, 7.1, 7.1 | 0.25 °C | no |
  | warm-up, 582 s | 7.1, 7.1, 6.9 | 0.25 °C | yes |
  | cold start, 363 s | 8.0, 8.0, 8.1 | 1.0 °C | no |
  | after warm-up program, 967 s | 4.6, 3.5, 3.9 | 0.70 °C | no |
  | after warm-up program, 1027 s | 3.5, 3.9, 3.5 | 0.15 °C | yes |

  The daemon does not need the rule: it takes READY from `[READY]`. The
  hypothesis matters for predicting READY (e.g. "ready in about 3 min").

## A profile's own setpoint

A profile slot can carry its own PID 1 setpoint (slot offset 0x67, see
the profile table under "Settings dumps"). On 2026-12-08 an apply gave
the profile in use (Profiles/Use) a PID 1 setpoint 2 °C below the
machine-wide one.

- **The report follows the profile.** Its setpoint field shows the
  profile's value, and the boiler holds it.
- **The menu blanks the machine-wide setpoint.** In the `MCu` dump read
  back after the apply, `PID 1/Setpoint` showed only the unit (`°`), with
  no number; before the apply it showed the value. The value was not
  changed: the `MCm` image read back was identical to the image sent.
  The menu hides the value that the profile overrides. A later backup
  with the profile's setpoint equal to the machine-wide one showed the
  number again (#138), but later ones with the same values did not (see
  the last point). An apply's `MCu` check accepts the blank while the
  new image has a profile with its own setpoint in use, and the image's
  number coming back after a blank; it reports neither as a finding
  (#177).
- **No `[READY]` since then.** The raw logs hold 124 `[READY]` notices
  from 2026-11-01 up to the last one, an hour before the apply: two to
  four a day in the two weeks before. From the apply until 2026-12-09
  13:40 there is none, although the machine heated up several times:
  after the apply's restart, from cold the next morning, and out of eco.
- **READY is back when both setpoints agree.** On 2026-12-09 the barista
  set the machine-wide setpoint and the profile's to the same value, 1 °C
  above the old profile value (both at the encoder). The profile kept
  its own setpoint. The next day two `[READY]` notices came, one after
  the morning heat-up and one after a wake from eco. So a profile
  setpoint as such does not suppress READY.
- Hypothesis (one test, consistent): READY compares the temperature with
  the machine-wide setpoint, which the boiler never reaches while the
  profile holds it lower. Not tried: a profile setpoint above the
  machine-wide one (READY then would come early, before the boiler is
  at the profile's value).
- **The blank cell does not follow the values.** A backup on 2026-12-10
  (12:08 UTC), with the profile in use carrying its own PID 1 setpoint
  equal to the machine-wide one, has `PID 1/Setpoint` with its value in
  `MCu` (and the same value at state+0x02 in `MCm`). The next backups
  with the same two values (2026-12-10 21:03 and 21:13, 2026-12-15 20:19
  and 21:29) have the cell blank again. A backup on 2026-12-15 with a
  profile without its own setpoint in use (`Profiles/Use` another slot)
  shows the number. So far the cell was blank only while the profile in
  use had its own setpoint, but not always then; what decides it is not
  known. `levabak check` passes either way.

## Serial-menu writes

One probe session on 2026-12-15 (#81,
[runbooks/serial-menu-probe.md](runbooks/serial-menu-probe.md)): the
barista typed each command on a second port-23 connection while medewid
streamed and recorded; images were read through medewid. Values below
are relative to the machine-wide PID 1 setpoint `S0`.

- **Spelling.** `MCc` takes the function name with the spaces inside it
  and none before a digit: `MCcPROFILE1`, `MCcSP USER1`,
  `MCcTEMP RESET` work; `MCcPROFILE 1` does not.
- **No reply.** A write gets no line back, accepted or not. The machine
  sounds: a click on an accepted command, a long beep on a refused or
  unknown one (an `MCs` typo too). Both are Buzzer settings ("Button
  click", likely "Error"): with button clicks off, an accepted command is
  silent. Only the report stream tells whether a write took effect: the
  first report after it, 0.1–0.3 s later, shows the new setpoint or
  profile.
- **Every client sees every reply.** A reply to `MC?` on the second
  connection also reached medewid's (the raw log noted a dropped line);
  the report stream reaches every client.
- **Selection.** `MCcPROFILEn` selects slot n; `selected_profile` names
  it in the next report. The selection is stored (`Profiles/Use`,
  0x04F9, followed each selection in the images). Selecting the profile
  already in use during a shot's main phase was accepted and changed
  nothing: the pressure target ramped on without a jump.
- **`MC+`/`MC-` act on the setpoint in effect:** the machine-wide one
  (state+0x02) while the profile in use has no setpoint of its own; that
  profile's own setpoint (slot offset 0x67) while it has one; the eco
  setpoint (0x0134) in eco. The machine-wide setpoint stays in the
  latter two cases. `MC1` selected PID 1 (it was shown already).
- **Step size.** `MC#` cycles it 1.0 → 10 → 0.1 → 1.0, one step per
  command, without a reply.
- **`SP USER1`** sets the stored machine-wide setpoint to `SP User 1`
  and **PID 2's setpoint to the same value**, with PID 2's own
  `SP User 1` unset. **`TEMP RESET`** sets the
  stored machine-wide setpoint to `Reset`; PID 2 stayed.
- **When a step is stored.** Not after 1.1 s, not after 2.6 s; a single
  step was in the image within 5.2 s (and in reads 18 s and 66 s after
  a step).
  Of three steps about 2 s apart only the first was stored 1 s after the
  last; of three about 1 s apart none was 2.6 s after the last. That
  rules out a 2-s save timer restarted by each step (the manual's "power
  must stay on for about 2 s", p. 53, 234). Left open: a delay of about
  5 s per step, or a periodic save every 5 s or more. Assumed: `MCm`
  reads the EEPROM, not a copy in RAM.
- **`Serial menu` permission off:** `MC?` is answered; `MCcPROFILEn` and
  `MC-` get the long beep and change nothing.
- **Eco and standby: a write wakes the machine and takes effect**, in
  the same report (0.1–0.3 s). The manual says serial commands do not
  end eco (p. 238); `MC-`, `MC+` and `MCcPROFILEn` do. In standby, with
  a profile with its own setpoint in use, `MC-` lowered that profile's
  setpoint. The display showed the old setpoint for a moment after the
  wake; the stream had the new one.
- Not probed: during a program; the step size after a restart; whether
  the stream's setpoint follows a newly selected profile's own setpoint
  (no slot had one inside the session's clamp); the dose names (they
  start the pump).

## Shots and flushes

- `Pressure SP` is set during a profiled shot (1.0 bar pre-infusion, 9.0,
  then the profile's ramp) and `?????` during a flush and during the pump
  pulses of the warm-up program. `brew` classifies by it.
- `Selected profile` names the profile (e.g. `SOAK 1.0b`); the dose buttons
  (`[1] DBL ESPR`, `[2] ESPRESSO` in the menu) do not show in the reports.
- A long press on the encoder during a shot skips to the next point of
  the pressure profile (`SKIP`, "skip to next step in pressure profile",
  manual p. 130, p. 231; the barista's encoder setup does not apply
  during a shot), not to the shot segment as such: in a pre-infusion
  with several points it takes one press per point left. The machine
  then sends an unsolicited line **`[NEXT]`** in the stream, in report
  mode too (not a report, not a reply). The pump keeps running.
  - 2026-12-08, a short pre-infusion: the `MC@` frames showed `key=9`
    (encoder held) 0.3 s before `[NEXT]`, and the next report had
    `Pressure SP` at the first shot point.
  - 2026-12-11, a pre-infusion ramp of 8 points 2 s apart (0.0 → 2.1
    bar over 14 s), two presses: at the first `[NEXT]` `Pressure SP`
    went 1.23 → 1.5 (the next PI point, 6 s 1.5 bar), at the second
    2.07 → 2.1 (the 12 s point); the ramp went on from there, and the
    shot segment (9.0) began 2 s later, on its own. `key=9` again
    0.35 s before the first `[NEXT]`.
  - None of the 118 shots in the raw logs from 2026-11-01 to 2026-12-08
    whose pre-infusion ended on its own has a `[NEXT]`: it marks a
    skip, not every change from pre-infusion to shot.
- The profile starts at the flood pressure (manual p. 132; 0.7 bar
  here): from pump start until the pressure reaches it, `Pressure SP`
  reads `?` and the pump fills the headspace at full flow (about
  7.7 ml/s). Seen 2026-12-11: `?` for the first 3.0 s, then 0.7, the
  profile's times counting from there. A large headspace (a low dose)
  shows as a longer `?` phase and more ml before the profile begins.

## Pressure band

- Hypothesis: `pressure_band_min` and `pressure_band_max` are the lowest
  and highest raw sensor reading within one report interval (~250 ms),
  and `pressure` is their average. The manual does not define the fields.
- Evidence: in all 644 reports of the `shot-genlever` fixture,
  `pressure_band_min` ≤ `pressure` ≤ `pressure_band_max`. At rest the
  band is sensor noise (e.g. 0.00 … 0.03 … 0.11 bar); near 10 bar it is
  e.g. 9.80 … 9.90 … 9.94, with a median width of about 0.3 bar above
  3 bar.
- Fits the manual: it says the sensor is sampled several times a second
  and the samples averaged, and its sensor-noise value is the spread of
  the readings (max − min). A firmware changelog entry fixed the band
  ignoring the user-set pressure offset. The Status Monitor XML draws it
  as a band around the pressure curve, hidden by default.
- Use: the width shows pressure jitter within a report (pump pulsation,
  sensor noise); a narrowing band means the pressure regulation settled.
  It is not the profile target (that is `pressure_sp`).
- To confirm: a profiled shot should widen the band during phase control
  (marker `*`, `pressure_sp` set) and shrink it to noise with the pump off.

## Telling programs apart

`levalog programs` (package `program/`) finds the programs in a log; the
rules and their limits are in
[the design](superpowers/specs/2026-11-23-program-detection-design.md).
What distinguishes them in the report stream:

- `Phase` is live whenever leva! drives the pump. A flush runs at its
  configured phase; backflush, descale and purge ran at 0° (full power)
  and their menus have no pump power setting (manual pp. 194-199). A flush
  can be set to full power, so 0° alone proves nothing.
- The tick counter resets at each pump start outside programs (every flush
  and shot of 2026-11-06..22 where a reset could be seen) and counts on
  between the pulses of a descale or purge phase and of the warm-up.
- In the second half of a pulse no flush exceeded 0.15 bar; each backflush
  pulse exceeded 10.
- A very short full-power "flush" about 2 s before a shot (two seen) is
  probably an aborted shot: shots start at phase 0° before their pressure
  setpoint shows.

On the LCD the running program's row of the run menu shows its state
(`PURGE Nml`, `WAIT`, …) instead of its name; the rows around it tell which
program it is.

## Warm-up program (run menu)

Observed 2026-11-05 from a cold start (boiler 34 °C):

1. Setpoint jumps to 110 °C, heater at 100 %.
2. At 110 °C a 7:00 countdown starts (LCD `WARM-UP 06m:59s`); the setpoint
   ramps down linearly to the brew setpoint.
3. Pump pulses (marker `*`, no `Pressure SP`): about one per minute, then
   every 15–30 s in the last two minutes, mostly 2–4 s and 10–20 ml; one
   21 s pulse reached 12.2 bar. 285 ml in total.
   (`levalog runs` on the same capture gives 12.75 bar for that pulse.)
   Likely this pulse is a scheduled one running into the Vent step: it
   went to full power as the boiler fell to the configured Vent reading.
   The falling setpoint is the Ramp & Soak "Warm-Up" program, a setting of
   its own (PID 1 › Ramp&Soak).
   The `Volume` field does **not** reset between the pulses: it counts on
   through the whole program (15, 31, 50 … 285 ml), unlike the reset at
   every pump start outside programs. The first shot after the program
   starts from 0 again. One run only; whether the program or the pulse
   length decides this is open. Per-pulse volume is the difference from
   the previous pulse.
4. After the program the manual asks to vent the boiler through the wand
   (air collects above boiling point).

Detection is issue #13; the data model for programs is issue #12.

## Backflush program (run menu)

Observed 2026-11-14 from the raw log, warm machine (boiler 94 °C), blind
basket in the portafilter, operator marks at start, at the key press and
at the end. Fixture: `testdata/fixtures/backflush` (cut with `levalog
extract`; the LCD frames show the phases and the progress bar). About
4:40 min from selecting the program to the return to the menu. Mode stays `PID`, setpoint 94, `Pressure SP` `?????`
throughout; the LCD (third menu row, in place of `Backflush`) names the
program, and `Phase` 0° with the pressure of the pulses shows it.

1. Against the blind basket: 6 pump pulses (marker `*`), 5.5–5.8 s each,
   starting every 16 s. The LCD alternates `PUMP` and `SOAK 00m:NNs`
   (counting up during the pause). Pressure rises to the OPV, 10.9–11.7
   bar, and holds there; 22–35 ml per pulse.
2. `EMPTY`: the LCD asks to empty the blind basket and waits for a key
   press, pump off, here for about 80 s. The pressure trapped above the
   blind basket leaks down only slowly, 9.6 → 7.1 bar. The press itself
   was not seen: the frame sampling (500 ms every 5 s) has a gap from the
   last `EMPTY` frame to 3 s later, when the pump started.
3. Rinse with the blind basket back in (operator; as the manual, p. 37,
   asks): 3 pump pulses of 19.6–19.9 s, starting
   every 40 s; the LCD alternates `PUMP` and `WAIT`. Within each pulse the
   pressure saws between about 0.3 and 12–13 bar with a period of about
   3.3 s (6–7 cycles per pulse): about 1.7 s rising slowly from 0.3 to
   2 bar, then about 1.3 s at the OPV. Hypothesis: the program opens and
   closes the grouphead valve while the pump runs (against the blind
   basket, which fits the high peaks). 100–112 ml per pulse.
4. The LCD returns to the run menu, `Backflush` selected.

- The `Volume` field resets at every pump pulse of this program, unlike
  the warm-up program, where it counts on through all pulses.
- `levalog runs` lists each pulse as a flush of its own (9 runs);
  `levalog programs` finds the program (issue #14).

## Pressure test program (run menu)

Observed 2026-11-17 from the raw log with LCD sampling (500 ms every
5 s): cold machine (PID1 control off, mode `CLD`, 25 °C), no blind
filter (the sensor sits before the firmware-controlled grouphead valve),
operator mark on starting it. One run. Times are seconds after the mark.
About 4 min from selecting the program to `Test pressure ✓`.

1. Before: pressure left over from earlier use stays trapped with the
   pump off (here 1.94 bar).
2. +5.2 s: the valve opens; pressure drops to 0 within one report. The
   `Volume` field resets to 0 here, with the pump marker still `-`,
   2.8 s before the pump starts (outside programs it resets at the pump
   start). LCD: `WAIT 1.9✓`, then `WAIT 0.0✓`.
3. +8.0 s: pump marker `*`. `Phase` reads 100° for two reports, then
   120°, and sweeps down: **120° → 50° in 2° steps**, each held about
   4.5 s (the odd degree in between passes within about 0.5 s), then
   **50° → 0° in 5° steps** of about 6.5 s, also passing through the
   degrees in between. About 230 s of pump in total; the manual says
   "approximately 2 minutes".
4. Pressure follows the pump's static curve (pressure against phase) up
   to the OPV. `Volume` and flow stay 0 until the OPV opens; then the
   water it lets through shows on the flow meter with marker `*` (17 ml
   in this run). How the curve looks is machine-specific, which is the
   point of the test (pump health, pump-menu values).
5. +238 s: `Phase` 180°, pressure → 0 within one report (the valve
   opens to relieve the pressure); one more report with `*`, then `-`.
   LCD: `Test pressure ✓`.

- Mode `CLD`, setpoint and `Pressure SP` `?`-masked, heat 0 % throughout;
  only `Phase` is live (unlike the rest of [cold mode](#cold-mode)). Its
  descending sweep from 120° is the program's mark in the report stream.
- LCD, third row of the run menu: `WAIT`, a progress bar growing about
  every 10–20 s (it ended at `████▋`, not full) and the live pressure
  (`…b`).
- Afterwards `MCb` returns 46 points (120°–50° every 2°, 45°–0° every
  5°); each value equals the pressure at the end of that step in the
  report stream. The data stays in EEPROM until the next test. The test
  also rewrites Pump › Press max, Press OPV, Phase OPV and Phase off:
  `levabak diff` of backups before and after showed no other change. The
  run menu shows `Test pressure ✓` / `Test flow -`: the suffix says
  whether a test has stored data (`MCf` returns nothing while the flow
  test has never run).
- `levalog runs` lists the whole program as one flush (230.6 s, peak at
  the OPV). Detection is issue #18; open: whether the test can run with
  PID1 on and what it then shows.
- The `MCm` dump holds the same data: flag 0x0F55 (00 → 01 with the
  first test) and the table at 0x0FA0, 46 × u16 **little-endian** in
  centibar, in `MCb` order (120° first); the angles follow from the
  index. `levabak show --eeprom` lists it as 46 rows, one per angle
  (`pressure test at 120° (bar)`, value in bar), once the flag is 1;
  `levabak diff` compares it point by point (issue #73).

## Flow test program (run menu)

Observed 2026-11-21 from the raw log with LCD sampling (500 ms every
5 s), with the flow meter freshly calibrated (the manual, p. 48, asks
for that): cold machine (mode `CLD`), open group, a cup drawn from the
wand beforehand to remove air (as p. 48 asks), operator marks before
and after. One run. The program records the pump's flow rate at 0 bar
against phase angle; the manual's only stated purpose is display:
afterwards the menus show pump power as a flow rate.

1. LCD `Test yes [no]`; with `[yes]` the third run-menu row shows `WAIT`
   and a progress bar that grew at every 5 s sample.
2. Pump marker `*`, `Phase` 0°, then **+5° about every 2 s**. Flow rate
   falls slowly at first and steeply above about 60°. At 110° no water
   flows and the pump stops: 54 s of pump, 266 ml here. `Pressure SP`
   `?????`, pressure 0.0–0.2 bar.
3. LCD `Test flow ✓`.

- Mode `CLD`, heat 0 % throughout; `Phase` is live (as in the pressure
  test). The ascending 5° sweep from 0° is the program's mark in the
  report stream; `levalog runs` lists it as one flush.
- Afterwards `MCf` returns 37 points `[1 PPP FFF]`: 0°–180° every 5°,
  flow in **ml/min** (inferred: 0° read 424, the report's Flow rate
  7.02 ml/s at that time, and the menus then show 7.1 ml/s). Steps the
  sweep did not reach (above 110°) read 0. `MCb` was unchanged.
- The `MCm` dump holds the same data: flag 0x0F54 (00 → 01) and the
  table at 0x0F56, 37 × u16 little-endian in ml/min (issue #73).
  `levabak show --eeprom` lists it as 37 rows (`flow test at 5°
  (ml/min)`) once the flag is 1; the layout marks the points `likely`,
  since the unit is inferred.
- `levabak diff` before → after shows every `PumpPwr` setting (warm-up,
  flush, flood) as changed, `85°` → `3.6ML/S`, `-°` → `7.1ML/S`: a
  change of display only; the stored values stay the same. `levabak
  diff` notes such a row as `display format changed (° -> ML/S); stored
  value not compared` (issue #73). It does not map the angle through
  the flow table: how the firmware rounds and which angles it reads
  between the 5° steps is not known.

## Descale program (run menu)

Observed 2026-11-20 from the raw log with LCD sampling (500 ms every
5 s): cold machine in cold mode (mode `CLD`, 22 °C), no portafilter,
operator marks at the start, at each tray emptied and at the end. One
run, 27.6 min from the start to the return to the menu. The descale
profile used had no PID setpoint, cycle volume or wait time; Path GROUP,
Tray 250 ml, Purge 2000 ml.

1. Start: mode `CLD` → `PID`, **setpoint 0**, heat 0 % for the whole run
   (the profile's PID value; profiles with one would show it instead,
   not captured). `Pressure SP` `?????`, pressure 0.1–0.2 bar (open
   group) throughout.
2. Descaler, one tray at a time: pump about 20 s (marker `*`), off about
   20 s (LCD `PAUSE 00m:NNs` counting down), pump about 10 s until the
   tray volume is reached, then `EMPTY TRAY!`; the program waits for a
   key press, pump off. The LCD counts `DESCALER Nml` up. 9 trays, 19
   pulses here.
3. Tank empty (no flow during a pulse, here after about 2330 ml): the
   pulse ends early and the LCD asks `FILL TANK!`, waiting. `Volume` and
   the tick counter (`field_31`, below) reset to 0.
4. Purge: the same rhythm (16 pulses here), the LCD counting `PURGE Nml`
   **down** from the Purge volume. When the tank ran dry again it asked
   `FILL TANK!` and went on after the refill.
5. End: setpoint 0 → the brew setpoint, heater on. **Cold mode is not
   restored.** The LCD returns to Run › Descale.

- `Volume` counts on through all pulses of a phase (as in the warm-up
  program, unlike backflush) and reads `?` above 999 ml: the field is 3
  characters wide. It stays `?` until the next pump-start reset. The
  brew recorder then derives Volume from `field_31` (below) with the
  ml-per-tick ratio last seen while both were readable at 200 ml or
  more; without such a ratio (medewid started while Volume read `?`) a
  run's volume is unknown (stored NULL, shown as `-`) and draws in that
  stretch are not found (issue #67). Fixture: `descale-tail`.
- Report field `field_31` (offset 155, width 5, XML unit `ticks`, no
  name in the XML) is the raw flow-meter tick counter: it equals
  `Volume` × `Impulses/l` / 1000 throughout and resets with it, but keeps
  counting above 999 ml.
- `levalog runs` lists the program as 35 flushes. In the report stream
  only setpoint 0 with mode `PID` marks it; the LCD names every phase.
  Detection is issue #15.
- A `levabak diff` of backups before and after showed no change in the
  `MCu` settings.
- Purge on its own (Run › Purge; raw log of 2026-11-21, cold mode, 3
  trays, then stopped) runs the same rhythm and LCD (`PURGE Nml` counting
  down, `PAUSE`, `EMPTY TRAY!`) but **keeps mode `CLD`**: setpoint and
  PID fields stay masked. `Phase` 0° with the tick counter going on and
  the LCD show it;
  `levalog runs` lists each pulse as a flush. `Volume` resets at the
  first pulse and then counts on, as in the descale.

## Steam

- With the steam switch on, the boiler rises to about 120 °C while leva!'s
  heat output stays at 0 %: the steam thermostat drives the heater.
- Opening the wand to purge drops the pressure; steaming draws it down from
  about 1.9 bar while the temperature peaks and then falls.
- A cool-down (wand open, pump on) shows as a wand draw: volume grows with
  pump marker `-`.

## Eco

- A long press on the encoder (configured by the barista) switches to eco:
  mode field `ECO`, setpoint 91 → 79, LCD shows `ECO` in the setpoint
  column.

## Cold mode

- With PID1 control switched off (Setup › PID1 › Control, as the pressure
  test and flow meter calibration ask for), the mode field reads `CLD`.
  Raw log of 2026-11-13, cold machine at 21 °C, controller in the run
  menu: `CLD` for the whole 12-minute session. Temperatures stay live;
  the setpoint, all PID1/PID2 terms, `Pressure SP` and the phase fields
  are `?`-masked. The daemon reports power `cold`; it never switches power
  from there (what `MCa` does in cold mode is unverified).
- Exception: while the pressure or flow test runs, `Phase` is live in
  `CLD` (the program's sweep, see those sections); the other masked
  fields stay masked.
- The descale program leaves `CLD` for `PID` with setpoint 0 and ends at
  the brew setpoint: cold mode is not restored. Purge on its own stays
  in `CLD` (see the descale section).
- Cold mode is runtime state, not a setting: a controller restart drops
  it, and the boiler heats at the brew setpoint (2026-11-21, see
  [settings dumps](#settings-dumps)).

## Valve test

- Run menu › Test valve (switches the grouphead valve three times, pump
  off) leaves no trace in the report stream. Raw log of 2026-11-13, cold
  mode, 25 s between operator marks: across 93 reports no byte changed
  except noise in `pressure_band_max` (0.01–0.05 bar, as in the rest of
  the session); pressure, volume and flow stayed 0, pump marker `-`.
- The five sampled LCD frames (500 ms every 5 s) all showed the Run menu,
  `key=0`. Whether the LCD shows the test at all is unconfirmed; the
  sampling may have missed it. The daemon cannot detect this program and
  does not misrecord it either (no pump run).

## Connection

- The banner is the idle heartbeat: while any client has a stream on, a new
  connection sees no banner at all (`levacap session-reset` stops a
  leftover stream). A bootloader still up after a cut transfer shows no
  banner either, and a byte on port 23 presses its menu keys. So medewid
  sends its blind `MC ` after a missed banner only when the connection
  showed report records or display frames; otherwise it sends nothing
  and dials again.
- The first command can be swallowed even after the banner wait; `MC?` is
  retried.
- The machine's mains switch powers the whole unit, the leva! controller
  included: switched off, the machine is gone from the network (operator,
  2026-11-05). A disconnect is therefore the normal "off" state, not a
  fault.

## Settings dumps

- `MCm` replies in Intel HEX: 256 data records of 16 bytes, addresses
  0x0000–0x0FFF in order (4 KiB), every checksum valid, then the end
  record, all within about 1.1 s. leva! 3.2 sends the end record as
  `:00000001F`, one hex digit short of the standard `:00000001FF`. Seen
  in the 2026-11-02 command capture and in both daemon backups on
  2026-11-15 (257 lines each time). The idle banner follows right after.
  The daemon's completeness check accepts both forms of the end record.
- `MCu` replies with the settings menu tree as text, Latin-1 (`°` is byte
  0xB0), 1711 lines in the 2026-11-16 dump of leva! 3.2, ending in
  `Cancel`. Each line is `"| "` x depth followed by a 15-character cell,
  so its length is 15 + 2 x depth (15..25 seen). A cell whose trimmed text
  ends in `...` is a menu that opens the next depth; a menu may be empty
  (8 of them in that dump, e.g. a section with no stored presets). A cell
  with a label too long for the cell ends in `..` at full width and is a
  menu too (found by `levabak check` on a real backup). Other cells are
  settings: label left, value right-aligned, sometimes with no space in
  between (`Duration00m:03s`). 26 top-level sections, from `PID 1...` to
  `Cancel`. Evidence: two real backups of 2026-11-16 (before and after an
  autotune).
- **An `MCu` dump can lose lines mid-dump and still look whole.** The
  pre-autotune dump of 2026-11-16 lost about 153 lines: line 1094 glues
  `|    ` to `| | Time    04m:00s`, and the dump still ended in `Cancel`.
  The daemon used to accept any non-empty `MCu` reply; it now refuses a
  dump that fails `levabak check` (`ErrIncompleteDump`). `MCm` is checked
  as before.
- **Dumps pause mid-reply, and a command sent into a running dump can
  restart the controller.** A full `MCu` takes about 4.5–5 s; on
  2026-11-21 it paused 524 ms after about 560 of its ~1712 lines, longer
  than `leva`'s default idle gap of 300 ms. `levacap capture --commands`
  took the reply as finished and sent `MCm` 5 ms after the last `MCu`
  byte (#75). The `MCm` reply held 148 of 257 records mixed with the rest
  of the menu tree, then the line went silent for about 1.4 s: the
  controller restarted. Across the silence the mode went `CLD` → `PID`
  at the brew setpoint with heat 100 %, `Volume` and `field_31` reset to
  0 without a pump run, the PID I-term read 0, `Heat PID (average)` was
  masked until 60 s after the silence (its one-minute timer restarted),
  and the LCD backlight came on. One observation; earlier captures with
  complete dumps and 1.3 s between them did not disturb anything. Both
  the daemon and `levacap` now fetch dumps with `leva.DumpIdleGap` (2 s)
  and `levacap` sends nothing more after a dump that fails
  `backup.CheckDump`. The daemon waits after such a dump until no
  command output came for one more idle gap, and only then sends its
  next command (for a plan or an apply: one second try).
- The daemon serves backups as `text/plain; charset=iso-8859-1`, the
  bodies byte-identical to the machine's reply.
- **EEPROM layout** (`MCm` image, little-endian; all from the pre/post
  autotune pair of 2026-11-16, the table lives in `backup/`; see
  `levabak layout`):

  | offset | type | scale | meaning | confidence and evidence |
  |---|---|---|---|---|
  | 0x0173 | u16 | 0.1 | PID 1 Kc (%/deg) | confirmed: matches MCu 8.9 -> 8.8 |
  | 0x0175 | u16 | 0.1 | PID 1 Ti (s) | confirmed: 67.2 -> 72.3 |
  | 0x0177 | u16 | 0.1 | PID 1 Td (s) | confirmed: 16.8 -> 18.1 |
  | 0x0179 | u16 | 0.1 | PID 1 windup limit (%) | likely: 200 = MCu 20.0 %, unchanged |
  | state+0x06 | u24 | 1 | flow-meter ticks, lifetime? | likely: +1006 = sum of `field_31` over runs 5-9 |
  | state+0x0E | u24 | 1 | flow-meter ticks, copy or trip | likely: same values as the lifetime ticks |
  | state+0x12 | u16 | 1 | flow-meter ticks, resettable? | likely: +1006 |
  | state+0x01 | u8 | 1 | run counter? | guess: +5 = runs 5-9 |
  | state+0x16 | u8 | 1 | shot counter? | guess: +1 = one shot |
  | state+0x02 | u16 | 0.1 | PID 1 setpoint (deg) | likely: equals MCu in all 16 backup pairs |
  | state+0x04 | u16 | 0.1 | PID 2 setpoint (deg)? | likely: equals MCu in all 16 backup pairs |
  | 0x04F6 | u8 | 0.1 | Profiles: flood pressure (bar) | confirmed: 0.7 -> 0.9 -> 0.7; 0 is `-`, the menu allows 0.1-1.0 |
  | 0x04F8 | u8 | 1 | Profiles: flood pump power (deg) | confirmed: - -> 16 -> -; a phase angle, the MCu shows its flow |
  | 0x04F9 | u8 | 1 | Profiles: Use (slot) | likely: 1 -> 3, MCu slot 1 -> 3 |
  | 0x04FA | u8 | 1 | Profiles: execute PI (0 off, 1 on) | confirmed: on -> off -> on |
  | 0x04FB | u8 | 1 | Profiles: execute shot (0 off, 1 on) | confirmed: on -> off -> on |
  | 0x04FC | u8 | 1 | Profiles: drop ends PI (0 off, 1 on) | confirmed: off -> on -> off; the MCu shows `/` and `-` |
  | 0x04FD | u8 | 0.1 | Profiles: limit (g) | confirmed: 0.2 -> 0.5 -> 0.2; the menu allows 0.2-1.0 |

  `state+` offsets count from the start of the state block (below).
  Hypothesis: the copy at state+0x0E leaves out the water of descale and
  purge, the lifetime counter at state+0x06 counts it (two backup intervals with such runs fit, a third does not).
  Counter widths (u8 vs u16, u24 vs u32) are not settled by one pair.
  `Profiles/Use` is named in the layout but not compared (the MCu shows
  the profile name).

  The six machine-wide rows (0x04F6, 0x04F8, 0x04FA-0x04FD) were mapped
  in a second session on 2026-12-07, one entry per step, a backup after
  each; the evidence is in the table. The bytes next to them (0x04F7,
  0x04FE and those before 0x04F6) are not mapped and not checked.

  Mapped on 2026-11-27 by editing an empty profile slot, one dose, a
  user setpoint and the eco timers at the menu, with a backup after each
  step (`levabak layout` has every entry):

  - **Pressure profiles:** four slots of 0x6B bytes from 0x04FF. A slot
    holds, by offset in the slot:

    | in slot | type | meaning |
    |---|---|---|
    | 0x00 | 9 chars | name, right-aligned and space-padded; a cleared name is nine spaces, a never-used one nine zero bytes |
    | 0x0D | 9 x (u16, u16) | pre-infusion points: time, pressure |
    | 0x35 | 9 x (u16, u16) | shot points: time, pressure |
    | 0x59 | u8, 0.1 bar | resize PI |
    | 0x5B | u8, 0.1 bar | resize S |
    | 0x5D | u8 | pre-infusion repeat |
    | 0x5E | u8, 0.1 s | pre-infusion wait |
    | 0x60 | u8 | end: 0 STOP, 1 SUSTAIN, 2 FULL POWER |
    | 0x62 | u8, 0.1 ml/s | track (flow) |
    | 0x64 | u8, 0.1 s | track (time) |
    | 0x66 | u8, s | cue |
    | 0x67 | u16, 0.1 deg | the profile's PID 1 setpoint |
    | 0x69 | u16, 0.1 deg | the profile's PID 2 setpoint |

    Mapped on 2026-12-07 (slot 4, one entry per step, a backup after each):
    0x59, 0x5B, 0x62, 0x64 and 0x66 went from `-` to 1.5 bar (`0f`), 2.5
    bar (`19`), 3.5 ml/s (`23`), 4.5 s (`2d`) and 23 s (`17`) and back;
    0x60 was set to all three values; 0x69 went from `-` to 120.0 (`b0 04`)
    and back. The two Track entries share one MCu path (`Track`).

    A point's time is stored as tenths of a second plus 1, its pressure
    as tenths of a bar plus 181; 0 means "not set". Raw pressure values
    of 1-180 were not seen; they would fit a pump power as a phase
    angle. These bytes of a slot are reserved. No step moved them, and they
    hold the same value in every slot of every backup, the never-used slot
    included:

    | in slot | value |
    |---|---|
    | 0x09-0x0C | `01 00 b4 00` |
    | 0x31-0x34 | `01 00 00 00` |
    | 0x5A, 0x5C, 0x5F, 0x61, 0x63, 0x65 | `00` |

    The six single bytes may be the high bytes of 16-bit fields; no value
    above 25.5 was set, so this is not known. A read that finds another
    value in them is refused: medewid stores nothing, keeps the reason
    (slot, offset, value found, value expected) as the last refusal, and
    the backup or apply that asked for the read goes on.
  - **Doses:** eleven records of 0x11 bytes from 0x079E, in menu order.
    In a record: 0x02 volume (u16, ml), 0x04 in, 0x06 out (u16, 0.1 g),
    0x08 ratio (u16, 0.1). The MCu shows only the fields of the dose's
    method; the others keep their old values. The first two bytes and
    the last seven (method, path, flags, profile) are unknown.
  - **PID 1 block:** 0x0132 steam beep setpoint, 0x0134 eco setpoint,
    0x0136 reset setpoint, 0x0138/0x013A/0x013C user setpoints 1-3,
    0x013E safety limit (all u16, 0.1 deg; 0 = not set).
  - **Eco timers:** 0x08AA time to eco, 0x08AC time to standby (u16, min).
  - **Warm-up program** (menu `Warm-Up`): 0x06B9 end (u16, 0.1 s),
    0x06BB signal (u8: 1 BUZZER, 2 LED, 3 BUZZ+LED), 0x06C0 vent reading
    (u16, 0.1 deg), 0x06C2 vent duration (u16, 0.1 s; 0 = `-`). From
    0x06C4 sixteen flush records of 5 bytes: time (u16, 0.1 s), duration
    (u16, 0.1 s; 0 = the flush is off), pump power (u8, the phase angle
    in degrees; the menu takes 1-180, 0 is stored as well; after a flow
    test the MCu shows it as a flow rate). The menu shows times and
    durations in whole seconds and cuts the tenths off: 2.5 s shows as
    `00m:02s`.
  - **Ramp & Soak warm-up profile** (menu `PID 1/Ramp&Soak/Warm-Up`):
    0x01AF enabled (u8), from 0x01B0 eight points of 4 bytes: time (u16,
    0.1 s) and target (u16: 0 `-`, 1 `PID`, 2-102 a heat output of
    0-100 %, from 103 a setpoint, 103 + tenths of a degree), 0x01D1
    feed forward (u8, %), 0x01DD safety (u16, 0.1 deg). The other Ramp &
    Soak profiles (Flush, Preinfusion, ...) seem to repeat every 0x30
    bytes; not mapped.

    Mapped on 2026-12-10 in one round: every field above set to a
    distinct value in the menu, one backup, then the earlier image
    restored. Flushes 1-13 and points 1-3 were seen to change; flushes
    14-16 and points 4-8 follow by the stride.

    **The menu keeps both tables sorted:** after an edit the active
    flushes (duration above 0) come first, by time, then the others; the
    set points come first, by time. A flush entered as number 13 with
    the latest time showed up as number 9. `levabak write` and
    `medewictl settings apply` refuse an edit that leaves either table in another
    order (`backup.Layout.CheckOrder`); what the firmware does with an
    unsorted table is not known.
  - **Test tables:** 0x0F54 and 0x0F55 are the flags of the flow and
    the pressure test (u8, 1 once the test ran). The flow table at
    0x0F56 and the pressure table at 0x0FA0 hold one u16 per phase
    angle (see [Pressure test program](#pressure-test-program-run-menu)
    and [Flow test program](#flow-test-program-run-menu)). `levabak`
    lists a table's points only when its flag is 1; `levabak diff`
    shows a side whose test never ran as empty, with "no test data in
    A" (or B) in the note.
  - **Checksum:** 0x0087 is an XOR over the settings. In every one of 16
    backup pairs its change equals the XOR of the changed settings
    bytes. Covered for certain: 0x0128-0x08AC. Not covered: the state
    block below it and the test tables from 0x0F54. `levabak write
    --set` edits an entry and XORs the change into 0x0087; it refuses a
    change outside 0x0128-0x08AC. Replaying the menu edits between
    consecutive backups this way gives the machine's own image, checksum
    included, in each of the 11 pairs where only known entries changed.
  - **Dump file form:** 16-byte records, upper-case hex, and the short
    end record; `levabak write` without `--set` gives each of the 17
    backup files back byte for byte.
  - **State block:** the counters and the current setpoints sit in a
    30-byte block that moves. It was at 0x0021 until 2026-11-21 and at
    0x003F on 2026-11-27; the old place is zeroed. Its second byte (the
    run counter above) had wrapped in between, so the block seems to
    move by its own length every 256 counts (wear levelling). The
    setpoint is saved here, outside the checksum. `levabak` finds the
    block per image: the one run of non-zero bytes in 0x0003-0x0082
    (`backup.Block.Find`), and `levabak diff` compares it by meaning
    across a move. Where the block goes after 0x005D, and what its
    first byte (0x06 so far) means, is not known.

  `levabak check` cross-checks every entry that has a number in the MCu
  against the EEPROM. All backups of 2026-11-16 to 2026-11-27 pass.

## Web interface of the Wifi chip (port 80)

Read on 2026-11-30 with GET requests only (pages, scripts, status
endpoints).

- It is the esp-link web interface under the vendor's name: version
  string `ito 1.1 - 2019-06-30`, and the home page names esp-link as
  its base. The same page describes port 2323 as the session below
  found it: the first received character resets the controller and
  starts the bootloader, then the port is a transparent bridge.
- **It has no login, and it writes with POST:** `/console/reset` resets
  the controller, `/console/send` sends text to it, `/console/baud`
  changes the serial speed, `/log/reset` restarts the Wifi chip, and
  the Wifi, MQTT and services forms change settings. medewi and agents
  send GET only (`CLAUDE.md`).
- **Syslog** (services page) forwards the Wifi chip's own debug log by
  UDP: HTTP requests, connections accepted on port 23, Wifi events. No
  machine data. Off by default (no host).
- **MQTT** (protocols page) has two parts. The chip can publish its own
  status, `{"rssi": …, "heap_free": …}`: signal strength and free
  memory. And it can relay topics for the controller, which the
  controller would have to ask for in SLIP frames on the serial line;
  no vendor manual mentions MQTT, SLIP or syslog, and nothing suggests
  that leva! does. Off by default.
- Read-only status as JSON: `/system/info` (reset cause, baud rate,
  free memory, flash partition), `/mqtt` (settings, plus the status
  value with the RSSI even while MQTT is off), `/services/info`,
  `/log/text` (the debug log), `/menu`. Pages come gzip-compressed
  only: a client must accept gzip.

Read again on 2026-12-23, one GET each:

- The JSON endpoints answered in HTTP/1.0, uncompressed although gzip
  was offered.
- The status value of `/mqtt` is a JSON text inside the JSON:
  `"mqtt-status-value":"{\"rssi\":…, \"heap_free\":…}"`. medewid polls
  it ([deployment.md](deployment.md), "Wifi signal").
- `/log/text` holds about the last 1400 characters and drops the oldest.
  Its times are milliseconds that wrap, so they give no date and no
  uptime. Other requests add a line each, with their duration and the
  free memory (`h=`).
- Free memory depends on the page being served: about 23 kB during
  `/mqtt`, 15 kB during `/system/info`.
- `/system/info` gave the reset cause `6=external`; it has no uptime.

## Bootloader port (2323)

Two sessions on 2026-11-30, both by the barista with `socat`, `picocom`
and `sx`, following
[runbooks/eeprom-restore.md](runbooks/eeprom-restore.md). The first
restored an unedited backup (decision 0008, #83). The second, on the
operator's decision the same evening, restored an image with one
change made by `levabak write --set`. The wire logs stay in `private/`.
The dialogue and the timing were the same in both; the numbers below
are from the first. At the time the rule was that no medewi code and
no agent connects to this port; since
[decision 0009](decisions/0009-bootloader-access.md), `levarestore` may
(its first run is below).

Five more sessions on 2026-12-01, by the barista with the same tools,
on the operator's word (decision 0008, amended). In order: (1) a silent
listener on port 23 beside the bootloader connection, then `q` from the
menu; (2) a `q` sent from port 23 into the menu, then the bootloader
connection closed while port 23 listened; (3) an unedited image whose
transfer stopped after 41 blocks, with the connection held open (the
terminal program died without a cancel); (4) the first 30 lines of an
edited image, sent as a complete XMODEM transfer; (5) a full edited
image, with the connection cut after 41 acknowledged blocks. In (4) and
(5) the edit was one setting. Its bytes and the checksum byte all lie in
the first 8 blocks. One more bootloader session was opened by accident
while medewid still held the machine (see "The line is shared"). The
numbers of the first list are from 2026-11-30, the new ones from
2026-12-01.

The first restore by `levarestore` on 2026-12-04, by the operator at
the terminal with the prompt (decision 0009): a fresh, unedited backup,
taken a few minutes before. No wire log was kept and no times were
noted, so this run adds two findings and no numbers.

- **Closing right after the last acknowledgement works.** The tool
  closes the bootloader connection as soon as the end of the transfer
  is acknowledged; every session by hand had waited 30 s or more. The
  image went in 91 blocks, the firmware came back within the tool's
  90 s, and the `MCm` read-back was identical to the image sent, byte
  for byte.
- **The stream check stops a restore while medewid holds the machine.**
  A first try without `medewictl machine release` ended in `not started:
  nothing was sent. Another client holds the machine`: the tool saw
  medewid's report stream where the idle banner should be, and sent
  nothing to the bootloader. After the release the same command ran
  through.

The first apply by medewid (`medewictl settings apply`) on 2026-12-07, by the
operator at the terminal with the question (decision 0009): one
setting, `PID 1/Eco`, with the machine in standby. No wire log was kept.

- **The whole run went through as designed:** medewid ended its own
  session, the image went in 91 blocks, the machine came back, medewid
  switched it to standby again, and both read-backs agreed. A new plan
  was made 2 min 2 s after the plan of the apply, so the run, the
  question included, took less than that.
- **No setting changed by itself across the restart.** The `MCm` read
  back was identical to the image sent (counters aside), and in the
  `MCu` only the changed setting differed from the dump of the plan.
  This is one run, from standby.
- **`PID 1/Eco` is at the offset the layout gives it** (it was marked
  "likely"): the menu showed the new value after the restart.

- **The restore writes, and an edited image is accepted** (second
  session). The image was a fresh backup with `Eco/Eco` set from 45 to
  46 min, which changes one settings byte and the checksum byte 0x0087.
  After the restart the machine kept all its settings, the menu showed
  46, and the backup taken then has an `MCm` image identical to the
  edited one, byte for byte; `levabak diff` shows the one setting and
  the two bytes. So `levabak write` fixes the checksum the way the
  firmware expects it.

- **Before the first byte** the port is a second view of the
  controller's serial line: the idle banner `$id: leva! (3.2)` arrives
  about once a second, as on port 23. Connecting changes nothing at the
  machine.
- **Entering:** the first data sent (here CR LF) resets the controller.
  270 ms later the bootloader prints

  ```
  Connected to AVR

  (q)uit (c)lear (f)lash (e)eprom (r)eset (p)ass-through (b)ootloader (s)ignal
  ```

  as one line, without the "or" of the manual. Line ends are CR LF, and
  an empty line precedes each text. The menu line then repeats about
  once a second for as long as no command comes (20 times in 20 s). The
  menu came 213 ms after the first data in one session and 270 ms in
  another. A first `e` typed without a RETURN before it is the first
  data on the connection: it only resets the controller and never
  reaches the menu. The terminal program then waits for a `C` that does
  not come (seen 2026-12-01).
- **`e`** needs no RETURN: 12 ms after the letter the bootloader prints
  `Waiting for XMODEM...` (shorter than the manual's text). The first
  `C` follows 0.5 s later, then one `C` a second. 19 of them passed
  before the transfer started; the manual gives 60 s.
- **The transfer** is plain XMODEM-CRC: 128-byte blocks, each answered
  with ACK, EOT answered with ACK. The file was the stored `MCm` text
  with CR LF line ends and the short end record `:00000001F`, 11532
  bytes: 91 blocks, the last padded with 0x1A. No block was repeated.
  A block took 0.2 s on average (0.13 to 0.30 s), 18 s in all.
- **After the transfer** the bootloader was silent: no text, no menu.
  The same silence follows a refused file (see "The end of a
  transfer"). `q` sent 34 s after the EOT got no answer, and neither did a CR LF 6 s
  later. Pressing the encoder did nothing either, short or for five
  seconds (the manual says it leaves the bootloader). The controller
  did not restart by itself.
- **The display** stayed black the whole time the bootloader ran
  (operator).
- **The beeper:** the machine beeps twice, pauses, and repeats this from
  the start of the menu until `e` is typed (operator, 2026-12-01). The
  note of 2026-11-30 that there was no beep was wrong. The double beep is
  normal.
- **Leaving:** closing the TCP connection brought the firmware back, as
  the stock esp-link source says (it resets the controller when a
  programming connection closes). The machine started as after a
  power-on, with the display back at once (operator).
- **The line is shared** (2026-12-01). The bootloader connection and a
  connection on port 23 get the same bytes at the same times, in both
  directions: a `q` sent from port 23 made the bootloader answer `Exit`.
  This matches the esp-link source, which sends the serial output to
  every connection and passes the input of any connection on. Menu keys
  are single lower-case bytes, from either port. By accident one session
  was opened while medewid still held the machine and streamed reports.
  When its stream stopped, medewid sent `MCr`, and the bootloader took
  the `r`: it printed `Reset AVR` and was silent from then on (`q` and
  RETURN got no answer). Of the upper-case letters only `C` was seen:
  it did nothing. `E` was not tried; the ito manual (p. 34) says it
  clears the EEPROM. The settings were intact afterwards. `MCb` and `MCf`, which a backup sends, hold the
  menu keys `b` and `f`. Release the machine before any bootloader
  session.
- **`q` from the menu** (2026-12-01): `Exit` 5 ms after the key, and the
  firmware's greeting 0.4 s after that. After a `q` the bootloader
  connection stays open. Closing it resets the controller once more,
  and the greeting came within 1.2 s. Input on the bootloader
  connection after `q` reaches the firmware, as the esp-link source
  says (read, not seen).
- **The firmware's greeting** (2026-12-01), on every start: the line
  `PID #1` and then the help text that `MCh` prints. The first banner
  follows 1 s later.
- **The end of a transfer** (2026-12-01). Records are stored as they
  arrive (seen for the first blocks of a refused and of a cut
  transfer), not at the end of the transfer.
  - A complete XMODEM transfer of the first 30 lines of an edited image
    ended without an end record. The bootloader did not answer the EOT
    with an ACK. 57 ms later it sent 49 CAN bytes, CR LF and `BAD
    FORMAT` (no line end after it), and was silent from then on. The
    records that had arrived were stored all the same: the edited
    setting changed (its bytes lie in the first 8 blocks).
  - A transfer cut after 41 acknowledged blocks (connection closed): the
    machine came back with the new value and a matching checksum. The
    edit and the checksum byte lie in the first 8 blocks, so this shows
    that those blocks were stored. The later blocks equalled what the
    machine already held, so the session cannot show whether they were
    written. A cut between the block of the checksum and the block of
    the setting was not tried. It would leave a new checksum with an old
    value.
  - A sender that stopped after 41 blocks with the connection held
    (unedited image): the bootloader waited in silence for about 30 s.
    No timeout was seen.
- **Afterwards** the machine heated to its setpoint: the restart
  dropped cold mode, as every restart does. The backup taken six minutes later has an `MCm`
  image identical to the one sent, byte for byte, the state block and
  its counters included.

Open:

- Whether the bootloader or the firmware rejects an image with a wrong
  checksum. Not tried. The manual says a bad checksum resets all
  settings.
- What `c f p b s` print or do in the menu. Never tested: they are
  destructive or leave the bootloader.
- What else makes a format bad, and what the bootloader does with a bad
  record in the middle of a transfer. Only a missing end record was
  seen.
- What the bootloader does when the sender cancels (CAN CAN). The
  terminal program died without sending it.
- Whether the encoder works from the menu. After a transfer it did not.
- The time from closing the bootloader connection to the firmware's
  greeting. It is known only as "within 1.2 s", and only for a close
  after `q`.
- What the heater outputs do while the bootloader runs. Nothing was
  noticed from outside.
- Whether LF line ends and the standard end record `:00000001FF` are
  taken as well.

## Autotune

From the raw logs of three runs (2026-11-16, two on 2026-11-19), each
12.5-13.5 min, autotune config Safety 1.5, Power 30 %, Wait 2 min, Cycles 3:

- Report mode `ATN`. The setpoint shows 88 - Safety 1.5 = 86.5; PID terms,
  Kc/Ti/Td, windup and dT/dt are masked; temperature and heat stay live.
- Relay test with hysteresis: the heater switches on when the temperature
  falls to 86.3 (setpoint - 0.2) and off when it rises to 86.65
  (setpoint + 0.15), in every run.
- The first phase (heat 0 %) is not a fixed 2 min Wait: it lasted 126, 112
  and 108 s and always ended at the switch-on threshold.
- Then one pulse at Power 30 % (24.2 s in all three runs), then three
  cycles at 18 %: heater on 32-33 s, periods (on to on) 149-165 s,
  temperature 86.15-87.70 deg C. The swing after the 30 % pulse reaches
  88.4-88.5.
- The new constants follow from the cycles:
  - Kc = 0.6 Ku (Ziegler-Nichols), with Ku = 4 d / (pi a), d half the 18 %
    step and a half the temperature swing: 8.87 computed against 8.8-9.0
    stored.
  - Ti = 0.445 x the mean of the three periods in all three runs (within
    0.3 s; the textbook rule would be 0.5).
  - Td = Ti / 4.
- Run-to-run scatter: Ti 67.2-72.3 s (+-4 %), Kc 8.8-9.0.
- LCD: `PID 1 WAIT` blinking; a check mark after the 30 % pulse; a bar
  grows by `██` per cycle; after Cycles = 3 back to `PID`, new constants
  live (also in EEPROM: 0x0173..0x0177 above).
