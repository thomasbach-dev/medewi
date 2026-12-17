# Medewi — Use Cases

Medewi is a per-coffee recipe system with guided brewing and automatic shot
logging for espresso machines running the [leva!](https://www.softwareandcircuits.com/)
firmware (softwareandcircuits "ito" controller). The reference machine is a
Rancilio Silvia with the ito retrofit, leva! 3.2, reachable over the LAN on
leva!'s plain-text TCP interface (port 23).

## Personas

- **The barista** — dials in coffees, tweaks pressure profiles and
  temperatures, wants better repeatability without being forced into a
  science experiment on every shot.
- **The regular** — wants a great coffee without coping with the machinery;
  has "their usual" and needs guidance through the process.

A household detail that shapes everything: coffee is bought in variety,
portioned into single doses, and frozen. Several coffees are "active" at any
time (e.g. a darker roast for cappuccino, a lighter one for long espressos),
each with its own grind setting, temperature, pressure profile, and target
output — state that currently lives in the barista's head.

## UC1: Guided drink preparation (regular)

1. Pick a drink on a phone: cappuccino, americano, maybe café crème.
2. The system answers: which coffee to fetch from the freezer, which grind
   setting to set on the grinder.
3. The system pushes the matching machine settings (temperature, pressure
   profile, dose volume) — the machine's brew button then "just does the
   right thing".
4. The regular grinds, tamps, presses the brew button on the machine.
5. Optional guidance for the rest of the drink:
   - *Americano*: "place the cup under the wand, open it, press go" — the
     machine doses the right amount of hot water (it meters flow).
   - *Cappuccino*: bring the boiler to steam temperature (leva! has a PID2
     for this, though the vendor recommends keeping the steam thermostat —
     a safety decision still open), then guide through steaming.

Status: the panel's first view does steps 1 and 2 and names the button
to press: the regular picks a drink (described in the barista's words)
and reads which coffee to fetch and the grinder setting. Her pick makes
the shot count for that recipe. medewi does not set the machine yet; it
warns when the machine has another profile selected than the recipe
wants ([#133](https://github.com/thomasbach-dev/medewi/issues/133)).

## UC2: Everyday coffee, zero friction (barista)

Pick the coffee, see its current parameters, brew. No data entry, ever.
Telemetry is captured silently. The system must never turn an ordinary
morning coffee into an experiment.

Status: a default recipe (`medewictl recipe default ID`) is what a new
shot links to when it ends, with no data entry. A shot with nothing to
link to is stored unlinked, and that is fine. The regular's one-off
choice is the next recipe (`recipe next ID`, or a tap on the panel),
good for one shot or 30 minutes. The panel's barista view shows the
recipes with their parameters and the last shot.

## UC3: Recipe management

Each (coffee, drink) pair has one living "ideal parameter set": grind
setting, dose in, temperature, pressure profile, target volume out.
Adjusting it right after tasting *is* the logging gesture; the edit history
*is* the dial-in journal.

Status: the store holds recipes per batch and drink, in versions, and
`medewictl recipe` adds and shows them. A version names its profile from
the library (`--profile`). Loading a recipe onto the machine is still
to come. The version journal has its
shots now: each shot is linked to the version that was current when
its pump started, and `medewictl brew list` shows it with what the machine
reported. It marks where a shot ran with another profile or
temperature than its recipe says
([decision 0010](decisions/0010-recipe-data-model.md)). On the panel the
barista adjusts a recipe right after the shot: a new version with
another grind setting or target out. The temperature is not set there
until [#132](https://github.com/thomasbach-dev/medewi/issues/132) is
settled.

## UC4: Dialing in a new coffee

A trajectory, not a session: every shot is a real drink; after tasting, one
adjustment is recorded and takes effect at the next drink — possibly days
later. Starting points may come from an AI discussion. Machine-side changes
(a new pressure profile, a changed dose volume) are part of the record.

Status: "shots of this coffee" on the panel lists a coffee's shots,
newest first, with a line where the recipe's version changed, and a
shot's chart draws the previous shot of the coffee behind it.

## UC5: Automatic shot logging

Machine telemetry (pressure, flow, temperature, time) is captured per shot
without user interaction, and stays comparable over time to detect drift in
grind, machine, or technique. The leva! firmware stores no shot curves —
only its live telemetry stream carries them — so an always-on daemon is
required (see [architecture](architecture.md)).

## UC6: Export & AI-assisted improvement

Recipe history and shot telemetry are easily exportable in an LLM-friendly
format, so the barista can discuss improvements with an AI and feed the
result back as a recipe adjustment. The loop: taste → record → export →
discuss → apply next time.

Status: `medewictl export` writes one JSON document: coffees, batches,
recipes with every version and its note, the shots linked to each
version (with what the machine reported, the deviation, grams in and
out, the verdict, and with `--curve` the curve) and the profiles they
refer to. It can be limited to a coffee, a batch, a recipe or a time
range. The document explains itself, so an agent needs nothing else.
The result comes back as a new version: `medewictl recipe set ID …
--note "why"`. A new profile reaches the machine with `medewictl settings apply`
and the library with the next machine read.

## UC7: Monitoring

Machine health lands in a Prometheus/Grafana stack: reachability, power
state, boiler temperature and setpoint ("machine is warmed up", "machine
left on" alerts), shot counter and water throughput (descaling and
flow-meter-recalibration reminders). The same plumbing captures shot
telemetry — the exporter is on the critical path for UC5.

## UC8: Shot visualization & notes

Watch the running shot live on a phone — pressure (and its setpoint), flow,
volume, temperature — then browse the history and the finished shot's
curves afterwards. Right after tasting, an optional one-line note/verdict
can be attached to the shot: the lightweight end of UC3's journal.
Observation only; never required (UC2's anti-goal holds).

Status: the barista's view draws a shot's curves (pressure and its
setpoint, temperature and its setpoint, flow, heating, volume, the
flow-meter ticks): live while the pump runs, with a clock, and on each
finished shot's card and page. The previous shot of the same coffee is
drawn pale behind it; another one can be picked. Each curve can be
switched on and off, and the browser keeps the choice. Turned sideways,
a phone shows the chart over the whole screen. "Shots of this coffee"
lists one coffee's shots with what changed between the recipe's
versions, and "older" lists every brew by day. The note, grams out and
"Move to…" sit on the finished card. Charts of programs (warm-up,
descale) wait for [#12](https://github.com/thomasbach-dev/medewi/issues/12).

## UC9: Maintenance tracking

"When did I last backflush / descale / deep-clean?" answered without a
notebook. Detected program runs (backflush, descale) timestamp themselves;
manual entries cover what the stream cannot tell (detergent vs plain-water
backflush) or the machine cannot see (group gasket, shower screen, water
filter). Reminders derive from UC7's throughput counters; the panel shows
last-done/due per kind.

Status: the manual half exists as `medewictl maintenance`: entries of six
fixed kinds (backflush with water, backflush with detergent, descale,
group gasket, shower screen, water filter), each with a time and a note,
and the last time per kind. Detected runs, reminders and the panel are
still to come.

## UC10: Coffee inventory

The coffees in the house are entities (name, roaster, roast date); since
beans are portioned into single frozen doses, the inventory unit is the
dose. A "current coffee" is selected once; every shot links to it and
consumes a dose, so "how much is left" is an exact count, not an estimate.
First slice of the recipe schema behind UC2/UC3.

Status: roasters, coffees and batches exist, with `medewictl roaster`,
`coffee` and `batch`. A batch is one portioning of a coffee, with its
grams in, basket and frozen doses; the list shows the doses left. Every
shot linked to a recipe of the batch counts one dose, if it started
at or after the batch was portioned. The barista corrects the count with
`batch correct`.

A new coffee is dialed in on the open batch: a first-guess recipe
(`recipe add --batch`), `recipe default`, trial shots, a new recipe
version per change, then the portioning. Trial shots before the
portioning do not use up doses. `medewictl check` lists what is not in
order (a coffee without a batch, a batch not portioned or without a
recipe, no doses left, shots without a recipe) and prints the command
that fixes each; `medewictl status` shows how many there are. The steps:
[inventory-workflow.md](inventory-workflow.md).

## UC11: Machine settings visibility

Decode the firmware's settings backups (MCu/MCm) and list the machine's
current configuration as readable name/value pairs; diff two backups to
see what changed. Feeds UC6 (an AI cannot discuss settings it cannot see)
and provides the read-back half of verify-after-write for any future
settings push. The license key inside the dumps is always redacted and
dumps are never committed.

Status: `levabak` (offline, `backup/`) decodes the MCu menu tree and the
known EEPROM entries, checks a backup for damage and diffs two backups.
It also decodes the curves of the flow and the pressure test from the
EEPROM, so a diff of two backups shows how the pump curves changed.
`levabak write` makes a new image file with edited entries and a fixed
checksum. `levarestore` sends a stored image to the machine's
bootloader and reads it back
([decision 0009](decisions/0009-bootloader-access.md)), and
`medewictl settings apply` changes settings the same way: an edited image, a
plan, the barista's yes and read-backs. Both have run on the machine
([machine-behaviour.md](machine-behaviour.md)). `medewictl settings backup`
still only fetches the files.

## UC12: Machine tuning

Shorten the warm-up ("time to first good shot") and tune the heating
algorithm — leva!'s PID parameters — by measure-and-compare: capture a
baseline, change one variable via the machine's menu, compare the
transients. The software provides evidence and comparisons; until a
guarded write path exists, hands stay on the machine's own menu.

## UC13: Firmware updates

The rare firmware update gets an orchestrated procedure, not ad-hoc
bravery: release the machine, take a settings backup, let the **vendor's
flasher** do the flashing, then run the conformance suite as the
post-flash gate and diff the settings backups (UC11). The flashing itself
stays outside medewi — see the bootloader constraint below. The
procedure: [runbooks/firmware-update.md](runbooks/firmware-update.md).

## UC14: Wear tracking

"Is the pump getting worse? Is the sensor's glue joint failing?" answered
early enough to order a part before it breaks. The parts that wear: the
pump and the hydraulics around it (non-return valve, 3-way valve, OPV),
the temperature sensor and its glue joint, the heating element, the SSR,
the steam thermostat, and the pressure sensor and flow meter themselves.

## UC15: Profile editing

Keep a handful of pressure profiles at hand and try a new coffee with
each of them (UC4). Today a profile is entered point by point with the
rotary encoder, which is slow enough that it rarely happens. The barista
edits profiles and dose amounts on a screen, sees them as curves, keeps
more of them than the machine has slots, and loads the ones in play onto
the machine. How they get there:
[decision 0007](decisions/0007-settings-write-mechanisms.md).

Status: the library holds what the machine held. medewid reads the four
slots and the doses (`medewictl machine read`), keeps every profile it
has seen, and lets the barista name, archive and trace them
(`medewictl profile`). Nothing is written to the machine by this: editing
on a screen, curves and loading a profile are still to come.

## Constraints

- Live in-shot control stays on the machine (rotary encoder = pressure,
  click = stop brew). The software never touches a running shot.
- The default path never forces data entry (anti-goal: mandatory science).
- Bytes go to the leva! bootloader port (2323) only through
  `bootloader.Restore`, called by `levarestore` and medewid's apply
  ([decision 0009](decisions/0009-bootloader-access.md)): the first byte
  sent there resets the controller, so each restore needs the barista's
  yes. Nothing else in medewi connects there. The restore by hand in
  [runbooks/eeprom-restore.md](runbooks/eeprom-restore.md) stays as the
  fallback ([decision 0008](decisions/0008-manual-restore-probe.md)).
