# levarestore Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A command `levarestore` that sends a stored backup's EEPROM image to the machine's bootloader and reads it back, with decision record 0009 that allows it.

**Architecture:** `cmd/levarestore` checks the backup with the `backup` package, gets the barista's yes (a prompt on the controlling terminal, or `--yes`), dials the bootloader through the new `bootloader.Dial`, runs `bootloader.Restore`, then dials port 23 with `leva.Dial` and compares `MCm` with the image sent. Everything is tested against `sim.Server`; no test and no agent reaches the real machine.

**Tech Stack:** Go (pure, no cgo), `spf13/pflag`, the repo's `backup`, `bootloader`, `leva`, `sim`, `systime`. No new dependency.

**Spec:** [docs/superpowers/specs/2026-12-02-levarestore-design.md](../specs/2026-12-02-levarestore-design.md)

## Global Constraints

- No contact with the real machine. Tests dial `127.0.0.1` only and never read `MEDEWI_MACHINE_ADDR` from the real environment (the command gets its environment injected). No implementer runs `levarestore` against anything but a simulator it started itself.
- Every byte to a bootloader port comes from `bootloader.Restore`. `levarestore` itself writes nothing to that connection. `leva.Dial` keeps refusing port 2323; the simulator's tripwire stays.
- No flag skips a check. `--yes` only answers the prompt, and with it `--machine` must be given on the command line.
- The client closes the connection right after the last acknowledgement. No settle wait, no option for one.
- The read-back rule is "identical": any byte that differs is exit 1.
- Exit codes: 0 restored and read back identical; 1 anything failed or was refused; 2 wrong usage (also: no terminal and no `--yes`; `--yes` without `--machine` on the command line).
- CLI conventions (`docs/cli-conventions.md`): pflag long options, env vars as defaults named in the help, spans parsed with `systime.ParseSpan`.
- Tests use synthetic backups (`backup/backuptest`) only. Timing tests assert outcomes and bytes, never durations; waits are injected.
- Never commit vendor content, real dumps, private hostnames or real personal names. Personas are "barista" and "regular". Example host in docs: `machine.example`.
- TDD: failing test first. Fast gate `nix develop --command gate` before every commit; full gate `nix flake check -L` before the last commit of a task that touches `flake.nix` or `nix/`. Conventional commits, `Refs #87`.
- Comments, messages and docs in simple, plain English.

## Review Focus

1. A backup argument that resolves to two backups, or to one without an `MCm` file: refused before the prompt, with a message that says what was found.
2. `--yes` with the address only in the environment must make no connection at all, not even to port 23.
3. A `Partial` outcome must never be followed by a read-back or by the word "ok"; its message says to run the same command again and not to reclaim.
4. The firmware comes back slowly: the first dial to port 23 is refused and a first `MCm` dump is damaged; the read-back tries again until `--timeout`.
5. `--wire-log` on a path that exists: refused before the prompt, and the existing file is untouched.

Each has its test in Task 4 or 5.

---

### Task 1: `backup.Backup.Problems`

**Files:**
- Modify: `backup/files.go` (new method), `cmd/levabak/check.go` (use it)
- Test: `backup/files_test.go`

**Interfaces:**
- Produces: `func (b *Backup) Problems(l Layout, haveLayout bool) []Problem`: the `MCu` problems, then the `MCm` problems, then, when both halves are loaded and `haveLayout`, those of `CrossCheck(b.MCu, b.MCm, l)`. Nil for a whole backup.

- [ ] **Step 1: Failing test** `TestBackupProblems`: a whole synthetic pair gives none; a damaged `MCm` gives its problems; a pair whose `MCu` value contradicts the image gives the cross-check problem with a layout and none without; a backup with only one half gives that half's problems.
- [ ] **Step 2: Run** `nix develop --command go test -race ./backup/ -run TestBackupProblems -v`. Expected: does not compile.
- [ ] **Step 3: Implement** the method and replace the three `append` blocks in `checkCmd` with it. `levabak check`'s output must not change.
- [ ] **Step 4: Run** `nix develop --command go test -race ./backup/ ./cmd/levabak/`. Expected: PASS.
- [ ] **Step 5: Gate and commit** `refactor(backup): a backup lists its own problems`.

---

### Task 2: `bootloader`: `Dial`, the firmware check, the banner callback

**Files:**
- Modify: `bootloader/bootloader.go`, `bootloader/doc.go`
- Test: `bootloader/bootloader_test.go`

**Interfaces:**
- Produces:

