# CLAUDE.md

Guidance for Claude Code when working in this repository.

## What this is

medewi: a per-coffee recipe system for espresso machines running the leva!
controller firmware. Phase 1 (complete): protocol library (`leva/`),
machine simulator (`sim/`, `cmd/levasim`), conformance suite
(`conformance/`), capture tooling (`cmd/levacap`). Phase 2 (implemented):
the always-on daemon `medewid` (`daemon/`, `watch/`, `brew/`, `store/`, `rawlog/`:
exporter, brew DB, power control, release/reclaim of the machine, the panel, raw traffic log,
the Wifi chip's signal strength), the client `cmd/medewictl`,
the settings-backup reader `cmd/levabak` (`backup/`: check, show, diff; `write` makes an edited EEPROM image file),
the log decoder `cmd/levalog` (`logview/`, `systime/`, `program/`, `shotphase/`; its `extract`
turns a raw-log window into a fixture, its `programs` finds program runs,
its `shots` sums up shots by phase),
the restore client `bootloader/` (with `xmodem/`) and `restore/` (one
restore session and the read-back compare), used by `cmd/levarestore`
(sends a backup's EEPROM image to the bootloader and reads it back) and
by medewid's apply (`medewictl settings apply`: changes settings with an edited
image, a plan, a yes and read-backs; decision 0009;
`medewictl settings show` writes its `--json` file)
and the NixOS module `nix/module.nix`; the store holds the inventory
(roasters, coffees, batches, drinks) and recipes in versions, with
`medewictl` commands for them (decision 0010); profiles and machine
reads (`medewictl machine`, `profile`: the library holds what the machine
held and what `profile import` added from a file, nothing is written to
the machine) and a profile on each recipe version;
shots are linked to recipes (the default or the next one;
`medewictl brew list`; a shot's curve: `medewictl brew points`); `medewictl export` writes recipes, versions, shots
and profiles as one JSON document; the panel (`daemon/panel*.go`,
`daemon/panel/`: Go templates, htmx and uPlot) has a regular's view (pick a
drink, see the steps) and a barista's view (last shot, recipes, an
"adjust" form, the machine controls, the last maintenance per kind); the barista's view draws a shot's
curves (`chart.js`: live while the pump runs, on each finished shot, with
the previous shot of the coffee pale behind) and lists the shots of one
coffee; it sets no temperature and sends
the machine nothing new; `medewictl maintenance` is a hand-kept log of
backflushes, descales and part changes (schema 6). Recipe execution is
still to come.
Start with
[docs/architecture.md](docs/architecture.md); decisions live in
[docs/decisions/](docs/decisions/), plans in `docs/superpowers/plans/`,
operator procedures in [docs/runbooks/](docs/runbooks/),
[docs/procedure.md](docs/procedure.md) and
[docs/deployment.md](docs/deployment.md).

## Commands

```sh
nix develop                       # toolchain (go, gopls, golangci-lint, gofumpt; socat, picocom, sx for the restore runbook)
nix develop --command go test -race ./leva/ -run TestName -v   # one test
go run ./cmd/levasim --fixtures testdata/fixtures/shot-genlever # replay a real shot
levalog summary captures/   # in nix develop: levalog runs the working tree's code
levarestore --help          # the restore (decision 0009); against the machine only after the yes (hard rules)
medewictl settings apply --help      # change settings: a plan, then a confirm by its id; the confirm only after the yes (hard rules)
```

Every command follows [docs/cli-conventions.md](docs/cli-conventions.md):
pflag `--long` options, `--since/-s`/`--until/-u`, `systemd.time(7)` forms
via `systime`, env vars as defaults, exit codes 0/1/2.

The fast gate — run it before EVERY commit:

```sh
nix develop --command gate   # golangci-lint run + fmt --diff, go vet, go test -race, go mod tidy -diff
```

It runs the flake checks' commands with the same tools in the working
tree, on warm caches. The full gate — run it before every push, and
before committing changes to `go.mod`/`go.sum`, `flake.nix` or `nix/`
(CI runs the same):

