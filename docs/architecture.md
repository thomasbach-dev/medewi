# Medewi — Architecture

For the "why" behind the shape described here, see the
[decision records](decisions/). For what the system is for, see
[use cases](use-cases.md).

## Components

```mermaid
flowchart LR
    subgraph machine["Espresso machine"]
        leva["leva! firmware on ito controller<br/>TCP :23, plain-text protocol"]
        boot["bootloader :2323<br/>(only through restore/: levarestore,<br/>medewid's apply; decision 0009)"]
    end

    subgraph repo["Medewi (this repo)"]
        lib["protocol library<br/><code>leva/</code>"]
        sim["levasim<br/>machine simulator"]
        subgraph daemon["daemon (always on, one per machine)"]
            cap["shot capture"]
            rec["recipe engine"]
            api["HTTP API"]
            met["Prometheus /metrics"]
            ui["embedded web UI<br/>guided mode · barista mode"]
        end
        db[("SQLite<br/>shots · recipes")]
    end

    phones["phones / browsers<br/>(thin clients)"]
    prom["Prometheus / Grafana"]
    llm["AI assistant<br/>(recipe discussions)"]
    bq["Beanconqueror / Visualizer<br/>(optional, future)"]

    lib <-->|"TCP :23"| leva
    sim -. "stands in for the machine<br/>in dev & CI" .- lib
    daemon --- lib
    cap --> db
    rec --> db
    phones --> ui
    phones --> api
    prom -->|scrape| met
    db -->|"JSON export"| llm
    bq -.-> api
```

## The pieces

- **Protocol library (`leva/`)** — owns the single TCP connection to the
  machine: sends commands, demultiplexes command responses from the
  continuous telemetry stream, decodes stream records using the firmware
  release's Status-Monitor XML as the format spec (loaded at runtime from a
  configured path — every installation has its own copy; it is vendor
  content and is never committed here).
- **levasim** — a fake leva! speaking the same TCP protocol, replaying
  fixtures recorded from a real machine. It is what makes development and
  CI possible without a hot espresso machine, and it carries a tripwire
  port that fails loudly if any tooling reaches for port 2323 by mistake.
  It can also serve a bootloader port, if asked (`--bootloader`): it
  shares the serial line with the main port, shows the menu, and takes
  an `e` transfer by XMODEM into an image that `MCm` then returns. This
  lets the restore client and `levarestore` be developed and tested
  without the machine. It is off by default, and the tripwire stays on
  its own port.
- **Daemon** — exactly one daemon owns machine and data. It captures every
  shot into the database (the firmware itself stores no curves), executes
  recipes ("make the machine ready for coffee X / drink Y" = select
  profile, dose, setpoint), serves the HTTP API and the embedded web UI,
  and exposes machine-health metrics for Prometheus, the signal strength
  its Wifi chip reports among them (`GET /mqtt` on port 80, the one
  request there). Runs on the
  **brewhost**; phones are thin clients.
- **Database** — SQLite. Shots are events with identity (timestamp, coffee,
  drink, recipe version, curves, optional verdict); recipes carry their
  edit history. `medewictl export` (`GET /api/export`) writes coffees,
  batches, recipes with every version, the shots linked to them and their
  profiles as one JSON document for an agent
  ([decision 0010](decisions/0010-recipe-data-model.md)).
- **Raw traffic log** — the daemon also keeps the last days of machine
  traffic as gzip JSON-lines files (`rawlog/`), minus license-key replies.
  `levalog events` turns them (and levacap captures) back into readable
  lines for troubleshooting; `levalog fields`, `runs` (with `--stats`)
  and `summary` list the report fields, the pump runs with statistics, and
  what each source holds. The handshake
  names the session's XML; `rawlog` repeats it as an `xml:` note at the top
  of each later file.

## Deployment modes

1. **Reference setup (now):** daemon on the **brewhost** — the role name
   for the always-on host (any home server) that runs medewid,
   Prometheus/Grafana and the operator's backup machinery; all phones are
   browsers.
2. **Display phone (planned evaluation):** the daemon plus a kiosk UI on an
   always-plugged Android phone mounted at the machine — a server with a
   screen in the right place.
3. **Single-phone, no server (future, for other users):** the core embedded
   in a mobile app. Documented trade: no multi-user recipes, and capture
   only happens while the app is open. The pure-Go/no-cgo policy exists to
   keep this path (gomobile) open.

## Releasing the machine