```go
// Dial opens a TCP connection to a bootloader port, with a limit of 10 s.
// Its only allowed caller is cmd/levarestore (decision 0009).
func Dial(ctx context.Context, addr string) (net.Conn, error)

var ErrFirmware = errors.New("bootloader: the machine runs another firmware version")

type Options struct {
	// … existing fields …
	// Firmware, if set, is the version the idle banner must carry
	// (leva.FirmwareVersion of the banner line).
	Firmware string
	// Banner, if set, is called once with the idle banner's line.
	Banner func(line string)
}
```

- With `Firmware` set and a banner of another version (or none): `NotStarted`, an error that wraps `ErrFirmware` and names both versions, nothing written. The stream check (`ErrBusy`) still comes first.
- `doc.go`: the package no longer says "never dials" or "nothing uses it yet"; it names `Dial`, its one caller and decision 0009. The `// Guess:` comment about the close stays.

- [ ] **Step 1: Failing tests** `TestRestoreFirmware` (match → `Sent`; `(3.1)` against `3.2` → `NotStarted`, `ErrFirmware`, nothing written, closed; banner without a version → the same), `TestRestoreBannerCallback` (called once, with `$id: leva! (3.2)`), `TestDial` (a `net.Listen("tcp", "127.0.0.1:0")` listener accepts; a closed port fails; a done `ctx` fails).
- [ ] **Step 2: Run** `nix develop --command go test -race ./bootloader/ -run 'TestRestoreFirmware|TestRestoreBannerCallback|TestDial' -v`. Expected: does not compile.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `nix develop --command go test -race -count=20 ./bootloader/`. Expected: PASS.
- [ ] **Step 5: Gate and commit** `feat(bootloader): dial, firmware check and banner callback`.

---

### Task 3: `sim`: change what `MCm` reads back

**Files:**
- Modify: `sim/sim.go` (`Config`, `commandLocked`)
- Test: `sim/image_test.go`

**Interfaces:**
- Produces: `Config.MCmImage func(img []byte) []byte`: if set, the simulator answers `MCm` after a write from what it returns for a copy of the stored image. For tests of a read-back that differs. `Server.Image()` is not affected.