```sh
nix flake check -L     # builds + lint, fmt, vet, test -race, tidy, VM test, module eval
nix build .#checks.x86_64-linux.test -L   # one check
```

The panel's three outside files are not in the repository:
`daemon/panel/static/htmx.min.js`, `uplot.min.js` and `uplot.min.css`.
The flake fetches and pins them (`htmx`, `uplotJs`, `uplotCss` in
`flake.nix`, listed in `fetchedStatic`), adds them to the source of every
build and check, and the dev shell copies them into the working tree when
it starts. A `go build` or `go test` of `./daemon/` outside `nix develop`
in a fresh checkout fails on the missing files; enter the dev shell once.

The flake only sees files git tracks: `git add` new files first, or the
check runs without them. The checks' source is only Go files, `go.mod`,
`go.sum`, `.golangci.yml`, `testdata/`, embedded assets
(`daemon/panel/`, plus the fetched htmx and uPlot) and the Grafana dashboard
(`nix/grafana/medewi.json`, read by a test), so docs-only commits hit the
cache. Tests needing `MEDEWI_XML_PATH` skip inside the sandbox; run them
with `nix develop --command go test …` when you touch them. After
`go.mod`/`go.sum` changes, update `vendorHash` in `flake.nix` (the build
error prints the new one).

Config comes from env vars (`MEDEWI_MACHINE_ADDR`, `MEDEWI_XML_PATH`) via a
local, gitignored `.envrc` — see the README's Configuration section.

## Hard rules

- **Bytes go to port 2323 only through `bootloader.Restore`.** It is the
  machine's bootloader port; the first byte resets the controller. Its
  callers are `levarestore` and medewid's apply (`medewictl settings apply`),
  both through `restore/`
  ([decision 0009](docs/decisions/0009-bootloader-access.md)); nothing
  else connects there. `leva.Dial` refuses the port; the sim ships a
  tripwire; keep both. The restore by hand in
  [docs/runbooks/eeprom-restore.md](docs/runbooks/eeprom-restore.md)
  stays as the fallback, for a person (decision 0008).
- **An agent asks before every restore against the machine:** every
  `levarestore` run, and every `medewictl settings apply` with `--confirm`,
  `--retry` or `--rollback`.
  Every time, and the question says which image, what changes, and what
  the restore costs: the controller resets, the machine is away for about
  a minute, and it comes back as after a power-on (it heats, cold mode is
  lost). A yes covers one run. The yes is the person's own, given to
  the agent that will run the command; a yes passed on by another agent
  does not count. With `levarestore --yes`, the address goes on the
  command line (`--machine`). An agent never types into the bootloader
  by any other means.
  For `medewictl settings apply`: a plan (`--set`, `--json`, `--dry-run`) and
  `--status` are free. The question shows the plan's changes and cost
  (the `--dry-run` output); the yes covers that plan's id only.
  `--close` resets nothing, but an agent runs it only when the person
  says so.
- **Real-machine contact only when the user explicitly asks.** Machine
  tests are double-gated (`MEDEWI_MACHINE_ADDR` set AND
  `MEDEWI_MACHINE_CONFIRM=1`). At most one process talks to the machine;
  stream toggles (`MCr`/`MC `) are GLOBAL machine state.
