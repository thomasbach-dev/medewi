# The recipe panel — design

Slice 5 of the recipe data model
([design](2026-12-06-recipe-data-model-design.md),
[decision 0010](../../decisions/0010-recipe-data-model.md)). Serves UC2,
UC3 and the first step of UC1 in [use-cases.md](../../use-cases.md).
Mockups were made with the barista on 2026-12-09; this document states
what came out of them.

## Intent

Slices 1 to 4 put recipes, links and the export behind `medewictl`. The
terminal is not at the machine. The panel brings the part that happens
at the machine onto the phone:

- **The regular** picks a drink on her own phone and reads what to do:
  which coffee to fetch, the grinder setting, the button to press. Her
  tap makes the shot count for the right recipe.
- **The barista** sees after a shot where it went, corrects the link,
  enters grams out and a note, and changes the recipe after tasting.
  "Adjusting it right after tasting is the logging gesture" (UC3).

The panel also gets a new base. The open issues ask for much more on it
(inventory, tasting tags, live and stored shot graphs #35 #36, the
procedure walker #45, maintenance #42). One page of hand-written script
does not carry that.

## Goals

- A regular's view, which every phone gets first: pick a drink, see the
  steps.
- A barista's view: the last shot, the open recipes, today's shots, and
  the machine controls of today's panel.
- An "adjust" form that saves a new recipe version from the phone.
- A short description on each recipe, in the barista's words, for the
  regular's buttons.
- A panel built so that later screens are added as Go handlers and
  templates.

## Non-goals

- **Setting the temperature.** The panel shows the temperature of a
  recipe and of a shot; it offers no field for it, until
  [#132](https://github.com/thomasbach-dev/medewi/issues/132) is
  settled.
- **Setting the machine.** The panel sends no machine command beyond
  what today's panel sends (power, reclaim). Selecting the recipe's
  profile on the machine is
  [#133](https://github.com/thomasbach-dev/medewi/issues/133).
- **Tasting tags.** They are the next piece after this one: a tag list,
  tags on a shot, the raw shot and the drink told apart. The shot card
  keeps the free note until then.
- **The inventory on the panel** (roasters, coffees, batches,
  portioning). It is the piece after the tags. `medewictl` covers it
  until then.
- New recipes, the profile library, the machine read, the export,
  shots older than today: these stay in `medewictl`.
- Graphs (#35, #36). The base must allow them; none is built here.
- Power controls for the regular, beyond one "Wake up" button while
  the machine is asleep.

## Anti-goals

- An ordinary coffee must need no tap. A shot without any tap still goes
  to the default recipe, as today.
- Nothing typed on the phone may be wiped by a refresh of the page.
- A slip of the thumb must not make a recipe version. A version can
  never be changed or deleted.

## What the barista said

- The regular uses her own phone. Her view is the default.
- The regular needs no wake button and no profile on her screen.
- For the regular the coffee's name helps little. She needs a
  description of the drink: "spicy, dark chocolate" on one cappuccino,
  "soft, milk chocolate" on the other.
- For the barista the coffee is as important as the drink. Its name has
  the same weight as the drink's name on every card.
- After tasting, the grind setting and the temperature are what change
  most. The temperature of the current default lives in its profile, so
  setting it stays out of the panel (#132). Seeing what is set and how
  the machine behaved is helpful and stays.
- medewi should set the right profile itself one day (#133). Until then
  a warning is right when the machine is set to another profile.

## The two views

`GET /` gives the regular's view. A link at the bottom of each view
switches to the other one. The choice is kept in a cookie on that phone
(long-lived, about a year), so the barista's phone stays in the
barista's view.

The state behind both views is the daemon's, not the phone's: the
default, the next recipe, the shots. Two phones show the same thing.

### The regular's view

Two screens.

**Pick.** A heading "What are you making?" and one large button per
open recipe (a recipe whose batch is not finished):

```
┌──────────────────────────────┐
│ Cappuccino          the usual│
│ spicy, dark chocolate        │
│ 9 doses left                 │
└──────────────────────────────┘
┌──────────────────────────────┐
│ Cappuccino                   │
│ soft, milk chocolate         │
│ 4 doses left                 │
└──────────────────────────────┘
```

- First line: the drink's name. The default recipe is marked "the
  usual" and comes first; the others follow by drink name.
- Second line: the recipe's description. A recipe without one shows
  the coffee's name there, so two buttons never look the same.
- Third line: the doses left. Left out when the batch is not portioned.
- With no open recipe the screen says so in one line.

**Steps.** A tap on a button sets that recipe as the next one (the same
effect as `medewictl recipe next ID`) and shows:

```
‹ not this one                     hot 92.0 °C
Espresso                    next shot · 30 min
soft, dark chocolate

┌ The machine is set to soak.                 ┐
└ This drink wants DARK.                      ┘

from the freezer     dark roast B
grinder              1.9
press on the machine Espresso
```

- The three steps: the coffee's name (that is how she finds the doses),
  the version's grind setting, the version's machine dose. A step whose
  value is not set is left out.
- The first step's label is "from the freezer" when the batch is
  portioned, else "coffee". [my call]
- **The profile warning** appears when the profile the machine has
  selected differs from the profile of the recipe's current version.
  It is the comparison a shot's deviation uses (`store.Compare`: by
  profile id, the selected label looked up in the last machine read;
  else by label), so the warning before a shot and the deviation after
  it never disagree. What cannot be compared gives no warning. [my
  call]
- "Not this one" clears the next recipe and returns to the pick screen.
- The screen returns to the pick screen by itself when the next recipe
  is gone: used by a shot, or its 30 minutes are over.
- While a next recipe is set, every phone in the regular's view shows
  its steps screen. That follows from the state being the daemon's.
- A tap on "the usual" does the same as on any other button. The shot
  would go to the default anyway.

**The top line** has one of three states, in plain words:

- **"ready":** the machine's own READY has come (`Status.MachineReady`;
  it holds until eco, standby or cold mode).
- **"heating · 71 °C":** active, and READY has not come yet.
- **"asleep":** standby or eco, also cold mode. A "Wake up" button
  stands in the top line then, and only then; it does what "Wake" does
  in the barista's view.

When the machine is not there for a coffee at all (disconnected,
released, an apply running or open), one line says so in place of the
state.

She can pick a drink in every state. If the 30 minutes run out while
the machine heats, the shot goes to the usual and the barista moves it.

The barista said the machine's READY is not a good enough signal and
that a better one is being worked out. Until then it is what "ready"
means. One known gap follows from it: after a restart of medewid with a
hot machine, READY does not come again, and her line says "heating"
until the machine has slept once. The rule for "ready" sits in one
place, so that it can be replaced.

### The barista's view

One page, top to bottom:

**1. The last shot.** The newest brew that is not a flush, also a
truncated one. While a brew is open, a line says that a shot is running;
the card shows the last closed one.

- Heading: drink and coffee, two lines of the same weight; the time;
  how it was linked (default, next, moved, not linked).
- Duration, volume, peak pressure.
- **The deviation,** when there is one: what the machine ran with and
  what the recipe says, profile and temperature, as `medewictl brews`
  words it. With a suggestion: the recipe that fits, and two buttons,
  "Move it there" and "Leave it" (drops the suggestion).
- **Grams out:** a number field, empty until typed, with the phone's
  decimal keypad.
- **Grams in:** the batch's value as text; "change" opens a field for
  this one shot.
- **The note:** one line of free text.
- One "Save" for grams out, grams in and the note. [my call: an
  explicit save, so a half-typed number is never stored]
- **"Move to…"** lists the open recipes and "no recipe".
- **"Adjust the recipe"** opens the form below for the shot's recipe.
  Not offered for an unlinked shot, nor for a shot whose recipe belongs
  to a finished batch (the store refuses a version there).

**2. The recipes.** One card per open recipe, the default first:

- Heading: drink and coffee, same weight. Marks: "default", and
  "next · 28 min" with a "clear".
- Grams in, doses left, the version's number.
- Grinder, target out with the ratio, the dose with its volume, the
  profile's name, the temperature.
- The description, with "edit" (one line of text, saved at once; it is
  not part of a version).
- The profile warning from the regular's view, on the default's card
  and on the next recipe's card.
- Buttons: "Next shot", "Make default" (not on the default), "Adjust".
  "Make default" acts at once, without a question; it is undone by a
  tap on the other card. [my call: the spec named only "next" for the
  panel; the barista accepted the mockup with it]

**3. Earlier today.** The other brews since midnight, newest first, one
line each: time, kind, drink and coffee, duration. A tap on a shot opens
it as a card like the last shot's. Flushes are listed and cannot be
opened. Midnight and all times are in the daemon's time zone.

**4. The machine.** Everything today's panel has, unchanged in what it
does: mode, the "hot" and READY marks, temperature and setpoint, the
connection line, the apply banner, "Reclaim" while released, the LCD,
Wake, Eco, Standby, and the mark field. There is still no release
button.

### The "adjust" form

Opened from a shot or from a recipe card.

```
‹ back
Adjust: Cappuccino
medium roast A · saves as version 5

grinder      was 2.4     [ 2.3 ]
target out   was 45 g    [ 45  ] g
[ why? (the version's note)        ]

Stays as it is
profile soak · 92.0 °C · Dbl Espresso 62 ml
Change these with medewictl recipe set.

┌ Version 5: grinder 2.4 → 2.3.                         ┐
└ A version cannot be changed or deleted later.         ┘
[ Cancel ]                         [ Save version 5 ]
```

- Fields: the grind setting, the target out, the version's note. They
  start from the current version; the note starts empty.
- The grind setting is free text, as in the store (a grinder's scale
  need not be a number). The target out is a number above zero. Neither
  can be emptied. [my call]
- Everything else (profile, temperature, dose, dose volume) is copied
  from the current version.
- The summary line names what will change. With neither the grind
  setting nor the target out changed there is nothing to save, and
  "Save" is off; the daemon refuses such a save too.
- If another version was added since the form was opened, the save is
  refused and the form says so. [my call]
- The warning that `medewictl recipe set` gives (the temperature and
  the profile's own setpoint apart) is not repeated here: the form
  changes neither value.

## The description on a recipe

- A recipe gets a description: one line of free text, at most 80
  characters, empty by default. It can be changed at any time and is
  not part of a version.
- The database moves from schema version 3 to 4 by itself at start, as
  it did from 2 to 3. Existing recipes get an empty description.
- It is set on the barista's recipe card and with `medewictl` (the
  command's shape is the builder's), and shown by `medewictl recipe`.
- The export carries it as a field of the recipe. The format mark stays
  `medewi-export/1`: a field was added, none changed. The `about` text
  names it.

## Approaches

The open issues decide this: forms and lists (inventory, tags,
maintenance), live values, guidance, later graphs, and a display phone
that keeps a page open all day.

1. **Go renders, htmx swaps (chosen).** Screens are Go templates.
   htmx, one vendored script, replaces parts of the page in place and
   keeps them fresh. Every rule and every screen is Go, with Go tests
   that read the HTML. No second toolchain. The cost: graphs, and any
   screen that is all interaction (a profile editor with points to
   drag), are separate scripts next to it.
2. **A JavaScript application with a build** (Svelte or React,
   TypeScript, Vite), embedded in `medewid`. The richest screens. The
   cost: Node in the flake, a lock file with some hundred packages, a
   second hash next to `vendorHash`, a second test and lint setup, and
   the rules about what a screen shows move out of Go.
3. **Components without a build** (Preact with htm, vendored). No Node,
   but then no type check and no tests either, and a less common setup.

Dropped earlier: plain script without a library (does not carry the
list above) and Go compiled to WebAssembly (large downloads).

The barista picked 1: most of what is coming is forms, lists and state
that lives in the daemon; it keeps the project at one toolchain and
test-first; and the screens' logic stays readable for someone who works
in Go.

## How it is built

Decided:

- **Templates in Go** (`html/template`), embedded in `medewid`. The
  daemon renders whole pages and the parts of them that change.
- **htmx**, one pinned version, embedded in and served by `medewid`.
  The file is not in the repository: nixpkgs has no package of it, so
  the flake fetches it by address and hash, adds it to the source of
  every build and check, and the dev shell puts it into the working
  tree. The panel loads nothing from another host; the test that
  guards this stays, applied to what medewid's own templates and
  styles say (the htmx script may contain namespace URLs).
- **No change to the JSON API** under `/api`, beyond the description.
  The panel's handlers call the same store and daemon functions the API
  handlers call; they do not go through HTTP. `medewictl` is not
  affected.
- **Keeping fresh:** the parts that change by themselves (the top line,
  the pick and steps screens, the last shot, the marks on the recipe
  cards, the machine section) are refreshed about every 2 s, as today.
  A part that holds a field the user is typing in, or has typed in and
  not saved, is not replaced.
- **Requests from elsewhere are refused.** Every panel request that
  changes something must come from the panel itself, because a form
  post needs no script and the phone's browser presents its client
  certificate to any page that asks. The guard exists: medewid's whole
  handler is wrapped in `http.NewCrossOriginProtection()`
  (`daemon/api.go`). The panel's routes stay under it, and a test
  shows a form post from another origin refused.
- **The view cookie** holds only "regular" or "barista". It is no
  permission: both views are open to every client that reaches
  medewid.
- **The hard rules hold.** No new machine command, nothing to port
  2323, no release button.
- **Texts are English.** The regular's screens use plain words and none
  of medewi's terms ("the usual", "from the freezer", "press on the
  machine").

Left to the builder:

- The addresses of the panel's pages and parts, and the file layout of
  templates, styles and the script.
- How a part is kept from being replaced while it holds unsaved input.
- Colours, sizes and spacing. The mockups show order and weight, not a
  finished look. Tap targets are large enough for a thumb; the page is
  made for a phone's width and stays readable on a desktop.
- How the HTML is checked in tests. A new Go dependency for it is
  allowed if it is worth the `vendorHash` change.
- The shape of the `medewictl` command and API field for the
  description.
- The flake's source filter must include the new embedded files.

## Testing

- Each screen and each part has Go tests that render it from a store
  built in code and read the HTML: what is shown, what is not (no
  temperature field, no release button, no warning when a side is
  unknown), which buttons exist.
- Each action has a test: the next recipe set and cleared, the default
  set, a shot moved, the suggestion taken and dropped, weights and note
  saved, the description saved, a version added, a version refused
  (nothing changed, a newer version exists), a request from another
  origin refused.
- The schema step from 3 to 4 has its test, as the earlier steps have.
- Before the PR the panel is run against the simulator and looked at in
  a browser at a phone's width, both views, including a shot that runs
  and closes while a number is being typed.

## What comes after

1. **Tasting tags:** the tag list with optional descriptions, tags on a
   shot, the raw shot and the drink told apart; `medewictl`, the
   export, the shot card. Its own design.
2. **The inventory on the panel.** Its own mockup round.
3. #133 (select the profile on the tap for "next") and #132 (where the
   temperature lives) change the steps screen and the "adjust" form
   when they are settled.
4. The graphs of #35 and #36 are the first scripts next to htmx.
