# The recipe data model, record first — design

Covers #43 (coffee inventory) and the model half of #47 (recipe
execution). Serves UC2, UC3, UC4, UC5, UC6, UC8 and UC10 in
[use-cases.md](../../use-cases.md). Builds on
[decision 0007](../../decisions/0007-settings-write-mechanisms.md), which
left the data model open, and on the profile and dose layout in
[machine-behaviour.md](../../machine-behaviour.md) (mapped on
2026-11-27).

## Intent

Today every setting around a coffee lives in the barista's head: grams
in, grind setting, profile, temperature, target out. That is why no more
than two coffees are open at a time, and why a shot in the brew database
cannot say which coffee it was or what it was meant to be.

The first piece gives all of it one place. For every shot medewi holds
the coffee used, grams in, grams out, the recipe that was intended, the
profile and temperature the machine was really set to, and the measured
curve. The barista gets it out in a form an agent can work with, and
marks one recipe as the default: the daily driver.

medewi records. It does not set the machine in this piece. The machine
is still set by hand at the encoder or with `medewictl apply`.

## Goals

- A model for coffee, batch, drink, profile and recipe that holds what
  the barista described (below, "What the barista said").
- Every shot is linked to a recipe version without any interaction on an
  ordinary morning.
- Every shot records what the machine reported next to what the recipe
  says, and medewi shows where they differ.
- An export of recipes, their history and their shots for an agent.
- A count of the doses left per batch.

## Non-goals

- Loading a recipe onto the machine, and any rule for the four profile
  slots. That is the next piece, on top of these tables.
- New machine commands. This piece sends only what medewid sends today
  (`MCu` and `MCm` dumps are on the read-only whitelist).
- A curve editor for profiles. Profiles enter the library by reading
  them from the machine.
- Guided mode and the regular's view (UC1).
- A Bluetooth scale. Grams out are typed in when the barista weighed.
- Grinder and basket as things of their own. The basket is a text on
  the batch.