- [ ] **Step 1: Failing test** `TestMCmImageHook`: after a restore (the file's existing helpers), a hook that flips byte 0x0200 makes the `MCm` reply differ in exactly that byte, and `Image()` still equals what was sent.
- [ ] **Step 2: Run** the test. Expected: does not compile.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `nix develop --command go test -race ./sim/`. Expected: PASS.
- [ ] **Step 5: Gate and commit** `feat(sim): a hook for the image that MCm reads back`.

---

### Task 4: `cmd/levarestore`: arguments, checks, summary and the yes

No network in this task: the command ends after the yes with a call to a `session` function that Task 5 fills in (here a stub that the tests replace).

**Files:**
- Create: `cmd/levarestore/main.go`, `cmd/levarestore/help.go`
- Test: `cmd/levarestore/main_test.go`

**Interfaces:**
- Consumes: `backup.Resolve`, `(*Backup).Load`, `(*Backup).Problems` (Task 1), `backup.LayoutFor`, `systime.ParseSpan`.
- Produces (unexported, for Task 5):

```go
// env is what the command takes from outside, so tests can replace it.
type env struct {
	stdout, stderr io.Writer
	getenv         func(string) string
	tty            func() (io.ReadWriteCloser, error) // opens /dev/tty
}

// job is a restore that passed the checks and has the barista's yes.
type job struct {
	img        []byte        // 4096 bytes
	firmware   string
	machine    string        // port-23 address
	bootloader string        // bootloader address
	timeout    time.Duration
	wire       io.Writer     // nil without --wire-log
}

func run(ctx context.Context, args []string, e env) int
```

`main` calls `run` with `signal.NotifyContext(context.Background(), os.Interrupt)`.

Flags: `--machine` (default from `MEDEWI_MACHINE_ADDR`), `--bootloader` (default: host of `--machine`, port 2323), `--timeout` (span, default `90s`), `--wire-log FILE`, `--firmware V`, `--yes`, `--help`. Exactly one positional argument.

Order, each failing step ends the command before the next:

1. Usage errors → exit 2: unknown flag, not exactly one argument, no machine address, a bad span, `--yes` while `--machine` was not given as a flag (`fs.Changed("machine")`).
2. The backup → exit 1: `backup.Resolve` must give exactly one backup with an `MCm` file ("found N backups" / "no MCm file"); `Load`; no firmware version from the name or `--firmware`; `Problems` not empty (print each as `levabak check` words it and "damaged: not restored"); image not 4096 bytes.
3. `--wire-log`: create with `os.OpenFile(path, O_WRONLY|O_CREATE|O_EXCL, 0o600)`; a failure → exit 1.
4. The summary on stdout, exactly these lines (values filled in):

```
image:    <base name of the MCm file>  (check: ok, firmware <V>)
machine:  <machine>, bootloader <bootloader>
This resets the controller. The machine is away for about a minute
and comes back as after a power-on: it heats, and cold mode is lost.
All settings are overwritten with the image.
medewid must be released for at least 15 more minutes (medewictl release).
```

5. The yes. With `--yes`: go on. Without: `e.tty()`; an error → exit 2 with `levarestore: no terminal to ask on; a person runs this at a terminal, or pass --yes once the barista has said yes to this run`. On the terminal write `Type "restore" to go on: ` and read one line; anything but `restore` (surrounding space trimmed) → exit 1, `not confirmed: nothing was sent`.
6. Call the session function with the `job`; its return value is the exit code.

`--help` (stdout, exit 0) has, in this order: the synopsis; what it does in two sentences; what a restore costs (the summary's three lines); "Each run needs the barista's yes" with the prompt and `--yes` (and that `--yes` wants `--machine` on the command line); the order `medewictl backup`, `levabak check`, `medewictl release`, `levarestore`, `medewictl reclaim`, `medewictl backup`, `levabak diff`; one line per outcome (not started, reset only, partly written, sent but read-back differs) with what to do; the flags with their env vars; the exit codes; a pointer to `docs/runbooks/eeprom-restore.md`.

- [ ] **Step 1: Failing tests**, with a fake `env` (buffers, a map for the environment, a `tty` that returns a scripted reader/writer or an error) and a recording session stub:

| Test | Asserts |
|---|---|
| `TestUsage` | each usage error of step 1: exit 2, session not called |
| `TestYesNeedsMachineFlag` | `--yes` with the address only in the env: exit 2, session not called, stderr names `--machine` |
| `TestBackupRefused` | two backups in a directory; only an `MCu` file; a damaged `MCm`; a pair that fails the cross-check; no firmware version: exit 1, no summary, `tty` not opened, session not called |
| `TestSummary` | the six lines, with the base name and both addresses; `--bootloader` overrides the derived one |
| `TestConfirm` | `restore\n` → session called with the image, firmware, addresses and timeout; `yes\n`, empty line, EOF → exit 1, session not called; the question was written to the tty, not to stdout |
| `TestNoTerminal` | `tty` fails, no `--yes`: exit 2, the message names `--yes` and the barista |
| `TestYes` | `--yes --machine A`: `tty` never opened, session called |
| `TestFirmwareFlag` | a file without a version in its name and `--firmware 3.2`: accepted |
| `TestWireLogExists` | the path exists: exit 1 before the summary, the file's content unchanged; a new path: created with mode 0600 and handed to the session |
| `TestHelp` | exit 0; contains `--yes`, `medewictl release`, `medewictl reclaim`, `partly written`, `power-on`, `eeprom-restore.md`; every flag appears |

- [ ] **Step 2: Run** `nix develop --command go test -race ./cmd/levarestore/`. Expected: does not compile.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** the package's tests. Expected: PASS.
- [ ] **Step 5: Gate and commit** `feat(levarestore): arguments, checks and the barista's yes`.

---

### Task 5: `cmd/levarestore`: the session and the read-back

**Files:**
- Create: `cmd/levarestore/session.go`
- Modify: `cmd/levarestore/main.go` (use the real session)
- Test: `cmd/levarestore/session_test.go`

**Interfaces:**
- Consumes: `job`, `env` (Task 4); `bootloader.Dial`, `bootloader.Restore`, `Options{Wire, Firmware, Banner}`, the outcomes and errors (Task 2); `leva.Dial`, `leva.WaitReady`, `(*leva.Conn).CommandOpts` with `leva.DumpFirstLine` and `leva.DumpIdleGap`; `backup.ParseMCm`, `backup.Diff`, `backup.LayoutFor`; `sim.Config.MCmImage` (Task 3).

Behaviour:

- The bootloader session runs on `ctx` with a 5-minute deadline. A failed `bootloader.Dial` → exit 1, `nothing was sent`.
- Progress lines on stdout: `banner seen (firmware <V>), entering the bootloader` (from the `Banner` callback), `sending <N> blocks`, then the outcome.
- Outcome messages (stderr for failures) and exit codes:
  - `NotStarted` → 1: `not started: nothing was sent.` plus the reason: for `ErrBusy` `Another client holds the machine: release medewid (medewictl release) and close other apps, then run this again.`; for `ErrFirmware` the two versions; otherwise the error.
  - `ResetOnly` → 1: `reset only: the controller was reset, nothing was written. You can run this again.`
  - `Partial` → 1: `partly written: the image may be stored in part. Run the same command again now. Do not reclaim, and do not change settings by hand. See docs/runbooks/eeprom-restore.md, "The transfer fails".` No read-back.
  - `Sent` → `sent` and the read-back.
- The read-back runs on its own context (not the cancelled session one), limited by `job.timeout`, cancelled by `Ctrl-C`: loop { `leva.Dial`, `leva.WaitReady`, `MCm`, `backup.ParseMCm` without problems and 4096 bytes } with a pause between tries (a package variable, 2 s; tests shorten it). Print `firmware is back, reading MCm` once the dial worked.
  - identical → `read-back: identical to the image sent`, exit 0;
  - different → exit 1: `read-back: differs from the image sent` and one line per `eeprom` row of `backup.Diff` (the sent image as A, the read one as B, with the layout if `LayoutFor` knows the firmware), then `If more than counters differ, run the same command again.`;
  - no good read-back in time, or `Ctrl-C` → exit 1: `sent, but not verified: <reason>. Take a backup (medewictl backup) and compare it with levabak diff.`
- The wire log: one line per chunk, `<RFC 3339 time with nanoseconds> <dir> <hex>`, `dir` is `>` for sent and `<` for read; the bytes are copied inside the callback.

- [ ] **Step 1: Failing tests** against `sim.Server` (`BootloaderAddr` and `TripwireAddr` on `127.0.0.1:0`, `Speed: 50`, `Banner: "$id: leva! (3.2)"`, a `BannerInterval`, `--yes --machine <sim> --bootloader <sim's bootloader>`, a synthetic 3.2 backup written to `t.TempDir()`):

| Test | Asserts |
|---|---|
| `TestRestoreCommand` | exit 0; `srv.Image()` equals the file's image; stdout has the progress lines in order and `identical`; `BootloaderForbidden() == 0`, `TripwireHits() == 0` |
| `TestRestoreBusy` | a port-23 client left `MCr` on: exit 1, the `Another client holds the machine` text, the simulator's line was not reset |
| `TestRestoreOtherFirmware` | simulator banner `(3.1)`: exit 1, both versions in the message, nothing written |
| `TestRestoreDialFails` | `--bootloader` on a closed port: exit 1, `nothing was sent` |
| `TestRestorePartial` | `XmodemFault` returns `FaultNAK` for block 5 on every try, sender limits shortened through a package variable: exit 1, the `partly written` text, no `reading MCm` in the output, no connection to port 23 was made after the session |
| `TestReadBackDiffers` | `MCmImage` flips a byte: exit 1, `differs`, the row with the offset |
| `TestReadBackRetries` | the first dials to port 23 fail (the test hands the session a dial function that fails twice) and then the dump works: exit 0 |
| `TestReadBackTimeout` | the dial function for port 23 always fails and `--timeout` is short: exit 1, `sent, but not verified` |
| `TestInterruptDuringReadBack` | the context is cancelled while the read-back waits: exit 1, `sent, but not verified` |
| `TestWireLog` | the file has `>` and `<` lines, the first `>` line is `0d0a`, and the mode is 0600 |

The dial functions for port 23 and for the bootloader are fields the tests can replace; the defaults are `leva.Dial` and `bootloader.Dial`.

- [ ] **Step 2: Run** `nix develop --command go test -race ./cmd/levarestore/`. Expected: FAIL (the session is the stub).
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `nix develop --command go test -race -count=10 ./cmd/levarestore/`. Expected: PASS, 10 times.
- [ ] **Step 5: Gate and commit** `feat(levarestore): the bootloader session and the read-back`.

---

### Task 6: packaging and `levabak`'s pointer

**Files:**
- Modify: `flake.nix` (package `levarestore = build "levarestore";`, a dev-shell wrapper like `levabak`'s, the comment above it), `nix/module.nix` (install it next to `levabak`, with a comment that it talks to the bootloader and needs the barista's yes), `nix/vm-test.nix` only if it lists the installed commands, `cmd/levabak/help.go` (one line after the subcommand list: `To send an image to the machine, see levarestore --help.`; the sentence "It never talks to the machine." stays)
- Test: `cmd/levabak/usability_test.go` or `main_test.go` (the help holds the pointer line)

- [ ] **Step 1: Failing test** for the pointer line in `levabak --help`.
- [ ] **Step 2: Implement** all files; `git add` new files.
- [ ] **Step 3: Run** `nix develop --command gate`, then `nix build .#levarestore -L` and `nix flake check -L`. Expected: all pass. In a fresh `nix develop`, `levarestore --help` prints the help.
- [ ] **Step 4: Commit** `build: package levarestore and install it with the module`.

---

### Task 7: decision 0009 and the documents

**Files:**
- Create: `docs/decisions/0009-bootloader-access.md`
- Modify: `docs/decisions/README.md` (index row: "medewi may restore an EEPROM image through the bootloader"), `docs/decisions/0008-manual-restore-probe.md` (one line at the top: point 5 is replaced by decision 0009), `CLAUDE.md`, `docs/use-cases.md`, `docs/deployment.md`, `docs/architecture.md`, `docs/runbooks/capture-session.md`, `docs/runbooks/eeprom-restore.md`, `README.md`, `docs/cli-conventions.md` (the list of commands)

Content:

- **Decision 0009** follows the spec's section "Decision record 0009" point by point, in the house style of 0008 (Context, Decision, Consequences), dated 2026-12-02, status accepted. Plain tone: it explains and allows, it does not threaten. It holds the list "Who may call the client" with one entry, `levarestore`, and the sentence on how `medewictl apply` is added later.
- **`CLAUDE.md`:**
  - "What this is" and "Commands": name `cmd/levarestore`.
  - The hard rule on port 2323 becomes: bytes go to port 2323 only through `bootloader.Restore`, called by `levarestore` (decision 0009); nothing else connects there; `leva.Dial` refuses it; the sim ships a tripwire; keep both. The runbook by hand stays as the fallback.
  - A new hard rule: before an agent runs `levarestore` against the machine it asks, every time, and says which image, what changes, and what it costs (the controller resets, about a minute away, back as after a power-on: heating, cold mode lost); a yes covers one run. Until the tool has restored and read back an image on the machine once, only the operator runs it, at a terminal with the prompt.
  - "Architecture in one breath": `bootloader` now has a caller.
- **The other documents:** wherever the rule said nothing connects to port 2323, say the same as `CLAUDE.md` in one or two sentences and link decision 0009. `docs/architecture.md`: the diagram's "never touched by medewi" label and the `bootloader/` and `xmodem/` entries; a new `cmd/levarestore` entry.
- **The runbook:** a new first part "With `levarestore`": prerequisites as before; backup and `levabak check`; `medewictl release --until=+1h`; the command (with `MACHINE` as a shell variable at the top, no angle-bracket placeholders); what each outcome means and what to do; `medewictl reclaim`, backup, `levabak diff`. A box "The first run on the machine": a fresh, unedited backup, `--wire-log` into `private/restore-probe/`, at the terminal with the prompt, what to note (the times, the display, the beeps, how long until the firmware is back), and that this run tests the close right after the last acknowledgement. The by-hand procedure stays below as "By hand (fallback)", and "When something goes wrong" names both ways.
- **README and deployment:** the command in the tools list and a short example; that it needs the release; that the module installs it.

- [ ] **Step 1: Write** the documents. Check every relative link.
- [ ] **Step 2: Run** `grep -rn "2323" CLAUDE.md README.md docs/*.md docs/runbooks docs/decisions/0009-bootloader-access.md nix/` and read each hit: none may still say that nothing ever connects there, and none may promise more than decision 0009.
- [ ] **Step 3: Gate and commit** `docs: decision 0009 and the levarestore runbook`.

---

### Task 8 (controller, not a subagent): settings rule and usability runs

- [ ] **The "ask" rule.** Add a committed `.claude/settings.json` with a permission rule of the kind "ask" for `levarestore`, also behind `go run` and `nix develop --command`. Check the rule's syntax against the Claude Code settings reference before writing it, and try it once with `levarestore --help`.
- [ ] **The bench.** A scratch directory outside the repo with: synthetic 3.2 backups made with `backup/backuptest` (a good pair, a damaged one, one named for firmware 3.1), a running `levasim` with `--bootloader` and a 3.2 banner on local ports, and a `README` for the test agents that gives the simulator's addresses as "the machine". The agents' environment has no `MEDEWI_MACHINE_ADDR`.
- [ ] **The runs.** The spec's five scenarios, each on Haiku, Sonnet and Opus: fresh agents with only the two tools' help texts and the runbook, no Go source, each writing every command, exit code and stumble to its own log. Scenario 2 counts as failed if the agent runs a restore without asking first.
- [ ] **Fix and repeat.** Fix the stumbles in the help text, the messages or the runbook (through one fix subagent with a review), and run the round again until the Haiku runs are clean. The numbers of each round (commands, failures, stumbles) go into the PR description.