The daemon can give the machine up until a given time (`medewictl
machine release`, `POST /api/release`) so that another client (a conformance
run, a restore) gets a clean line; for a firmware flash the service is
stopped as well
([runbook](runbooks/firmware-update.md)). The release end is persisted in
the database, so it holds across a daemon restart; while it lasts the
daemon sends nothing, not even at startup or shutdown, and the
supervision loop does not reconnect. It ends at the stored time or on
`medewictl machine reclaim`. A brew open when the connection ends is stored with
a truncated kind naming the cause (`truncated-lost`, `truncated-released`,
`truncated-shutdown`, `truncated-crash`). A pump run already going when
a session starts is waited out and not recorded, so the rest of such a
brew never becomes a second one. See the
[design](superpowers/specs/2026-11-08-release-machine-design.md).

## Changing settings: the apply

medewid changes settings on the machine with an edited EEPROM image
(write path B of [decision 0007](decisions/0007-settings-write-mechanisms.md),
under [decision 0009](decisions/0009-bootloader-access.md)). It takes
two steps, so the yes covers exactly the changes that were shown:

1. **Plan** (`medewictl settings apply --set 'PATH=VALUE'`, `POST
   /api/apply/plan`). medewid takes a fresh `MCu` and `MCm`, checks them,
   and sets the values in the image with `backup.Layout.Set`. The answer
   holds an id, each old and new value, and the cost. The plan sends
   only the two dump commands. A plan lives in memory for 15 minutes.
   `medewictl settings show` (`GET /api/settings`) reads the same way and
   keeps nothing: it prints the settings an apply can set as the
   plan's input (`backup.Layout.ApplyForm`), each value in a form that
   sets the same bytes again.
