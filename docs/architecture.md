# Medewi — Architecture

For the "why" behind the shape described here, see the
[decision records](decisions/). For what the system is for, see
[use cases](use-cases.md).

## Components

```mermaid
flowchart LR
    subgraph machine["Espresso machine"]
        leva["leva! firmware on ito controller<br/>TCP :23, plain-text protocol"]
        boot["bootloader :2323<br/>(only levarestore, decision 0009)"]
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
    db -->|"text export"| llm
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
  and exposes machine-health metrics for Prometheus. Runs on the
  **brewhost**; phones are thin clients.
- **Database** — SQLite. Shots are events with identity (timestamp, coffee,
  drink, recipe version, curves, optional verdict); recipes carry their
  edit history. Exports to LLM-friendly text.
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
release`, `POST /api/release`) so that another client (a conformance
run, a firmware flash) gets a clean line. The release end is persisted in
the database, so it holds across a daemon restart; while it lasts the
daemon sends nothing, not even at startup or shutdown, and the
supervision loop does not reconnect. It ends at the stored time or on
`medewictl reclaim`. A brew open when the connection ends is stored with
a truncated kind naming the cause (`truncated-lost`, `truncated-released`,
`truncated-shutdown`, `truncated-crash`). See the
[design](superpowers/specs/2026-11-08-release-machine-design.md).

## Phase 2 packages (implemented)

- `watch/` — machine-state detector over the decoded report stream
  (READY, steam, eco events).
- `brew/` — brew recorder: pump runs as episodes, classification, curves.
- `store/` — SQLite persistence of brews, their curves and an optional
  free-text note per brew (`notes`, set via `POST /api/brews/{id}/note`). Settings
  backups are files that `medewictl backup` writes, not database rows.
- `rawlog/` — raw traffic log: gzip'd per-session JSON lines, allowlist
  that keeps license-key replies out, retention, marks as notes, the
  session's XML name as an `xml:` note in every file.
- `daemon/` — connection supervision, HTTP API, metrics, ops panel
  (`panel.html`, embedded), power control, machine READY (`[READY]`),
  display sampling and marks.
- `cmd/medewid` — the daemon binary (mTLS API, plaintext health listener).
- `cmd/medewictl` — client for status, power, release/reclaim, marks, brew notes and backups.
- `program/` — finds machine program runs (warm-up, autotune, pressure and
  flow test, backflush, descale, purge) in report samples and LCD frames;
  pure, no I/O. `logview` feeds it for `levalog programs`.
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
  one allowed caller is `cmd/levarestore`
  ([decision 0009](decisions/0009-bootloader-access.md)).
- `cmd/levarestore` — `levarestore BACKUP`: checks a backup as
  `levabak check` does (with the `.mcu.txt` next to the `.mcm.hex`, if
  there is one, for the cross-check), prints what the restore costs and
  asks for the barista's yes (on the terminal, or `--yes` for a caller
  that already has it), runs `bootloader.Restore`, then reads the image
  back with `MCm` on port 23 and compares it byte for byte. Installed on
  brewhost by the module; the procedure is
  [runbooks/eeprom-restore.md](runbooks/eeprom-restore.md).
- `cmd/levalog` — `levalog fields`, `runs`, `events` (with `--every`) and
  `summary` over `logview`, installed on brewhost by the module.
- `nix/module.nix` — the `nixosModules.medewid` service.

## Build order

1. Capture session against the real machine → protocol fixtures.
2. Simulator + protocol library (developed against the fixtures).
3. Daemon: exporter, shot capture → DB, HTTP API — **implemented** (phase 2);
   recipe execution is still to come.
4. Web UI: guided mode and barista mode.
5. Extensions: hot-water dosing, steam guidance, settings push (write
   paths: [decision 0007](decisions/0007-settings-write-mechanisms.md)),
   V60 program, optional Beanconqueror/Visualizer clients.