- The data model for machine programs (#12).
- Ramp & Soak. Its programs are settings of the whole machine, not of a
  profile or a dose, so they are not part of a recipe. What they do to a
  shot is in the brew's curves (temperature, setpoint, heating power).
  When the barista starts to change them, they can join the machine
  read, which already keeps a history a brew can be held against.
- Whether the machine was at temperature when a shot started. The
  brew records the setpoint and the temperature curve, nothing derived.
  A good rule needs more captures than there are; it has its own issue.
- Migration of the existing database (see "The database starts empty").

## Anti-goals

- **Mandatory data entry.** A shot pulled with no phone in reach must be
  recorded in full and linked to the default recipe. Nothing may wait
  for an entry (UC2).
- **A wrong link that looks certain.** A shot filed under the wrong
  coffee spoils the journal. Every link says how it came about, and a
  shot that fits another recipe better is flagged.
- **A recipe that changes under old shots.** A shot must always show the
  recipe as it was when the shot was pulled.

## What the barista said

These are the barista's statements; the model follows them.

- Coffee is bought in variety. A bag is opened, a few shots find the
  right grams in, then the bag (in future about 300 g of it) is weighed
  into single doses and frozen. The grams in are settled at that moment
  and bind the doses to one basket.
- A later portioning of the same bag can use another basket and other
  grams in. Its recipes start completely new. Both portionings can be in
  the freezer together, each with its own recipes.
- Profiles are a small set, kept and reused: today `DARK` and a soak
  profile, more in future. The profile is selected first, then a dose is
  run. Doses and profiles are not coupled on the machine.
- When a profile is changed for one coffee, the other coffees that use
  it stay as they were.
- Temperature follows the roast (88–90 °C dark, 92–94 °C medium). The
  ratio follows the drink (1:2.5 to 1:3 for cappuccino, 1:2 down to
  1:1.5 for espresso), and each ratio probably wants a slightly
  different profile.
- The target is grams out. The machine counts millilitres at the flow
  meter. At dial-in the barista adjusts the dose's volume until the
  scale shows the right weight; after that the volume is trusted. The
  scale has no Bluetooth and is not always under the cup.
- After a setpoint change the boiler is quick, but the group needs time.
- A shot goes to the default recipe. A tap before or after the shot
  changes that, and medewi flags a shot whose profile and temperature
  fit another open recipe better.

## Approaches

**A. Record first (picked).** medewi gets the full model. The machine is
set by hand or with `medewictl apply`. Recipes are lists of versions,
profiles are fixed once stored and are read from the machine, each brew
records what the machine reported next to what the recipe says. No
machine writes. Loading comes later on the same tables.

**B. The machine is the record.** medewi stores no recipes. A brew gets
a coffee link and the observed settings; "the recipe" is what the last
good shot ran with. Smallest. It has no place for what the machine
cannot see (grind setting, target out, grams in), and it cannot tell a
shot that deviated from the intention.

**C. Record and load together.** A, plus medewi writes a recipe's
profile, dose and temperature to the machine on selection. It is the end
state, but it waits on a rule for the four slots and on an answer to
the restore's cost (a reset, about a minute) and the group's
temperature lag for every recipe switch.

The barista picked A: it delivers the record now, depends on nothing
open, and the data it collects (which recipes are really switched
between, and how often) is what the loading design needs. B drops what
the barista most wants out of the head.

## The model

```
roaster ──< coffee ──< batch ──< recipe ──< recipe version ──< brew
                                    │              │
                                  drink         profile  (fixed once stored)

machine read ──< slot (1–4) ── profile
             └─< dose (11)
```

### Roaster

Its own record, because several coffees come from the same roaster:
name, location (the city only, not an address), website, notes. Only
the name is required. A coffee points to one roaster or to none.

### Coffee

The bag: name, roaster (optional), roast date (optional), the day it
was first frozen (optional), notes.

Roast date and first freeze date together give the age at freezing:
how long the coffee degassed before the freezer more or less stopped
it. medewi shows that age in days wherever it shows the coffee, and
the export carries both dates and the age.

### Batch

One portioning of a coffee.

- the coffee, the day it was opened
- grams in per dose, basket (text), number of doses frozen: all three
  may be empty at first, because the first shots of a bag are pulled
  before it is portioned
- the day this batch was weighed and frozen (optional; a date the
  barista gives, today by default when the batch is portioned)
- a correction count (doses lost, given away, found)
- finished or not

The batch's day is separate from the coffee's first freeze date: the
bag can go into the freezer once and be weighed into batches later.
The dose count uses neither date; it keeps counting from the moment the
portioning was entered. (Call: when the coffee has no first freeze date
yet, portioning its first batch sets it to the batch's day.)

Doses left = doses frozen − shots linked to the batch after the
portioning + correction. Every linked shot counts, also a truncated one
that looked like a shot, and also one with a suggestion that was not
taken: a shot counts for the batch it is linked to. The correction
covers the rest. A batch is **open** while it is not finished.
medewi does not finish a batch by itself when the count reaches zero; it
shows the zero. (Call: counts drift, and a batch that vanished by
itself would take its recipes out of the hint.)

### Drink

A name: espresso, cappuccino, americano. The barista adds drinks. A
drink carries nothing else in this piece; the ratio lives in the recipe.

### Profile

A pressure profile as the machine holds it in one slot
(machine-behaviour.md, "Pressure profiles"): up to nine pre-infusion
points and nine shot points (time, pressure), pre-infusion repeat and
wait, the end mode, and the profile's own PID 1 setpoint if it has one.

- A stored profile never changes. An edit on the machine gives a new
  profile.
- A profile is stored as decoded fields only; the slot's bytes are not
  kept. Two profiles are the same profile when all their fields are
  equal, the label left out.
- This needs the slot to be decoded completely. Today 86 of its 107
  bytes are mapped. The other 21 are the same in all four slots of all
  30 backups, and the profile menu has entries that are not mapped yet:
  `Resize PI`, `Resize S`, two `Track` values, `PID 2` and `Cue`. A
  mapping session like the one of 2026-11-27 (change one entry of slot
  4 at the menu, take a backup, compare) assigns the bytes to them. It
  comes before slice 2.
- A byte that no menu entry moves in that session is recorded as
  reserved, with the value it always has. A machine read that finds
  another value there is refused with a message that names the byte, so
  that no setting is dropped without anyone noticing. (Call.)
- A profile has the label the machine showed (9 characters) and a name
  in the library, which the barista may change, e.g. "soak, 2 s
  shorter". (Call: two variants would otherwise carry the same label.)
- A profile may name the profile it was made from. medewi proposes one
  when a slot's content changes between two machine reads and the label
  stays; the barista can change it. This chain is how a profile that
  changed over time is carried in the library: each state is its own
  profile, and the chain shows them as one line of descent, the newest
  first.
- A profile can be archived. An archived profile stays in the database
  and under every version and shot that refers to it; it only leaves
  the lists one picks from. Archiving can be undone. A profile that sits
  in a slot of the last machine read, or in the current version of an
  open recipe, cannot be archived.
- A profile records where it came from. In this piece the only origin
  is a machine read. The model does not depend on that: a profile is
  its own record and does not need a slot or a read to exist. Later
  pieces can add profiles made in medewi (the curve editor) or imported
  from a file, as further origins, without a change to the tables.

### Machine read

What the machine held, as medewi last read it from an `MCm` dump: the
firmware, the four slots (label and profile, or empty), the slot in use,
the eleven doses (name, volume, in, out, ratio), the PID 1 setpoint,
the time.

- A read happens on request (`medewictl machine read`), after every
  apply's read-back, and whenever a client fetches a backup through
  medewid. medewid takes no dumps by itself in this piece.
- Reads are kept as history. A read equal to the one before only moves
  that read's "last seen" time. Equal means: the fields listed above
  are equal. The image's counters are not compared.
- When the state block that holds the PID 1 setpoint cannot be found,
  the read is stored with an empty setpoint.
- A read from a damaged dump is refused, as a damaged backup is today.
- New slot contents become library profiles as part of the read. In
  this piece that is the only way a profile enters the library; the
  model allows others later (see Profile).

medewi cannot see an edit at the encoder until the next read. It
notices one case by itself: the stream names a selected profile whose
label is in no slot of the last read. Then it marks the machine read as
stale and says so in the status. An edit of points under an unchanged
label goes unseen until the next read. This limit is accepted for this
piece.

### Recipe and recipe version

A recipe belongs to one batch and one drink; there is at most one per
pair. It is a list of versions. A version holds:

- the profile
- the temperature (°C)
- the grind setting (text; call: grinder scales differ, and "2.4" or
  "12 + 3 clicks" must both fit)
- the target out (g)
- the machine dose used and its volume (ml), both optional: the volume
  is what the barista found on the scale at dial-in
- a note: why this change
- the time

A change after tasting adds a version; no version is ever edited. The
newest version is the current one. The ratio is not stored: it is
target out divided by the batch's grams in.

The list of versions with their notes is the dial-in journal (UC3,
UC4). A new batch has no recipes. Nothing is copied from an older batch
of the same coffee.

### Default and next

- The **default** recipe is the daily driver. It stays until the barista
  changes it.
- Finishing a batch clears the default and next if they point into it,
  and the command says so. Shots then link to nothing until a new
  default is set. (Call: an unlinked shot is visible and easy to move; a
  shot linked to a finished batch is the wrong link the anti-goals
  name.)
- **Next** is the tap before a shot: "the next shot is this recipe". It
  holds for one shot, or for 30 minutes if no shot comes. (Call: a
  deviation is the exception; a choice that stays would turn a
  forgotten tap back into wrong links for days.)

### Brew

The brew row keeps what it has today and gains:

- the recipe version it belongs to (shots only; a flush has none)
- how the link came about: `default`, `next`, `moved` (changed
  afterwards), or none
- what the machine reported when the pump started: the selected
  profile's label, the setpoint, and the profile from the last machine
  read whose slot has that label (empty when the read is stale or has
  no such label)
- grams in, when they differ from the batch's (the shots before
  portioning)
- grams out, when weighed
- the suggestion, if any (below)

The existing one-line note stays as the verdict.

A shot is linked when it closes: to the next recipe if one is set and
still valid, else to the default, else to nothing. A truncated brew
that looked like a shot is linked the same way. Moving a shot to
another recipe links it to that recipe's version that was current when
the shot started (the first version if the recipe is younger than the
shot), and sets `moved`.

**Deviation and suggestion.** When a shot closes, medewi compares what
the machine reported with the linked version: the profile, and the
setpoint against the temperature. If they differ, it looks at the
current versions of all recipes of open batches. If exactly one matches
both profile and temperature, that recipe is stored as the suggestion.
medewi never moves a shot by itself. A shot with a deviation and no
single match is shown as deviating, per field.

The profile cannot always be resolved: there is no machine read yet,
the read is stale, no slot or two slots carry the reported label, or
the version has no profile. The rule (call): compare profiles when both
are known; else compare the reported label with the label of the
version's profile; if the version has no profile, the profile is
"unknown" and is not compared. Unknown is never a deviation, and a
suggestion needs a profile or label match, never the temperature alone.

The temperature compared is the setpoint the stream reported when the
pump started, against the version's temperature, wherever the machine
took that setpoint from. A profile can carry its own PID 1 setpoint; no
capture shows yet whether the stream then reports it. A version's
temperature may differ from its profile's setpoint; medewi warns when
a version is added that way, and does not refuse it. The volume is shown next
to the version's dose volume but does not count for the suggestion (a
shot stopped by hand is normal). The tolerance for the temperature is
the builder's.

