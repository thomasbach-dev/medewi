# The shot UI — design

The panel shows a shot's curves: live while the pump runs, afterwards on
the shot's card and page, and against the previous shot of the same
coffee. Serves UC8 and the dial-in of UC4 in
[use-cases.md](../../use-cases.md); issues
[#35](https://github.com/thomasbach-dev/medewi/issues/35) and
[#36](https://github.com/thomasbach-dev/medewi/issues/36). It builds on
the panel of the [recipe panel design](2026-12-09-recipe-panel-design.md),
which named these graphs as "the first scripts next to htmx". Mockups
were made with the barista on 2026-12-15; this document states what came
out of them.

## Intent

medewid stores a curve for every pump run, and nobody sees it: the
panel says "A shot is running" and afterwards shows four numbers. The
barista wants to see the shot while it runs, and to use the last shot of
a coffee when he pulls the next one: how did it go, and should the
profile or the grinder change?

## Goals

- One chart for a shot, with every series medewid stores per point.
- The chart runs live on the barista's view from the pump's start.
- The same chart on a finished shot's card and page.
- Each series can be switched on and off. The selection is kept in the
  browser.
- A list of the shots of one coffee, reachable from the recipe and from
  a shot.
- The previous shot of the same coffee drawn behind the current one, in
  the live chart and in the finished one.
- Turned sideways, the phone shows the chart over the whole screen.

## Non-goals

- The regular's view. She follows the steps, not the curves; her screens
  stay as they are.
- Anything sent to the machine. The chart observes
  (use-cases, "Constraints").
- New recorded data. The chart shows what `brew_points` holds.
- Comparing more than two shots, and averages over shots.
- Filters on the lists beyond "this coffee" (time range, kind, drink).
- Charts of programs (warm-up, backflush, descale): they wait for
  [#12](https://github.com/thomasbach-dev/medewi/issues/12).
- `medewictl`: no change. `brew points` and `export --curve` already
  give the curves.
- A button that turns the screen. The page reacts to the phone being
  turned; it does not turn it.

## Anti-goals

- The chart must not cost a field its typing. The rules of `panel.js`
  about polled parts keep holding.
- An ordinary coffee still needs no tap. The chart appears by itself and
  asks for nothing.
- The panel still loads nothing from another host.

## What the barista said

- While a shot runs he wants the wanted and the actual pressure, the
  temperature and the flow, "in a nice visual representation".
- All the data that goes into the database should be there, and he wants
  to switch each curve on and off.
- The curves he usually wants are saved "as some sort of configuration
  locally in the browser".
- Of two layouts he picked **one chart with every curve in it** over one
  lane per unit. He saw the cost: each unit is stretched to its own
  range, and only bar and °C get an axis.
- The toggles are small, much smaller than the panel's buttons.
- The time axis is not fixed: the curves always cover the whole width
  and get compressed as the shot goes on. At the start the axis holds
  at 10 s.
- He wants the chart wider with the phone turned sideways.
- The mockup of the barista's view, at rest and with a running shot,
  "looks good".
- What he looks for in older shots: the shots of one coffee, so that
  before the next shot he sees how the last one went and adapts the
  profile.
- The overlay of the previous shot is part of this piece, not a later
  one.

The mockups are kept in
`.superpowers/brainstorm/927421-1797361112/content/` of the main
checkout (not in the repository): `chart-layout-v2.html` (the chart) and
`barista-view.html` (the view at rest and with a running shot). They do
not show the shot behind, the "previous" chip, the "behind:" line, the
sideways chart or the coffee's list: those looks are the builder's,
from the words here.

## Approaches

Three ways to draw the chart were on the table:

1. **A small chart library, pinned by the flake like htmx (chosen).**
   uPlot is one script and one style sheet with no dependencies. It
   brings several scales, series that can be hidden, and a cursor with
   the values under it. medewi writes the glue. The cost: a second
   fetched file with its hash in `flake.nix`, and the drawing is not
   covered by Go tests.
2. **Our own script that draws SVG.** No second outside file. The cost:
   scales for five units, the legend and the touch readout are ours to
   write and to keep working, without tests.
3. **Go renders the SVG, htmx swaps it.** All Go, all tested. The cost:
   the toggles and the saved selection need script anyway, there is no
   readout under the finger, and a whole SVG is redrawn four times a
   second.

The barista picked 1.

For the live data two ways were weighed; this one is my call, told to
the barista:

- **Asking again (chosen):** the chart asks for the points after the
  last one it has, about three times a second. The points are in the
  database while the shot runs (`AddPoints` on every report), so medewid
  needs nothing new, and a lost connection heals by itself.
- **A pushed stream** (SSE, as #35 suggested): a little less traffic,
  but medewid has to keep a list of listeners, and the page has to
  handle a broken stream.

## The chart

One chart, the same everywhere. Its series are the columns of
`brew_points`:

| Series | Short name | Unit | Scale | Line |
|---|---|---|---|---|
| Pressure | Pressure | bar | left axis | solid |
| Pressure setpoint | P set | bar | left axis | dashed, the colour of Pressure |
| Temperature | Temp | °C | right axis | solid |
| Temperature setpoint | T set | °C | right axis | dashed, the colour of Temp |
| Flow | Flow | ml/s | own, no axis | solid |
| Heating power | Heat | % | own, no axis | solid |
| Volume | Vol | ml | own, no axis | solid |
| Flow-meter ticks | Ticks | | own, no axis | solid |

- **Scales:** bar runs from 0 to 12. °C fits the data, with a span of at
  least 5 °C. The four series without an axis each run from 0 to their
  largest value; their values are read from the toggles. With a second
  shot behind, a scale covers both shots.
- **Colours:** six hues that were checked for colour-blind separation on
  the mockup: `#257de0` (pressure), `#f47230` (temperature), `#00b894`
  (flow), `#f2a600` (heating), `#ee7fac` (volume), `#6a4ce2` (ticks). A
  colour belongs to its series and never moves. Text stays in the
  panel's inks.
- **Toggles:** one small chip per series below the chart: a line sample
  in the series' colour, the short name, and, while the series is on,
  its value and unit. A tap switches the series. A chip that is off is
  grey with a dashed border. uPlot's own legend is not shown.
- **The value in a chip** is the one under the finger or the pointer; a
  dashed vertical line marks the moment; a shot that has no point there
  shows a dash. With no finger on the chart each shot shows its own
  newest value.
- **Missing values** (a `?` in the report, or a column that an old brew
  does not have) leave a gap in the line and a dash in the chip.
- **Time axis:** from 0 to the shot's newest point, at least 10 s. So a
  finished shot fills the width, and a running one fills it from 10 s
  on and is compressed from then.
- **First visit:** Pressure, P set, Temp and Flow are on.

### The selection in the browser

The series that are on, and whether the previous shot is drawn, are kept
in the browser's `localStorage` under one key. One selection serves the
live chart and every finished one. Each browser has its own; medewid
does not know it. A stored selection that names a series the chart does
not have is ignored for that series.

### Sideways

In landscape on a phone (a low, wide screen) the chart leaves the
column: it takes the width and the height of the screen, the chips sit
in one row below it, and the rest of the page is reached by scrolling.
On a desktop the column stays as it is.

## The live chart

On the barista's view the shots part asks medewid every 2 s. When a
brew is open, it shows the running card in the place of "Last shot":

- The heading is "Shot running".
- The card names the recipe the shot would count for at this moment
  (the next one, else the default; none: "Shot", "not linked"), and its
  target out.
- A large clock at the top right shows the time of the newest point.
- The chart grows as the points arrive. It starts with all points since
  the pump's start, so nothing is missing although the card can appear
  up to 2 s late.
- There are no fields: grams, note, "Move to…" and "Adjust the recipe"
  come back with the finished card.
- The shot that was "Last shot" is the first line of "Earlier today"
  from the pump's start.

While the chart runs, the shots part is not replaced by the 2 s poll.
When the points answer says that the brew has ended, the chart lets go
of the part, and the next 2 s poll brings the finished card with the
same curves (built: the chart does not ask for the part itself).

**What the mockup did not show:** medewid knows only at the end whether
a pump run was a shot or a flush, and it links the shot to its recipe
at the end. So the running card appears for every pump run that leva!
drives, a 3 s flush included, and each pulse of a warm-up program.
After a flush the card of the last shot comes back, as today. This is
accepted for now; programs get their own records with #12.

When medewid does not answer, the chart keeps what it has and asks
again; `panel.js` already shows the line at the top. A released machine
ends the brew like a lost connection does today; the chart then shows
what was stored.

## A finished shot

- The card of a shot (on the barista's view and on the shot's page)
  carries the chart between the line with time, duration, volume and
  peak, and the fields.
- The chart loads its points once and is kept while the card around it
  is replaced: by the 2 s poll of the shots part, and by Save, Move and
  Leave. It is built anew only when the brew or the shot behind it is
  another one. A finger on the chart holds the poll of its part, as a
  field in use does, and for a few seconds after it is lifted (my call,
  after the builder check). A mouse holds it for a few seconds after
  its last move, so that a mouse left on the chart does not keep a new
  shot's running card away.
- A line under the chips names the shot behind, if there is one:
  "behind: Sat 13 Dec 07:40 · 28.5 s", with the links "open" (that
  shot's page; "previous" is the chip's name) and "other…".
- A card gets two more links: "previous shot of this coffee" opens that
  shot's page, and "shots of this coffee" opens the list. A shot that is
  not linked has neither.

## The shots of one coffee

A new page, `GET /panel/coffees/{id}/shots`:

```
‹ back
EXAMPLE COFFEE · 14 shots

Today 07:51 · Cappuccino · v3
  grinder 4.5 · 18.0 g in → 37 g out · 30.0 s · peak 9.1 bar
  "a bit sour"
Sat 13 Dec 07:40 · Cappuccino · v3
  grinder 4.5 · 18.0 g in → 35 g out · 28.5 s · peak 9.0 bar
── version 3: grinder 5.0 → 4.5 ──
Thu 11 Dec 07:35 · Cappuccino · v2
  ...
```

- Every brew that is linked to a recipe of a batch of this coffee,
  newest first, across batches and drinks. That is what the panel calls
  a shot today: kind `shot` and the interrupted runs that looked like
  one (kinds `truncated-…`), which are marked as interrupted. Flushes
  are never linked, so they are not in it.
- Each line: day and time, drink, version, the grinder setting of that
  version, grams in (the shot's, else the batch's), grams out if
  entered, duration, peak pressure, the note. A deviation (another
  profile or temperature than the recipe says) is marked as on the
  card.
- Where a shot belongs to another version than the shot before it of
  the same recipe, a line above the newer shot says what changed between
  the two versions (also when a version in between had no shot): the
  grinder setting and the target out as the "adjust" form's preview
  words them, and in the same wording the temperature, the profile and
  the dose. The line names the drink when the shots on the page belong
  to more than one recipe (my call, after the builder check).
- A tap opens the shot's page.
- The list shows the newest 50; a link at the end loads 50 more.
- Ways in: the recipe card ("shots of this coffee"), a shot's card, and
  "other…" under a chart.

**Older shots that are not linked, and flushes:** "Earlier today" gets a
link "older" to `GET /panel/shots/older`, a plain list by day (the line
of "Earlier today", 50 at a time). It keeps them reachable; it has no
filters.

## The previous shot behind the chart

- **Which shot:** by default the newest brew of kind `shot` that is
  linked to a recipe of the same coffee and started before this one. An
  interrupted run is never the default: a stub of a few seconds is no
  reference. The link "previous shot of this coffee" on a card goes to
  the same shot (my call, after the builder check). With "other…" the
  barista can still pick an interrupted one.
  For a running shot, "the same coffee" is the coffee of the recipe the
  card names; with no recipe there is none.
- **How it is drawn:** the same series in the same colours, thinner and
  pale (about a third of the opacity), behind the current lines. Only
  series that are switched on are drawn. Both shots start at 0 s, the
  pump's start.
- **The time axis** then also covers the shot behind: from 0 to the
  longer of the two, at least 10 s. A running shot is so drawn over the
  whole previous curve from its first second, and the axis only starts
  to compress when the running shot gets longer than the previous one.
- **The chip of a series** shows the value of the shot behind after the
  current one, in the soft ink: `6.5 / 6.2 bar`.
- **On and off:** a ninth chip, "previous", switches the shot behind for
  all series. It is part of the selection in the browser. On the first
  visit it is on.
- **Another shot:** "other…" opens the coffee's list in a picking mode:
  a tap on a line comes back to the shot's page with that shot behind
  (`?with=ID`). This holds for the page as opened; it is not stored. The
  live chart always uses the default.
- A shot with no earlier shot of its coffee has no ninth chip.

## How it is built

Decided:

- **uPlot**, one pinned release: its script and its style sheet, fetched
  by the flake by address and hash like htmx, added to the source of
  every build and check, copied into the working tree by the dev shell,
  embedded in `medewid`, served from `/panel/static/`, and not in the
  repository (`.gitignore`). The release is the current one when the
  plan is written; its licence (MIT) is named in the `flake.nix` comment
  as htmx's is.
- **One script of medewi's own**, `daemon/panel/static/chart.js`, next
  to `panel.js`: it builds the chart in every element that asks for one,
  fetches the points, keeps the selection, and tells `panelIdle` that a
  running chart's part must stay. Pages load uPlot and `chart.js` only
  where a chart can appear (the barista's view and a shot's page).
- **The element that asks for a chart** is rendered by Go and carries
  what the script needs as `data-` attributes: the brew's id, whether it
  is open, and the id of the shot behind. Which shot is behind is
  decided in Go, never in the script.
- **The points for the chart** come from a route of the panel,
  `GET /panel/shots/{id}/points?from=N`. It answers JSON by columns:
  `{"open": true, "t_ms": [...], "pressure": [...], ...}` with the names
  of `apijson.Point`, `null` for a missing value, and the brew's points
  without the first N, in the order they were stored. The chart sends
  the number of points it holds. A count, not a time: two reports that
  arrive in one burst can carry the same `t_ms`, and asking by time
  would lose the second. The API under `/api` does not change. The
  store gets a query for a brew's points from the Nth on.
- **The rules stay in Go:** the previous shot of a coffee, the list of a
  coffee's shots and the "what changed" line are store queries and
  handlers with Go tests that read the HTML and the JSON. The script
  draws and remembers; it decides nothing about shots.
- **The test that the panel loads nothing from another host** stays, for
  what medewid writes itself, `chart.js` included. uPlot's files are
  outside it, as htmx is: the test's exception for `htmx.min.js` is widened
  to them by name.

Left to the builder:

- How uPlot is set up (scales, the cursor hook, how the pale lines are
  drawn), and the exact sizes and spacings; the two mockups are the
  reference for the look.
- How `chart.js` and `panelIdle` talk, as long as the anti-goal holds.
- How often exactly the live chart asks (between 3 and 4 times a
  second), and when it gives up on a brew that never closes.
- The store's queries and their names.
- The wording of small texts not given here, in the panel's plain
  style.
- The split into commits and whether the piece lands as one PR or as
  two (the chart with the live view; then the coffee's list and the
  shot behind).

## Tests

- Go, test first: the points route (columns, `from`, `open`, an
  unknown brew), the store queries (the previous shot of a coffee across
  batches and drinks; none for an unlinked shot; a coffee's shots with
  the version changes), the running card, the finished card with its
  chart element and links, the two list pages, and that the pages load
  the chart's files only where a chart can be.
- The fixture `testdata/fixtures/shot-genlever`, replayed through
  `levasim`, is the live chart's check by eye: the running card appears,
  the curve grows, the finished card follows. The plan says how to run
  it.
- `chart.js` has no automatic tests. It stays small for that reason.

## Docs

`docs/architecture.md` (the panel's parts, the second fetched file),
`docs/use-cases.md` (UC8's status), `CLAUDE.md` (the panel's outside
scripts and the dev shell), and the README where it names htmx.