- **Read-only command whitelist:** `MCh MC? MCu MCm MCb MCf` plus
  `MCr`/`MC ` stream control and `MC@` (display mirror). Never send the
  display protocol's button codes (`MC` + a raw byte): they press keys.
  The one exception is
  [docs/runbooks/serial-menu-probe.md](docs/runbooks/serial-menu-probe.md)
  (#81): there the barista types its listed strings by hand, in the
  session the barista asked for. An agent never types them, and no code
  sends them. Anything that writes (setpoints, `MCc`
  functions, `MCa`, PID constants) only lands via an explicitly planned
  write feature with a setpoint clamp, watchdog and verify-after-write.
  For the pure power toggles `MCa`/`MCe`/`MCE` (phase-2 daemon design) the
  clamp is vacuous and the watchdog is the firmware's own eco/standby
  timers; verify-after-write is still mandatory. An apply (`medewictl
  settings apply`: an edited EEPROM image through the bootloader) is such a
  planned feature: its clamp is the range the menu offers where the
  layout knows one (`--allow-out-of-range` overrides it, marked in the
  plan), else only the entry's encoding; the plan shows every old and
  new value before the yes; the watchdog is the firmware's own;
  verify-after-write is the `MCm` and `MCu` read-backs. The clamp stays
  a requirement for live writes.
- **The Wifi chip's web interface (port 80): GET only.** It has no
  login, and its POST endpoints reset the controller, send text to it
  and change Wifi, MQTT and serial settings
  ([docs/machine-behaviour.md](docs/machine-behaviour.md)). Never POST
  there, and fetch only the known pages and status endpoints. medewid's
  one request there is `GET /mqtt` (`daemon/wifi.go`); a port of the
  serial line is refused as its address.
- **Never commit:** vendor-authored content (the Status-Monitor XML, help
  text), real `MCu`/`MCm` dumps (license key inside), private hostnames or
  paths. `private/` and `captures/` are gitignored;
  `conformance/real_fixtures_test.go` trips on known-private strings.
- The raw log must never contain `MCu`/`MCm` reply lines; keep the `rawlog`
  allowlist and its tests.
- Personas are "barista" and "regular" — no real personal names.
- Pure Go, no cgo (protects cross-compile and gomobile paths).
- TDD (failing test first), conventional commits, one feature branch + PR
  per unit of work; CI runs the full gate.

## Architecture in one breath

`leva/` owns the wire: spec parsing from the vendor XML (loaded at runtime,
never committed), fixed-width record decode with optional `~HH` checksum
(`VerifyChecksum` BEFORE `Decode`), and a race-clean `Conn` (two-phase
`Command` with first-line timeout; `WaitReady` readiness gate; CRLF-stripped
lines; `Tap` for capture). `sim/` replays `fixture/` logs with the real
machine's semantics (global reporting toggle, idle-banner heartbeat that
pauses during reporting, whole-message client queues). `conformance/`
asserts the protocol model against sim (CI) or machine (gated) — it is also
the firmware-flash gate. `cmd/levacap` records fixtures atomically;
`cmd/levasim` serves them, replaying reports after `MCr` and holding the
current LCD (latest recorded frame passed), mirrored every 100 ms after
`MC@` (the last one sent wins). `sim` can also serve the bootloader
port: shared line, menu, `e` with XMODEM into a 4 KiB image that `MCm`
reads back. It is off by default, and the tripwire stays. `bootloader/`
runs one restore session (banner, menu, `e`, XMODEM via `xmodem/`) and
writes no other bytes; its `Dial` has one caller, `restore/`, which
runs the session and compares the image read back. `restore/` serves
`cmd/levarestore`, which checks the backup, asks for the yes, and reads
the image back with `MCm` on port 23, and medewid's apply: a plan edits
a fresh image, a confirm by the plan's id ends medewid's session, sends
the image and reads back `MCm` and `MCu`; a failed apply stays open
until the barista retries, rolls back or closes it (decision 0009).

## Empirical machine facts (from real captures; keep code consistent)

Details and evidence: [docs/machine-behaviour.md](docs/machine-behaviour.md).

- Report lines: 289 bytes, ~4/s, offsets count from the leading `{`.
- Banner `$id: leva! (3.2)` ~1/s when idle, SILENT while reporting — also
  for a new connection: a stream left on by another client means no banner
  at all (`levacap session-reset` clears it).
- `MC@` mirrors the LCD: one 69-char `<BKL…>` frame every 100 ms
  (backlight, pressed key, layout, four 16-char lines). Banners are silent
  meanwhile; `MC ` stops the display stream too. `MCr` and `MC@` are
  mutually exclusive: the last one sent wins, so the daemon cannot watch
  both. A switch can glue a cut-off report or frame to the next record
  (`leva` splits them).
