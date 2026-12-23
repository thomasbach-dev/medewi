# medewi

A per-coffee recipe system for espresso machines driven by the
[leva!](https://www.softwareandcircuits.com/) controller firmware: the
barista picks (or the regular's usual is remembered) a recipe for the coffee at
hand, and medewi drives the machine accordingly.

**Status: phase 2 (daemon).** Protocol library (`leva/`), machine
simulator (`cmd/levasim`), conformance suite (`conformance/`), capture
tooling (`cmd/levacap`), the always-on daemon `medewid` with its client
`medewictl`, the log decoder `levalog`, the offline settings-backup
reader `levabak` and `levarestore`, which puts a backup's EEPROM image
back on the machine. `medewictl settings apply` changes settings through medewid
with the same kind of restore. The only writes to the machine are the
power toggles and these restores.

## Use at your own risk

medewi is licensed under the [Apache License 2.0](LICENSE) and comes with
no warranty (sections 7 and 8 of the license). In plain words:

- **It can change your machine.** Besides reading, medewi switches the
  machine on and off, and `levarestore` and `medewictl settings apply` write
  a new EEPROM image through the bootloader. That resets the controller, and
  a failed or cut transfer leaves a partly written image. Wrong settings can
  heat, pump or run the machine in ways it was not meant to. You run
  medewi at your own risk; the author is not liable for damage to your
  machine, your controller or anything else, to the extent the law allows.
- **Tested with one firmware only: leva! 3.2** on one machine. Other
  versions (the 3.3 beta, say) and other machines are untested; the protocol,
  the menu layout and the EEPROM image can differ. Run the conformance
  suite and take a backup first
  ([firmware update runbook](docs/runbooks/firmware-update.md)).
- **Not affiliated with leva!**, its author or its module vendors. leva!,
  its manuals and its Status Monitor are theirs; no vendor-authored content
  is in this repository.

Third-party components and their licenses: [docs/third-party.md](docs/third-party.md).

## Documentation

- [Use cases](docs/use-cases.md)
- [Inventory workflow](docs/inventory-workflow.md): a new coffee to doses left, `status` and `check`
- [Architecture](docs/architecture.md)
- [Decision records](docs/decisions/)
- [Phase 1 design](docs/design/2026-11-01-phase1-foundations.md)
- [Capture-session runbook](docs/runbooks/capture-session.md) (first contact,
  conformance runs, firmware-flash gate; release the machine from medewid
  first with `medewictl machine release`)
- [Firmware update](docs/runbooks/firmware-update.md): backup, medewid
  released and stopped, the vendor's flash (by the barista), the
  conformance gate and the settings diff
- [Troubleshooting a lost connection](docs/runbooks/troubleshoot-connection.md)
- [Restoring a backup](docs/runbooks/eeprom-restore.md) with `levarestore`,
  or by hand as the fallback, and changing settings with `medewictl settings apply`
  (bytes reach the bootloader port only through `levarestore` and
  medewid's apply; [decision 0009](docs/decisions/0009-bootloader-access.md))
- [CLI conventions](docs/cli-conventions.md) (GNU-style `--long` options,
  `--since`/`--until`, `systemd.time(7)` times, exit codes)

## Configuration

Instance settings come from two environment variables; neither is checked in:

- `MEDEWI_MACHINE_ADDR` — `host:port` of the machine's leva! text interface
  (port 23; the tools refuse port 2323 here, and `levarestore` and
  medewid take the bootloader's address from this host).
- `MEDEWI_XML_PATH` — path to your local copy of the firmware release's
  Status-Monitor XML (vendor content, never committed).

With [direnv](https://direnv.net/), create a local `.envrc` (gitignored):

```sh
use flake
export MEDEWI_MACHINE_ADDR=machine.example:23
export MEDEWI_XML_PATH=/path/to/leva-release.xml
```

Real captures and settings backups live in the gitignored `private/`
directory (see the runbook); nothing under it is ever committed.

## Daemon

`medewid` owns the machine connection, records every brew in SQLite, serves
the HTTP API, ops panel and Prometheus metrics. It is configured by flags or
environment variables (flags win):

| Variable | Flag | Default |
| --- | --- | --- |
| `MEDEWID_MACHINE_ADDR` (fallback `MEDEWI_MACHINE_ADDR`) | `--machine` | required |
| `MEDEWID_XML_PATH` (fallback `MEDEWI_XML_PATH`) | `--xml` | required |
| `MEDEWID_DB` | `--db` | `/var/lib/medewid/medewi.db` |
| `MEDEWID_LISTEN` | `--listen` | `:8443` |
| `MEDEWID_TLS_CERT`, `MEDEWID_TLS_KEY`, `MEDEWID_TLS_CLIENT_CA` | `--tls-cert`, `--tls-key`, `--tls-client-ca` | none |
| `MEDEWID_TLS_METRICS_CA` | `--tls-metrics-ca` | none; its certificates may only `GET /metrics` |
| `MEDEWID_HEALTH_ADDR` | `--health-addr` | `127.0.0.1:9114` (plaintext `/healthz`) |
| `MEDEWID_EVENT_EXEC` | `--event-exec` | none |
| `MEDEWID_RAW_DIR` | `--raw-dir` | `/var/lib/medewid/raw` |
| `MEDEWID_RAW_RETENTION` | `--raw-retention` | `168h`; `0` disables the raw log |
| `MEDEWID_RAW_MAX_MB` | `--raw-max-mb` | `256` |
| `MEDEWID_DISPLAY_EVERY` | `--display-every` | `5s`; `0` disables display sampling |
| `MEDEWID_DISPLAY_FOR` | `--display-for` | `500ms`; at most `2s` |
| `MEDEWID_RECONNECT_MAX` | `--reconnect-max` | `10s`, at least `1s`; cap of the reconnect backoff, so a power-on is noticed within it |
| `MEDEWID_WIFI_EVERY` | `--wifi-every` | `5min`, at least `10s`; `0` turns off reading the Wifi signal strength |
| `MEDEWID_WIFI_ADDR` | `--wifi-addr` | the machine's host, port 80; the Wifi chip's web interface |
| `MEDEWID_LOG_FLAVOUR` | `--log-flavour` | `text`; `systemd` drops timestamps and `level=` and prefixes syslog priorities for the journal |
| `MEDEWID_BOOTLOADER_ADDR` | `--bootloader` | the machine's host, port 2323; for `medewictl settings apply`; its host must be the machine's host |

The API requires mutual TLS: set the server certificate, key and client CA.
Every certificate the client CA signs is an admin. `--tls-metrics-ca`
(`MEDEWID_TLS_METRICS_CA`) optionally adds a second CA whose certificates
may only `GET /metrics`, for a Prometheus that should not switch the
machine or read the license key.
`--insecure-http` exists for local testing only and exits with an error when
combined with TLS settings.

**Raw traffic log.** medewid keeps what it exchanges with the machine in
`--raw-dir` for `--raw-retention` (7 days; capped at `--raw-max-mb`), so a
failure noticed days later can be troubleshot from the exact bytes. One
gzip file per session (rotated hourly) of JSON lines in the fixture event
format. Every chunk sent is kept; of the received lines only report lines
(`{`), display frames (`<`), banners (`$id:`), short machine notices such as
`[READY]`, and replies to commands medewid itself sent shortly before.
`MCu`/`MCm` replies (which contain the license key) are never logged: for
60 s after a dump, a received line is kept only if every record in it is
whole (a checksummed report, an intact frame, an exact banner or notice),
so a dump reply glued behind a cut-off record by a stream switch is
dropped too. Marks
(below) land in the log as `note` events. If an explicitly configured
directory cannot be opened, medewid exits 1; with the default directory it
only warns and runs without the log.
Metrics: `medewi_rawlog_dropped_total`, `medewi_rawlog_write_errors_total`,
`medewi_rawlog_redacted_lines_total` and the directory size
`medewi_rawlog_bytes`. Approximate replay through `levasim`
(it replays every received line, banners and replies included, as the
report stream):

```sh
gzip -dc FILE 2>/dev/null | grep '}$' > DIR/log.jsonl; levasim --fixtures DIR
```

The `grep` keeps only complete lines, so a file still being written or left
by a crash replays too.

**Decoding the raw log and captures: `levalog`.** `levalog events` prints one
line per event: seconds since the file start, wall time (raw logs only; captures carry no
exact start), direction (`tx`, `rx`, `note`), kind (`cmd`, `report`,
`frame`, `banner`, `notice`, `reply`, `note`, `fragment`, `partial`,
`redacted`; a `+` marks a piece split off a glued line) and the text:
reports as `name=value` with the vendor XML, display frames as backlight,
key, layout and the four LCD rows. `MCu`/`MCm` dumps (license key) are
replaced by one `dump redacted (N lines)` line unless `--show-dumps` is
given.

```sh
levalog [--xml F|DIR] events [--dir D] [-s|--since T] [-u|--until T] [--show-dumps] [FILE|DIR ...]

sudo levalog events -s '10:40' -u '10:45'          # brewhost: the raw logs in that window
levalog events --since=-10min                      # = recommended for readability; -s -10min works too
levalog events captures/shot2                      # a capture directory (or its log.jsonl)
levalog events /var/lib/medewid/raw/20261110T094200.000Z.jsonl.gz
```

Without FILE it reads the raw logs in `--dir` (default `$MEDEWID_RAW_DIR`,
then `/var/lib/medewid/raw`) that overlap the window, in time order, each
after a `# <path>` header (captures add `# notes: …` from their manifest;
`--no-header` leaves them out).
`--xml` defaults to `$MEDEWID_XML_PATH`, then `$MEDEWI_XML_PATH`; without
it `events` prints reports raw after one warning; `fields` and `runs` need
the XML (exit 2 without it). Times are `systemd.time(7)`
forms in local time (`2026-11-10 10:40`, `10:40`, `-5min`, `yesterday`,
` UTC` suffix), as for `journalctl -S/-U`; `--since`/`--until` work on
raw logs only. Exit codes: 0 ok, 1 read error, 2 usage error. On brewhost
the NixOS module installs a wrapper with the module's `xmlFile` built in,
since `sudo` drops `MEDEWI_XML_PATH`.

For analysis, `levalog fields` lists the report fields with stable keys,
`levalog runs` numbers the pump runs (shots, flushes, wand draws), and
`events` selects, projects and formats (`--format jsonl|csv`):

```sh
levalog runs -s yesterday --kind shot
levalog events -s yesterday --run 2 --margin 5s --format csv \
  --fields run_t,pump,pressure,pressure_sp,temperature_pid1,heat_pid,volume
```

The common questions are flags, so no `grep` or `awk` is needed:

```sh
levalog events -s yesterday --run 2 --every 0.5s --fields pressure,pressure_sp   # the curve of shot 2, twice a second
levalog events -s yesterday --run 2 --margin 5s --event report --fields pressure # the reports 5 s around shot 2
levalog events --run-at '2026-11-14 13:49:57 UTC' --every 0.5s --fields pressure # the curve of the shot at that time
levalog events -s yesterday --event report --fields pressure_sp                  # only the reports
levalog events -s yesterday --event notice --match ready                         # the [READY] notices
```

A recorded brew's curve is in medewid's database too: `medewictl brew points
ID [--every SPAN]` prints it without the raw logs, with the same buckets; the
raw logs hold the rest (every field, the notices, the LCD).

`--run-at TIME` names a run by its start time, as `medewictl brew show` prints
it, so the number does not depend on the window: it takes the run holding TIME
or starting at most 1 s after it (60 s for a time to the minute) and reads the
raw logs around TIME when there is no `-s/-u` or FILE. Two candidates or none
is exit 1, naming the runs. `extract` takes it too.

In text output, `--no-header` leaves out the `# <path>`, `# notes:` and `# xml:`
lines and the column header row (`events --every`, `fields`), so the rows can
go straight into a script.

`levalog shots` sums up each shot by phase, one row per shot: pre-infusion
(`pi_s`, `pi_ml`, the `[NEXT]` skips), the main phase (`main_s`, flow and
pressure at its start and end), the brew temperature and READY. The phase
boundary comes from the profile in use in `--settings BACKUP` (the MCm dump
the shot ran with); without it, or when the shot's profile label differs
from the backup's, the phase columns stay empty and `notes` says why:

```sh
levalog shots -s today --settings backup.mcm.hex   # how fast the main phase ran, how much went in before it, the skips, READY
```

`levalog programs` lists the machine program runs (warm-up, autotune,
pressure and flow test, backflush, descale, purge) with how sure each is
(`STATUS`) and how it ended (`OUTCOME`); `--settings BACKUP` checks them
against a settings backup, `events --program N` prints one.
`levalog extract` cuts a window of the raw logs (or `--run N` with
`--margin`) out as a capture directory, the shape levacap writes, to
become a fixture; `--out -` prints its `log.jsonl` lines instead:

```sh
levalog extract -s '2026-11-14 08:58:30' -u '2026-11-14 09:07' --out backflush --scenario backflush
```

For statistics, `levalog summary` says what each log or capture holds
(firmware, XML, modes, READY, runs, masked fields, gaps), `runs --stats
KEYS --agg LIST` adds per-run aggregates such as `pressure_max`, and
`events --every SPAN` resamples the reports into one row per bucket;
`levalog SUBCOMMAND --help` has examples (`levalog --help` lists the
subcommands).

Inside `nix develop`, `levalog` is already on PATH: a wrapper that builds
the working tree's `./cmd/levalog` (cached per repo path; run it inside
the repo or set `MEDEWI_REPO`) and runs it, so there is no need to build
it yourself. The `data` of raw logs and captures
is base64, so `grep` on a `log.jsonl` finds no machine text; use
`levalog events` (e.g. `--event notice --match ready` for `[READY]`).

`--xml` also takes a directory of `NAME.xml` files; each session uses the
XML it names, so logs from before a firmware update still decode.
`levalog events --help` and `levalog runs --help` have the full column
lists.

**Display, machine READY and marks.** Every `--display-every` medewid
switches the machine to its LCD mirror for `--display-for`, then back to
reports, so the raw log also shows what the display shows (programs, menus,
keys) at the cost of about 10 % of the report lines; other clients see the
same switch. It skips the samples while a shot or a flush runs, so their
curves keep every report line, but not while a program pulses the pump:
the latest frame naming the program, or showing the run menu, tells them
apart. `/api/status` carries the latest LCD rows (`display`) and
`machine_ready`, the machine's own `[READY]` announcement (cleared by eco,
standby or a disconnect); `ready` is medewid's earlier "boiler at
temperature". `[READY]` runs the event hook with `MEDEWI_EVENT=MACHINE_READY`
and drives `medewi_machine_ready`. `POST /api/mark` (`{"text": "…"}`, the
panel's Mark field or `medewictl machine mark`) writes `mark: …` into the raw log,
to find a moment again later. Design:
[docs/design/2026-11-05-display-sampling.md](docs/design/2026-11-05-display-sampling.md).

**Brew notes.** After tasting, you can attach a short note to a recorded
brew: `POST /api/brews/{id}/note` with `{"text": "…"}`, or `medewictl
brew note ID TEXT…`. The note goes into the brew's `notes` in the database, so
it survives a restart, and `GET /api/brews` and `last_brew` in
`/api/status` return it. A note is optional, one line, at most 200 bytes
of UTF-8, without control characters; a new note replaces the old one,
and `""` (`medewictl brew note --clear ID`) removes it. The ops panel does not
list brews yet, so it has no note field.

NixOS module (`nixosModules.medewid`): options
`services.medewid.{enable,package,environmentFile,xmlFile,tlsCert,tlsKey,tlsClientCA,tlsMetricsCA,bootloader,listen,healthAddr,openFirewall,ipAddressAllow}`.
Step-by-step deployment (certificates, sandbox, event hook, metrics,
alerts, backups): [docs/deployment.md](docs/deployment.md).
The service runs with `DynamicUser`, so it cannot open root-owned files
itself. `xmlFile`, `tlsCert`, `tlsKey`, `tlsClientCA` and `tlsMetricsCA` are therefore
delivered via systemd credentials (`LoadCredential`, read as root before
privileges drop): the files may be root-owned `0600` and live anywhere,
including `/home` or `/run/secrets`. The XML keeps its base name as
credential name, because the spec name must match the machine's `XML=`
reply. The `environmentFile` must contain `MEDEWID_MACHINE_ADDR` (and
optionally `MEDEWID_EVENT_EXEC`); a `MEDEWID_DB` or `MEDEWID_RAW_DIR` override must
stay under `/var/lib/medewid`. The unit orders after `time-sync.target`, which
makes an unsynced clock less likely to prune the raw log; a hard guarantee
that the clock is synced needs `systemd-time-wait-sync` (your choice; the
module does not enable it). The module never passes `--insecure-http`.

`medewictl` is the client: `MEDEWID_URL` plus `MEDEWICTL_CERT`,
`MEDEWICTL_KEY` and `MEDEWICTL_CA` for the client certificate and the
server CA. Unset, the three files default to `client.crt`, `client.key` and
`ca.crt` in `$XDG_CONFIG_HOME/medewi` (`~/.config/medewi`). Against a local `medewid --insecure-http`, pass `--insecure` with an
`http://` URL instead; `--insecure` never skips certificate checks over
`https://`, and an `http://` URL without it is refused.

```sh
medewictl status                       # the first glance: connection, machine, default recipe, counters
medewictl check                        # what is not in order, with the command that fixes it
medewictl brew list                    # the newest shots with their recipe (--all: with flushes)
medewictl brew note 42 a bit sour, grind finer
medewictl brew weigh 42 --in 18.2 --out 44
medewictl brew move 42 --to 2          # a shot is linked once, when it ends; move it by hand
medewictl recipe default 1             # new shots link to this recipe
medewictl recipe set 1 --grind 2.2     # adds a version
medewictl batch open 1                 # a package you opened; then: batch portion
medewictl machine power eco            # active | eco | standby
medewictl machine release --until=+1h30min   # free the machine; default +1h; also 15:00 (systemd.time)
medewictl machine reclaim              # take it back early
medewictl settings backup --out DIR    # DIR defaults to $MEDEWICTL_BACKUP_DIR
medewictl settings apply --dry-run --set 'PID 1/Eco=79'   # change a setting: plan first, then a confirm
medewictl maintenance add descale --note "citric acid"
medewictl export --output export.json  # everything as one JSON document
medewictl --insecure --url http://127.0.0.1:8080 status
```

The list above is the common part. `medewictl --help` lists the command
groups (overview, inventory, brewing, machine); `medewictl GROUP --help`
has a group's workflow, commands and examples. How a new coffee goes from
the shelf to a recipe with doses left: [docs/inventory-workflow.md](docs/inventory-workflow.md).

Tab completion for bash and zsh comes from the same command table as the
help pages. The Nix package installs it; otherwise add one line to your
shell's startup file:

```sh
source <(medewictl completion zsh)    # or: source <(medewictl completion bash)
```

In zsh, `compinit` must have run first (`autoload -U compinit && compinit`
in `~/.zshrc`, before this line); the script calls `compdef`.

`--format json` is on every command that prints a record or a list: one
JSON document on stdout with the daemon's field names, an array for a
list. On `settings apply` it goes with `--dry-run` (the plan) and `--status`; there
`--json FILE` stays the plan's input. See
[docs/cli-conventions.md](docs/cli-conventions.md).

The inventory and the recipes are records: medewi stores them and shows the
doses left per batch, but does not load a recipe onto the machine
([decision 0010](docs/decisions/0010-recipe-data-model.md)). A shot is
linked once, when it ends: to the next recipe if you tapped one at or
before the pump started, else to the default, else to nothing. Each linked shot
counts one dose of its batch. `brew list` shows where a shot ran with
another profile or temperature than its recipe says, and may suggest the
one other open recipe that fits. medewi never moves a shot by itself.

`machine release` makes medewid give up the machine until the given time (it
returns once the connection is closed, so `medewictl machine release && levacap …`
works); the release survives a daemon restart and ends by itself, or with
`machine reclaim`. The ops panel shows it with a Reclaim button.

`settings backup` reads the controller settings and writes two files into `DIR`:
`<ts>_<fw>[_<note>].mcu.txt` and `.mcm.hex` (one timestamp for both), where
`<ts>` looks like `2026-11-03T041500Z` and `<fw>` is the firmware version;
`--note` adds `<note>`. A damaged MCu dump is refused. Read the files with
`levabak check|show|diff DIR` (offline; `levabak SUBCOMMAND --help`; `--newest` takes
the newest backup of `DIR`, `diff --newest DIR` the two newest; `levabak write` makes an edited image file, or
with `--check` only checks the edit). The files contain
the license key: they are written `0600` and must never be committed. If the
`mcm` dump fails, the `mcu` file already written stays in `DIR`.
`--only mcu|mcm` fetches one dump alone, as one file; with `--out -` it
prints the dump without the `==>` line (redirect it into a file under a
`umask 077`).

`levarestore BACKUP` puts a backup's EEPROM image back on the machine:
it checks the file as `levabak check` does (given the `.mcm.hex` file,
it also reads the `.mcu.txt` next to it, if there is one, and
cross-checks the settings), sends the image to the bootloader and reads
it back with `MCm`
([decision 0009](docs/decisions/0009-bootloader-access.md)). The
controller resets, and the machine comes back as after a power-on, so
each run needs the barista's yes: the tool asks on the terminal. It
needs the machine released from medewid:

```sh
MACHINE=machine.example:23
SRC=$(ls private/backups/*_pre-restore.mcm.hex | tail -1)
medewictl machine release --until=+1h
levarestore --machine "$MACHINE" "$SRC"
medewictl machine reclaim
```

The procedure, and what to do when a run fails, is in
[docs/runbooks/eeprom-restore.md](docs/runbooks/eeprom-restore.md);
`levarestore --help` has the outcomes.

`medewictl settings apply` changes settings through medewid, with no release.
medewid makes a plan: it takes a fresh backup and sets the values in
its image. medewictl saves the plan's two dumps as a backup (note
`pre-apply-ID`, into `--out DIR` or `$MEDEWICTL_BACKUP_DIR`), shows each
old and new value and the cost, and asks for the word `apply` on the
terminal. Then medewid sends the image through the bootloader, puts the
power state back and reads back `MCm` and `MCu`. `--json FILE` takes the
settings from one flat JSON object of strings, `{"PATH": "VALUE"}`; a
path given twice is not an error, the last one wins. `--dry-run` makes
the plan and stops; `--confirm ID --yes` confirms it later, for an
agent after the barista's yes. A failed apply stays open until the
barista runs `--retry ID`, `--rollback ID` or `--close`
([decision 0009](docs/decisions/0009-bootloader-access.md); the
runbook's part "With `medewictl settings apply`").

### Local trial run without TLS

To try the daemon from a checkout against the real machine, without NixOS
or certificates. Stop every other client first (`levacap`, the vendor
Status-Monitor app): only one client may talk to the machine, and
starting or stopping the report stream affects every client.

Terminal 1, the daemon (the `.envrc` above provides `MEDEWI_MACHINE_ADDR` and
`MEDEWI_XML_PATH`):

```sh
MEDEWI_BIN=$HOME/tmp/medewi-bin
MEDEWI_DATA=$HOME/tmp/medewi-data
nix develop --command go build -o "$MEDEWI_BIN/" ./cmd/medewid ./cmd/medewictl
mkdir -p "$MEDEWI_DATA"
"$MEDEWI_BIN/medewid" --insecure-http --listen 127.0.0.1:8080 --db "$MEDEWI_DATA/medewi.db" --raw-dir "$MEDEWI_DATA/raw"
```

Expect `medewid serving … tls=false`, then `connected … firmware=…` and
`reports started`. If `spec_ok` stays false, the XML name does not match
the machine's `XML=` reply (logged as an error). Ctrl-C stops the reports
(`MC `) and exits.

The panel is at <http://127.0.0.1:8080/>. A browser gets the regular's
view first (pick a drink, see the steps); "barista view" at the bottom
switches to the last shot with its curves (live while the pump runs),
the recipes, the machine controls and the last time each kind of
maintenance was done, and a cookie keeps that choice.
The machine controls' buttons send real power commands (`MCa`, `MCe`,
`MCE`), verified against the report stream for up to 10 s. They are
refused while a brew is open (including the few seconds after the pump
stops), before the first report arrives, and when the machine is already
in that state.

Terminal 2, the client:

```sh
MEDEWI_BIN=$HOME/tmp/medewi-bin
export MEDEWID_URL=http://127.0.0.1:8080
"$MEDEWI_BIN/medewictl" --insecure machine status
"$MEDEWI_BIN/medewictl" --insecure machine power eco      # active | eco | standby
mkdir -p private/backups
"$MEDEWI_BIN/medewictl" --insecure settings backup --out private/backups
```

Pull a flush and a shot: they appear in `medewictl machine status` (`last_brew`)
and under `$MEDEWID_URL/api/brews`; counters are at `$MEDEWID_URL/metrics`.

## Build and test

```sh
nix develop                   # Go toolchain, linters
go test ./...                 # unit + conformance against the simulator
nix build .#levasim           # also .#levacap, .#levalog, .#levabak, .#levarestore, .#medewid, .#medewictl
go run ./cmd/levasim --fixtures testdata/fixtures/synthetic
```

`levasim` repeats the idle banner about once a second while no stream is on, like the machine. `levasim --bootloader ADDR` also serves the bootloader port; it is off by default, the first byte on that port resets the simulated controller into its bootloader, and the tripwire stays the default on 2323.