## How it is used

Everything is an API under `/api` on medewid's existing listener (JSON,
the same mTLS), with `medewictl` commands on top that follow
[cli-conventions.md](../../cli-conventions.md). The exact routes and
command names are the builder's; these are the things one can do:

- add and change roasters, coffees, batches (open, portion, correct, finish) and
  drinks; list them with the doses left
- read the machine; list and show profiles and what the slots held when
- create a recipe; add a version; show a recipe with its history
- set the default; set next
- for a brew: move it, accept or drop the suggestion, set grams in,
  grams out and the note
- export

An ordinary morning, with one more coffee open:

```
$ medewictl recipe
default  medium roast A / cappuccino      18.0 g in  grind 2.4
         soak, 92.0 °C, 45 g out (1:2.5), Dbl Espresso 62 ml
         doses left: 9
open     dark roast B / espresso          18.0 g in  grind 1.9
         DARK, 89.0 °C, 32 g out (1:1.8), Espresso 41 ml
         doses left: 4

$ medewictl brews --since today
#412 07:14  shot  31.2 s  61 ml  medium roast A / cappuccino  (default)
#413 16:02  shot  27.8 s  40 ml  medium roast A / cappuccino  (default)
     ran with DARK at 89.0 °C; the recipe says soak at 92.0 °C
     fits: dark roast B / espresso   →  medewictl brew move 413 --suggested
```