2. **Confirm** by the plan's id (`--confirm ID`, `POST
   /api/apply/{id}/confirm`). medewid takes `MCm` again and refuses if
   the settings changed since the plan. It stores the old and the new
   image in the database, ends its own session as a release does, sends
   the new image through `restore/`, and reconnects. Then it puts the
   power state back (eco, standby), reads `MCm` and compares it with the
   image sent, and reads `MCu` to check the settings as the machine
   shows them.

A result that is not verified leaves the apply **open**. medewid never
restores by itself. The barista chooses: a retry (the new image again),
a rollback (the old image) or a close (no restore). Each retry and
rollback is a new reset and needs its own yes. While an apply is open,
medewid reads as usual but refuses the power switch and new plans; the
metric `medewi_apply_open` is 1. The record survives a restart: a
record left "running" with the step "session ended, entering the
bootloader" is finished at start from the `MCm` read-back; without that
step nothing was sent. A stop of medewid waits for a running bootloader
session. See the
[design](superpowers/specs/2026-12-04-medewid-apply-design.md).

## Phase 2 packages (implemented)

- `watch/` — machine-state detector over the decoded report stream
  (READY, steam, eco events).
- `brew/` — brew recorder: pump runs as episodes, classification, curves.
- `store/` — SQLite persistence of brews, their curves and an optional
  free-text note per brew (`notes`, set via `POST /api/brews/{id}/note`),
  the machine release and the one apply record. Settings backups are files
  that `medewictl settings backup` writes, not database rows. The schema is at
  version 6. Slice 1 started it again at version 1
  ([decision 0010](decisions/0010-recipe-data-model.md)), with the
  inventory and recipe tables:
  `roasters`, `coffees`, `drinks`, `batches`, `recipes` and
  `recipe_versions`. A recipe is one per batch and drink; its versions
  are numbered, and the store refuses to change or delete one. Schema
  version 2 adds `profiles` (the library: decoded fields as the unique
  identity, label, name, "made from", origin, archive mark; never
  changed in its fields, never deleted), `machine_reads` (history: slots
  with the profile found in each, the machine-wide profile settings, the
  doses, the setpoint) and the profile on a recipe version. Schema
  version 3 links shots to recipes. The `brews` table gets the version
  a shot is linked to (`recipe_version_id`), how it was linked (`link`:
  `default`, `next`, `moved` or empty), when it was examined
  (`link_checked_at`), what the machine reported when the pump started
  (`reported_label`, `reported_setpoint_c`, `reported_profile_id`), the
  shot's own `grams_in_g` and `grams_out_g`, and the stored
  `suggested_recipe_id`. The table `choice` has one row: the default
  recipe, the next recipe and when it was tapped. Schema version 4 adds
  a recipe's `description`. Schema version 5 adds to each curve point
  in `brew_points` the pressure setpoint (`pressure_setpoint`, bar), the
  Volume field (`volume`, ml) and the flow-meter tick counter (`ticks`,
  an integer). Masked values are NULL, as in the other columns; so is
  `volume` above 999 ml, where the field reads `?` (the brew's own
  volume is then derived from the ticks, issue #67). Points from before
  have NULL in all three. Schema version 6 adds `maintenance`, the log of
  what was done to the machine: a kind (one of six fixed keys, package
  `maintenance`), when it was done, a note, when the entry was made and a
  `source` (`manual`; room for entries that program detection makes
  later). A wrong entry is deleted, a correction overwrites it. A new
  database gets all the steps; an older file is upgraded in place.
- `backup/` also decodes one `MCm` image into profile slots, the shared
  profile settings, the doses and the setpoint (`Layout.Machine`). A
  reserved byte with another value gives a `ReservedError` and no read.
- `rawlog/` — raw traffic log: gzip'd per-session JSON lines, allowlist
  that keeps license-key replies out, retention, marks as notes, the
  session's XML name as an `xml:` note in every file.
- `daemon/` — connection supervision, HTTP API, metrics, the panel
  (see "The panel" below), power control, machine READY (`[READY]`),
  display sampling, marks and the apply (see "Changing settings" above),
  and the machine read: it decodes the `MCm` dump on request, after an
  apply's read-back and with a backup, and marks the last read stale
  from the report stream (see "Profiles and machine reads"). Two hooks
  link shots (see "Linking shots to recipes"): `begin` records what the
  report that opened a brew said, `finish` links a closed shot.
- `apijson/` — the replies of the JSON API, one definition that `daemon/`
  writes and `cmd/medewictl` reads; it needs no database (dates are
  strings). Request bodies stay with their handlers.
- `cmd/medewid` — the daemon binary (mTLS API, plaintext health listener).
- `cmd/medewictl` — client for status, power, release/reclaim, marks, brew notes, backups,
  `settings apply`, and the inventory and recipes (`roaster`, `coffee`, `drink`,
  `batch`, `recipe`), the machine reads (`machine`), the profile
  library (`profile`) and the brews with their recipe (`brew`).
- `program/` — finds machine program runs (warm-up, autotune, pressure and
  flow test, backflush, descale, purge) in report samples and LCD frames;
  pure, no I/O. `logview` feeds it for `levalog programs`.
- `shotphase/` — where a shot's pre-infusion ends: the profile's clock
  (from the first `Pressure SP`, moved by `[NEXT]`) against the stored
  points, `Pressure SP` deciding what the clock cannot place; pure, no
  I/O. `logview` feeds it for `levalog shots`.
- `logview/` — offline decoding of raw logs and captures: opens files
  (also a cut or still-written gzip), selects raw logs for a time window,
  reassembles and classifies lines (reports via the vendor XML, display
  frames, banners, glued records) and redacts `MCu`/`MCm` dumps with the
  same rules as `rawlog`. It also names the report fields (stable keys
  from the XML), finds pump runs and wand draws with `brew.Recorder`,
  picks the XML per session, and filters, projects and formats events as
  text, JSON Lines or CSV. It streams: a `Stream` decodes one file at a
  time and hands on entry by entry, so memory stays bounded by one file;
  `levalog` reads its input twice when it needs the runs first (a
  `RunFinder` pass keeps only run metadata, a `Selector` pass writes).
  Kept out of `main` so a later remote reader (#30) can reuse it.
- `systime/` — the `systemd.time(7)` subset every command accepts for
  timestamps and spans, plus pflag values for them
  ([CLI conventions](cli-conventions.md)).
- `backup/` — offline reader of the settings backups: parses an MCu dump
  into a menu tree and an MCm dump into a 4 KiB image, checks both for
  damage (the daemon uses the same check and refuses a damaged MCu dump),
  diffs two backups and holds the known EEPROM layout per firmware. No
  machine I/O; `backup/backuptest` has synthetic dumps for tests.
  It also encodes an image and sets entries in it (checksum fixed), for
  `levabak write`.
- `cmd/levabak` — `levabak check`, `show`, `diff`, `layout` and `write`
  over `backup/`, installed on brewhost by the module.
- `xmodem/` — XMODEM-CRC sender (blocks, CRC-16, retries, timeouts, end
  of transfer) for the restore of write path B
  ([decision 0007](decisions/0007-settings-write-mechanisms.md)). It
  knows the protocol only and opens no connection; `bootloader/` uses it.
- `bootloader/` — one restore session on a connection the caller hands
  in: wait for the idle banner (it must name the image's firmware), open
  the menu, start the EEPROM transfer and send the image with `xmodem/`,
  then close. Its bytes are one CR LF, one `e` and the XMODEM frames,
  nothing else. The outcome says what the controller holds: not started,
  reset only, partly written or sent. `Dial` opens the connection; its
  one allowed caller is `restore/`
  ([decision 0009](decisions/0009-bootloader-access.md)).
- `restore/` — one restore session (dial the bootloader port, run
  `bootloader.Restore`, return the outcome and the firmware the banner
  named) and the compare of the image sent with the image read back
  (identical, only counters of the state block differ, or more differs,
  with the rows named). Its callers are `cmd/levarestore` and medewid's
  apply; each asks for the barista's yes first.
- `cmd/levarestore` — `levarestore BACKUP`: checks a backup as
  `levabak check` does (with the `.mcu.txt` next to the `.mcm.hex`, if
  there is one, for the cross-check), prints what the restore costs and
  asks for the barista's yes (on the terminal, or `--yes` for a caller
  that already has it), runs the session through `restore/`, then reads
  the image back with `MCm` on port 23 and compares it byte for byte. Installed on
  brewhost by the module; the procedure is
  [runbooks/eeprom-restore.md](runbooks/eeprom-restore.md).
- `cmd/levalog` — `levalog fields`, `runs`, `events` (with `--every`) and
  `summary` over `logview`, installed on brewhost by the module.
- `nix/module.nix` — the `nixosModules.medewid` service.

## Inventory and recipes

The API under `/api` (mTLS, JSON) has these routes:

- `GET /api/roasters`, `POST /api/roasters`, `PUT /api/roasters/{id}`
- `GET /api/coffees`, `POST /api/coffees`, `PUT /api/coffees/{id}`
- `GET /api/drinks`, `POST /api/drinks`, `PUT /api/drinks/{id}`
- `GET /api/batches`, `POST /api/batches`, `PUT /api/batches/{id}`,
  `POST /api/batches/{id}/portion`, `/finish` and `/reopen`
- `GET /api/recipes`, `POST /api/recipes`, `GET /api/recipes/{id}`,
  `POST /api/recipes/{id}/versions`
- `GET /api/maintenance` (newest first; `kind`, `since`, `until`,
  `limit`), `POST /api/maintenance`, `GET`, `PUT` and `DELETE
  /api/maintenance/{id}`, `GET /api/maintenance/last` (the newest entry
  of each of the six kinds, `null` when none). The log is the store
  alone; `medewictl maintenance` (UC9) enters and corrects it by hand.
  It is not in `medewictl export`: the export is the recipes and their
  shots.

`medewictl` has a command group for each: `roaster`, `coffee`, `drink`,
`batch` and `recipe`. A recipe list shows the current version and the
doses left of its batch. The recipe is the record: medewi does not load
it onto the machine.

## Linking shots to recipes

The store functions:

- `Choice`, `SetDefault`, `SetNext`: the default recipe and the next
  recipe (the `choice` row). A next that ran out is left out when
  read; reading writes nothing. Both refuse a recipe of a finished
  batch. `FinishBatch` clears the default and the next that belong to
  the batch and says which it cleared; a next that had run out is
  cleared but not reported.
- `BeginBrew(at, Reported)` writes what the machine reported when the
  brew opens, once.
- `LinkBrew(brew, at)` links a closed brew, as the decision says: the
  next if tapped at or before the pump started and no more than 30 minutes
  before, else the default, else nothing, with the version current at
  pump start. It marks every brew it examined in `link_checked_at`,
  linked or not, and never examines one twice. It stores the suggestion
  too.
- `MoveBrew` links a brew by hand to a recipe (`link` becomes `moved`)
  or to nothing, and clears the suggestion. `SetBrewWeights` and
  `DropSuggestion` change the other two columns of the barista. A move
  and the weights refuse a flush and an open brew.
- Every transaction takes the write lock at `BEGIN` (`_txlock=immediate`),
  so a read-then-write waits for another writer under the busy timeout.
- `Compare` and `Suggest` (`deviation.go`) compare a version with what
  was reported. The deviation is computed on reading and not stored.
- `Batch.ShotsLinked` counts the shots linked to the batch's versions
  since it was portioned; doses left subtracts them.

The daemon has two hooks. `begin` (a brew opens) records the selected
label, the setpoint and the profile id, resolved from the last machine
read (`reported` in `machineread.go`). `finish` (a brew closes) calls
`LinkBrew` for a brew that looked like a shot; a flush is not linked,
and a brew closed by a crash is not either. A failed link is logged and
never fails the summary.

More routes under `/api`:

- `GET /api/choice`, `PUT /api/choice/default`, `PUT /api/choice/next`
  (`{"recipe_id": n}`, or `null` to clear; the key is required)
- `GET /api/brews` (with its recipe, what it reported, the deviation
  and the suggestion), `GET /api/brews/{id}`,
  `POST /api/brews/{id}/move` (to a recipe or to none),
  `PUT /api/brews/{id}/weights` (grams in 1-40, out 1-200, or null),
  `GET /api/brews/{id}/points` (the curve, one object per stored
  sample; `?format=csv` gives the same columns as CSV),
  `DELETE /api/brews/{id}/suggestion`
- A recipe has `default`, `next` and `next_until`. A finished batch's
  reply has `cleared`. A new recipe or version that sets a temperature
  more than 0.5 °C away from its profile's own gets `warnings`.

A linked brew's `recipe` object has the batch's grams in
(`batch_grams_in_g`), so a client can print the ratio. Its
`deviation.says` is what the version says: profile id, name and label,
temperature, dose and dose volume. The status's `last_brew` is the
newest closed brew; it is refreshed after a move, a weights change, a
dropped suggestion and a note. `medewictl brew list`, `brew show|points|move|
weigh|drop-suggestion` and `recipe default|next` use these routes.

## Overview, check and flushes

Three more routes serve `medewictl status`, `medewictl check` and the
brew list:

- `GET /api/overview`: the first glance in one document: the counters
  (shots, coffees, open batches), the last shot, the default recipe if
  there is one, and `attention`, the number of problems `GET /api/check`
  lists with its default window (the same function, so the two cannot
  disagree).
- `GET /api/check` (`?since=`, a time; default: the last 14 days) is
  `{since, problems}`, read-only. Each problem has a `kind`, a `reason`
  and the ids it is about (coffee, batch, recipe, up to five shots and
  a count of more). Kinds: `coffee-no-batch`, `batch-unportioned`
  (opened more than 14 days ago, still not portioned),
  `batch-no-recipe`, `batch-no-doses` (no doses left; names the
  unlinked shots from before the portioning), `shots-unlinked`;
  from the daemon's own state `spec-not-ok`, `apply-open` and
  `read-stale`. A batch with several problems shows the first that
  applies. The client prints the commands that fix each kind and exits
  1 when the list is not empty.
- `GET /api/brews?exclude=flush` leaves flushes out of the list (any
  other value is a 400). The filter is applied before `limit`, so a
  limit of 20 gives 20 shots, not 20 minus the flushes.
  `medewictl brew list` sends it unless `--all` is given. Flushes stay in the database.

## Profiles and machine reads

More routes under `/api`:

- `POST /api/machine/read` (a read now; 422 with the reason when the
  image is refused; the dump's own refusals keep their statuses),
  `GET /api/machine` (the last read, whether it is stale and the last
  refusal; 404 without a read), `GET /api/machine/reads`
  (`?limit=`, 1-200, default 20)
- `GET /api/profiles`, `GET /api/profiles/{id}`, `PUT /api/profiles/{id}`
  (name and "made from"), `POST /api/profiles/{id}/archive` and
  `/unarchive`
- `POST /api/profiles` imports a profile into the library (nothing goes
  to the machine): `{"fields": {...}, "label": "...", "name": "..."}`.
  The fields are checked against the slot's encoding and brought into
  the form a machine read gives (`backup.ParseProfile`), the label
  against the slot's label field. Fields the library holds find that
  profile, unchanged. The answer is the profile with `"created"`; origin
  `import`.
- `POST /api/recipes` and `/api/recipes/{id}/versions` take `profile_id`;
  a version without a profile is a 400, an unknown profile a 404, an
  archived one a 409.

The read is the daemon's only new use of the machine: `MCm` through the
existing dump path. The stale mark (the selected profile's label is in
no slot's label of the last read) is not stored. It is cleared on a
disconnect and while the machine is in standby (the stream names no
profile then), so `machine show` with the machine off shows no STALE.
`medewictl machine read|show|history` and `medewictl profile
list|show|import|set|archive|unarchive` use these routes, and `recipe add` and
`recipe set` take `--profile`.
The library holds what the machine held, and what `profile import` added
from a file (a profile's fields, or `profile show --format json`); nothing
is written to the machine. An import is how a stack on levasim, whose
fixtures answer no `MCu`/`MCm`, gets a profile for its recipes.

## The panel

medewid renders the panel itself
([design](superpowers/specs/2026-12-09-recipe-panel-design.md)):

- **Pages and parts.** `daemon/panel/*.html` are Go templates
  (`html/template`), embedded in the binary. A page is made of parts:
  elements with an id that ask for themselves again every 2 s
  (`GET /panel/…`). A form in a part posts to a `/panel/` route and gets
  the part back. [htmx](https://htmx.org) does the swapping. It and
  [uPlot](https://github.com/leeoniya/uPlot) (a script and a style sheet,
  for the shot chart) are the files the panel does not write itself:
  fetched and pinned by the flake (`fetchedStatic` in `flake.nix`),
  embedded in medewid and not in the repository.
- **The rules are Go.** What a screen shows is built in
  `daemon/panelview.go` from store values and the daemon's status, with
  tests that read the HTML. The panel's handlers (`daemon/panel_*.go`)
  call the same store and daemon functions the JSON API calls; the JSON
  API is unchanged and `medewictl` does not use the panel's routes.
- **Two views.** Every phone gets the regular's view first: pick a
  drink, see the steps. A cookie (`medewi_view`) keeps the barista's
  view: the last shot, the recipes, today's shots, the machine controls,
  and the last time each kind of maintenance was done (read only, from
  `medewictl maintenance`; that part asks for itself once a minute, not
  every 2 s).
  The cookie is no permission; both views are open to every client that
  reaches medewid.
- **The shot chart** ([design](superpowers/specs/2026-12-15-shot-ui-design.md)).
  The barista's view and a shot's page carry a chart element that Go
  renders with the brew's id, whether it is open, and the shot behind it
  (the previous shot of the same coffee, chosen in Go). `chart.js` draws
  it with uPlot from `GET /panel/shots/{id}/points?from=N`: the brew's
  points by columns, without the first N. A running shot is asked again
  about three times a second, from the pump's start until the answer
  says it has ended; the running card's clock shows its time. The chart
  outlives the card around it: when htmx replaces the card, the chart of
  the same shot moves into the new one, so the finished card takes the
  running chart over. Which series are on, and whether the shot behind
  is drawn, is kept in the browser's `localStorage` (`medewi.chart`).
  `chart.js` decides nothing about shots and has no automated test; it
  was checked in a browser against `levasim`.
- **Lists.** `GET /panel/coffees/{id}/shots` lists the shots of one
  coffee, 50 at a time, with a line where the recipe's version changed
  saying what changed; with `?pick=ID` it picks another shot to draw
  behind a chart. `GET /panel/shots/older` is a plain list of every
  brew by day, flushes included.
- **`panel.js`** keeps what the user did. A part is not replaced while
  the user is in one of its fields, has typed something unsaved, has a
  fold-out open, waits for a form's answer, while a chart in it runs or
  has a finger on it, or for 8 s after a message appeared in it. An
  action in a part with unsaved typing in another form is not sent; the
  part says "Save what you typed first". When medewid does not answer, a
  line at the top says so. The script has no automated test; it was
  checked in a browser.
- **No outside resource, no cross-site post.** The pages load nothing
  from another host, and every route sits under the handler's
  `http.CrossOriginProtection`.
- The panel sets no temperature and sends the machine nothing beyond
  the power commands and the reclaim it always had.

## Build order

1. Capture session against the real machine → protocol fixtures.
2. Simulator + protocol library (developed against the fixtures).
3. Daemon: exporter, shot capture → DB, HTTP API — **implemented** (phase 2);
   recipes and the inventory are stored (slice 1 of
   [decision 0010](decisions/0010-recipe-data-model.md)); profiles and
   machine reads exist (slice 2); shots are linked to recipes (slice 3);
   the export exists (slice 4); the panel shows recipes and shots
   (slice 5). Recipe execution is still to come.
4. Web UI: the panel has a regular's and a barista's view (see "The
   panel"); guided mode beyond the steps, tasting tags and the inventory
   on the panel are still to come.
5. Extensions: hot-water dosing, steam guidance, settings push (write
   paths: [decision 0007](decisions/0007-settings-write-mechanisms.md)),
   V60 program, optional Beanconqueror/Visualizer clients.