- READY arrives as an unsolicited `[READY]` line (also in report mode);
  the LCD shows it in place of the setpoint for about 10 s. `Heat PID
  (average)` updates once a minute, and READY came right after such an
  update both times. No READY while the profile in use carries
  its own PID 1 setpoint below the machine-wide one (back when both agree).
  While the profile in use has its own PID 1 setpoint, the menu can show
  `PID 1/Setpoint` without a number (`°`), even with both equal, but not
  always (#177); the stored value is unchanged.
- `Pressure SP` is set during profiled shots, `?????` during flushes and
  program pump pulses. Programs (warm-up: setpoint 110 °C ramping down,
  pump pulses) override the setpoint; the LCD names them.
- A command sent shortly after connect is silently swallowed — even just
  after the first banner. Always go through `leva.WaitReady`.
- A reply's first byte can take >300 ms (hence the two-phase `Command`).
- Eco entry: mode field (offset 4) reads `ECO` and the setpoint drops
  (e.g. 91 → 79), temperatures stay live. STANDBY is the deeper state:
  nearly all report fields are `?`-masked while the stream keeps flowing.
  PID1 control off: mode `CLD`, setpoint and PID fields masked,
  temperatures live.
  Report lines can include user-defined profile/dose label strings.
- Every report ends in `~ HH}` (bytes 284–287): HH = two's complement of
  the sum of bytes 0–283. `leva.VerifyChecksum` only recognises `~HH` at
  the very end of the line, so it never checks this one.
- Report byte 2 (not in the XML) is the pump marker: `*` while leva!
  drives the pump, `-` otherwise, `?` in standby. Wand draws (hot-water
  switch, wired past leva!) show flow with marker `-`. Pressure rises to
  the OPV with the pump off (thermal expansion) — not a pump signal.
  The Volume field resets to 0 at each leva! pump start (but not between
  the pump pulses of the warm-up and descale programs: it counts on
  through the program; the pressure test resets it 2.8 s before its pump starts)
  and keeps counting during wand draws. It is 3 characters wide and
  reads `?` above 999 ml; `field_31` (offset 155, unit `ticks`) is the
  raw flow-meter tick counter, which keeps counting. The Flow rate field is a decaying estimate
  that lingers for seconds after the pump stops.
- `MCu` lines are `"| "` x depth + a 15-char cell (a `...` cell, or a
  full-width cell ending in `..`, is a menu; menus may be empty); a dump can lose lines mid-dump and still end in `Cancel`:
  verify with `levabak check`, the daemon refuses damaged ones.
- Dumps pause mid-reply (524 ms seen): fetch them with `CommandOpts` and
  `leva.DumpIdleGap`, never send into a running dump — it restarted the
  controller once, and a restart drops cold mode.
- The bootloader port (2323) shares the controller's serial line with
  port 23, in both directions. Its menu keys are single lower-case
  bytes from either port: the `MCr` that medewid sent into the menu
  typed `r` (`Reset AVR`, then silence). Release the machine first.
- The bootloader stores Intel HEX records as they arrive (seen for the
  first blocks of a refused and of a cut transfer). Treat every refused
  or cut transfer as a partly written image: restore the unedited image
  again.
- The profile slot (0x6B bytes, four from 0x04FF) is fully mapped, with
  its reserved bytes; a read that finds another value in them is
  refused. See [docs/machine-behaviour.md](docs/machine-behaviour.md).
- Serial-menu writes (one probe session): `MCc` names keep inner spaces,
  none before a digit (`MCcPROFILE1`, `MCcSP USER1`). No write gets a
  reply line; only the next report shows its effect. `MC+`/`MC-` act on
  the setpoint in effect (a profile's own one, the eco one in eco), the
  step stored after more than 2.6 s; `MC#` cycles 1.0 → 10 → 0.1. In eco
  and standby a write wakes the machine and takes effect. A reply goes
  to every client.
- `MCm` ends with `:00000001F`, one digit short of the Intel HEX EOF
  `:00000001FF`; 256 contiguous 16-byte data records precede it.