The sketch shows the content, not the final wording or layout.

**The panel** gets the same on the phone: the default recipe as a card
with its parameters (UC2: pick the coffee, see its parameters, brew),
the open recipes with a tap for "next shot", and the last shot with its
link, the suggestion, and entry of grams out and the note. Its layout
is not designed here; it gets a round of mockups with the barista
before it is built.

## Export

`medewictl export` writes one JSON document for an agent (UC6):

- the roaster, the coffee and the batch, with roast date, first freeze
  date, age at freezing, opening day and the batch's freezing day
- each recipe with every version, its note and its time
- every profile a version or a shot refers to, with its points
- every linked shot under its version: time, duration, volume, peak
  pressure, grams in and out, the note, what the machine reported, the
  deviation; with an option also the curve

It can be limited to a coffee, a batch, a recipe or a time range. Field
names carry their units. The document is meant to be read without the
schema at hand. (Call: JSON only. An agent reads it directly, and the
MCP endpoint of #30 can serve the same document later.)

Feeding a result back is: add a recipe version. An agent's new profile
reaches the machine with `medewictl apply` and the library with the
next machine read.

## The database starts empty

The barista decided: no migration, the current data may go. The schema
starts again at version 1 with all tables, the existing ones included
(brews, points, the release record, the apply record), and the old
migration steps are removed.

medewid does not delete the old file. When it finds a database of the
old schema it stops with a message that says to move the file away.
(Call: a daemon should not delete data by itself, and an open apply
record in the old file must be closed first; the message says both.)

## Constraints

- No bytes to the machine beyond what medewid sends today. The hard
  rules in `CLAUDE.md` do not change.
- Coffee names, recipes and the contents of the machine's slots are the
  household's data. They live in the database only. Tests and docs use
  invented coffees; profile decoding is tested on made-up images, never
  on a real dump.
- Personas stay "barista" and "regular".
- Pure Go, no cgo. TDD. Conventional commits.
- For the later loading piece, recorded here so the model is ready for
  it: a recipe "set on the machine" and "ready to brew" are different
  moments, because the group follows a new setpoint slowly; and more
  than four different profiles among the open recipes means a restore
  when switching.

## Slices

One design, five units of work, each with its own plan, branch and PR,
in this order. Each is usable when it lands.

Slice 1 starts after `feat/medewid-apply` is merged. (Call: the fresh
schema includes the apply record, and slice 2 hooks into the apply's
read-back; building on `main` before the merge would mean writing the
schema twice.)

1. **Store and inventory.** The fresh schema; roasters, coffees, batches, drinks,
   recipes and versions (the profile is a reference that slice 2 fills);
   API and `medewictl`. A decision record `0010` states the model:
   recipe per batch and drink, versions, fixed profiles, medewi's recipe
   is the truth and the machine holds a loaded copy.
2. **Profiles and machine reads.** First the mapping session for
   the rest of the profile slot (see Profile), with the barista at the
   machine. Then a typed profile and dose decode in `backup/` from an
   `MCm` image; the library; the machine read and its
   history; the stale mark.
3. **Linking.** What the machine reported on the brew; default and
   next; move; deviation and suggestion; grams in and out; doses left.
4. **Export.**
5. **Panel.** After its mockup round.

Slice 1 needs a recipe version before profiles exist. (Call: the
profile on a version is optional until slice 2 lands, and required
afterwards for new versions.)

## Left to the builder

- Table and column names, routes, command and flag names.
- The temperature tolerance of the deviation check.
- How medewid tracks the last setpoint change across reconnects (empty
  when it does not know).
- Whether the export can thin out the curve.
- Where the docs change: architecture.md, use-cases.md (UC3, UC10
  status), the README.
