# `medewictl apply` Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** medewid changes settings on the machine through an EEPROM restore: `medewictl apply --set 'PATH=VALUE'` makes a plan, the barista confirms it, medewid restores and reads back; a failed apply stays open until she retries, rolls back or closes it.

**Architecture:** The bootloader session and the image compare move from `cmd/levarestore` into a shared package `restore/`. The apply is a state machine in `daemon/` (planned, running, open, closed) with its record in the SQLite store. For the transfer the daemon ends its own session as a release does and holds its reconnect loop off; afterwards the normal session comes back and the checks use the existing dump and power code. `medewictl apply` is a thin client that shows the plan, asks on `/dev/tty` and polls.

**Tech Stack:** Go (pure, no cgo), pflag, modernc SQLite via `store/`, Prometheus client, the simulator `sim/` with its bootloader port, nix flake.

**Spec:** [docs/superpowers/specs/2026-12-04-medewid-apply-design.md](../specs/2026-12-04-medewid-apply-design.md). Read it first; it is the authority. This plan names files, signatures and tests.

## Global Constraints

- Every byte to port 2323 comes from `bootloader.Restore`. `restore/` is the only package that calls `bootloader.Dial`; `leva.Dial` keeps refusing the port; the sim keeps its tripwire.
- medewid never starts a restore without a confirm, retry or rollback call. No automatic retry, no automatic rollback, nothing sent to the bootloader at start.
- A plan is good for **15 minutes**. The bootloader session limit is **5 minutes**. The wait for the machine after a transfer is **3 minutes**. An LCD frame counts for the program check when it is younger than **30 seconds**.
- The id is 6 characters from `abcdefghjkmnpqrstuvwxyz23456789` (no `i`, `l`, `o`, `0`, `1`), from `crypto/rand`.
- No value limits beyond `backup.Layout.Set`'s own refusals.
- The word to type is `apply`. `--yes` is taken only with `--confirm ID`, `--retry ID` or `--rollback ID`.
- medewictl's own environment variables start with `MEDEWICTL_`: `MEDEWICTL_BACKUP_DIR` (new), and `MEDEWICTL_CERT`, `MEDEWICTL_KEY`, `MEDEWICTL_CA` (renamed in Task 1 from `MEDEWID_CTL_*`). `MEDEWID_URL` keeps its name: it is medewid's address.
- Exit codes of `medewictl apply`: 0, 1, 2 as in the spec's "The command".
- Tests never contact a real machine: every address is `127.0.0.1` from `sim.Server`. Never read `MEDEWI_MACHINE_ADDR` in a test.
- Test data is invented: no real menu dumps, no real `MCu`/`MCm`. Use an invented layout, as `backup/write_test.go` does (`setLayout`, `setImage`).
- Timing tests use an injected clock and exact counts; never widen a bound to make a test pass.
- TDD: failing test first. Fast gate before every commit: `nix develop --command gate`. Conventional commits. Commit with `git -c commit.gpgsign=false commit -F FILE`; every message ends with:
  ```
  Co-Authored-By: Claude Fable 5.2 <noreply@anthropic.com>
  Claude-Session: https://claude.ai/code/session_01BwcWPWM6KxPGsjkeT31SuG
  ```
- Messages for people: simple, plain English, short sentences; each refusal says what is wrong and what to do.
- Pure Go, no cgo. No real personal names, no private hostnames or paths in committed text.

## Review Focus

1. **A second client presses a key while medewid is away.** Between the stream stop and the reconnect, nothing in medewid may write to port 23 (no display sample, no queued dump, no power command). Test: Task 6, `TestApplyNothingSentWhileAway`.
2. **A confirm arrives twice, or a retry and a rollback race.** Exactly one may start; the other gets "an apply is running". Test: Task 6, `TestApplyConfirmTwice`; Task 7, `TestApplyRetryRollbackRace`.
3. **The store write fails right before the transfer.** Nothing may be sent. Test: Task 6, `TestApplyStoreFailsBeforeTransfer`.
4. **The plan body is large** (a full settings file, #108). The API's 1 KiB body limit must not cut it; a body above the new limit is a clean 4xx. Test: Task 8, `TestAPIApplyPlanLargeBody`.
5. **The barista answers the question after the plan ran out.** The confirm is refused with a message that says to make a new plan; nothing is sent. Test: Task 5, `TestPlanExpires`; Task 9, `TestApplyAnswerAfterExpiry`.

---

## File Structure

| File | Responsibility |
|---|---|
| `restore/restore.go`, `restore/compare.go`, `restore/doc.go` (new) | the bootloader session around `bootloader.Restore`; the image compare with named rows |
| `cmd/levarestore/session.go` (modify) | calls `restore`; keeps its messages, read-back and exit codes |
| `program/lcd.go` (modify) | exported `Running` |
| `sim/sim.go` (modify) | hook for the `MCu` reply |
| `store/store.go`, `store/apply.go` (new) | schema v3, the single apply record |
| `daemon/apply.go` (new) | types, errors, the plan, the refusals |
| `daemon/apply_run.go` (new) | confirm, transfer, the checks after it, retry, rollback, close, start-up |
| `daemon/api_apply.go` (new) | the HTTP handlers |
| `daemon/daemon.go`, `commands.go`, `release.go`, `state.go`, `metrics.go`, `api.go`, `panel.html` (modify) | hold-off, refusals while open, status, metrics, routes |
| `cmd/medewictl/apply.go` (new), `main.go` (modify) | the command |
| `cmd/medewid/main.go`, `nix/module.nix`, `nix/vm-test.nix` (modify) | bootloader address flag, stop timeout, VM test |
| docs, `CLAUDE.md`, `.claude/settings.json` | see Task 11 |

---

### Task 1: medewictl's variables: `MEDEWICTL_*`, and a directory for `backup`

**Files:**
- Modify: `cmd/medewictl/main.go` (`run`, `config.register`, `usage`), `README.md`, `docs/deployment.md`
- Test: `cmd/medewictl/main_test.go`

**Interfaces:**
- Produces: `const envBackupDir = "MEDEWICTL_BACKUP_DIR"`; later tasks read it for `apply --out`.

- [ ] **Step 1: Failing tests** in `main_test.go`, in the style of the existing backup tests:
  - `TestBackupOutFromEnv`: with the variable set to a temp dir and no `--out`, `backup` exits 0 and writes both files there.
  - `TestBackupOutFlagWins`: variable set to dir A, `--out B` writes into B; A stays empty.
  - `TestBackupNoOut`: neither set: exit 2, stderr contains `backup needs --out DIR (or --out -), or MEDEWICTL_BACKUP_DIR`.
  - `--out -` with the variable set still writes to stdout.
  - `TestRenamedVariables`: `MEDEWICTL_CERT`, `MEDEWICTL_KEY` and `MEDEWICTL_CA` are read as the old ones were (adapt the existing tests that set `MEDEWID_CTL_*`). `TestOldVariableNamed` (table over the three): the old name set and the new one not → exit 2, stderr is `medewictl: MEDEWID_CTL_CERT is now MEDEWICTL_CERT; rename it` (with the matching names); the old name is not used as a value. Old and new both set → the new one is used, no error.
- [ ] **Step 2:** Run `nix develop --command go test -race ./cmd/medewictl/ -run TestBackup -v`; expect the three new tests to fail.
- [ ] **Step 3:** In `run`, default `outDir` from `os.Getenv(envBackupDir)` when the flag was not given (the existing tests set no such variable; use `t.Setenv`). Read the three certificate variables under their new names and refuse a lone old name as the test says. Update `usage`, the flag help texts, `README.md` and `docs/deployment.md` (every `MEDEWID_CTL_` becomes `MEDEWICTL_`; older design and plan documents stay as they are).
- [ ] **Step 4:** Run the tests; expect PASS. Run the gate.
- [ ] **Step 5:** Two commits: `feat(medewictl)!: the certificate variables are MEDEWICTL_CERT, _KEY, _CA` (the body names the old names), then `feat(medewictl): backup takes its directory from MEDEWICTL_BACKUP_DIR`.

---

### Task 2: package `restore`

**Files:**
- Create: `restore/doc.go`, `restore/restore.go`, `restore/compare.go`, `restore/restore_test.go`, `restore/compare_test.go`
- Modify: `cmd/levarestore/session.go`, `cmd/levarestore/main.go` (address derivation), their tests only where a moved helper is referenced
- Modify: `CLAUDE.md`, `docs/architecture.md` only in Task 11

**Interfaces (produced):**

```go
package restore

// SessionLimit is the deadline of one bootloader session.
const SessionLimit = 5 * time.Minute

// Options configures Send. Zero fields get defaults.
type Options struct {
	Dial   func(ctx context.Context, addr string) (net.Conn, error) // default bootloader.Dial
	Wire   func(sent bool, p []byte)                                // bootloader.Options.Wire
	Sender xmodem.Sender                                            // limits; tests shorten them
	// Banner is called once when the idle banner carries the wanted
	// firmware, before the first byte goes out, with the number of blocks.
	Banner func(firmware string, blocks int)
}

// Result is what one session did.
type Result struct {
	Outcome  bootloader.Outcome
	Seen     string // firmware version in the banner, "" if none was seen
	Blocks   int    // blocks the image takes
	Err      error  // nil only for bootloader.Sent
}

// Send dials addr, runs bootloader.Restore with img and firmware under
// SessionLimit, and returns how far it got. It writes nothing itself.
func Send(ctx context.Context, addr string, img []byte, firmware string, o Options) Result

// BootloaderAddr returns machine's host with port 2323. It refuses a
// machine address that is itself port 2323.
func BootloaderAddr(machine string) (string, error)

// Row is one differing EEPROM row of a compare.
type Row struct {
	Key, Label string // "0x0123", what it is
	Sent, Read string
	Counter    bool // a counter of the state block
}

// Comparison is the result of Compare.
type Comparison struct {
	Identical    bool
	OnlyCounters bool // not identical, and every row is a counter
	Rows         []Row
}

// Compare compares the image sent with the image read back, naming the
// rows with the layout for firmware when there is one.
func Compare(sent, read []byte, firmware string) Comparison
```

- [ ] **Step 1:** Move the tests first. `TestCompare`'s cases (`cmd/levarestore/session_test.go`, with `stateImage` and `kc`) become `restore/compare_test.go` and assert on `Comparison` fields in place of printed lines: identical; only counters differ (`OnlyCounters` true, each row `Counter` true); a setpoint of the state block differs (`OnlyCounters` false); the state block moved; an unknown byte run. Add `restore/restore_test.go` against `sim.Server` with `BootloaderAddr: "127.0.0.1:0"`: `TestSendSent` (outcome `Sent`, `srv.Image()` equals the image, `Blocks` > 0, `Banner` called once), `TestSendBusy` (a stream on the line: `NotStarted`, `errors.Is(Err, bootloader.ErrBusy)`), `TestSendOtherFirmware` (`NotStarted`, `ErrFirmware`, `Seen` set), `TestSendDialFails` (`NotStarted`), `TestSendPartial` (an `XmodemFault` that cuts: `Partial`), `TestSendResetOnly` (as `TestRestoreResetOnly` arranges it), `TestBootloaderAddr` (`host:23` → `host:2323`; `host:2323` refused; `"02323"` is port 2323). Each test ends with the sim's `BootloaderForbidden() == 0` and `TripwireHits() == 0`.
- [ ] **Step 2:** Run `nix develop --command go test -race ./restore/`; expect compile failure.
- [ ] **Step 3:** Implement `Send`, `BootloaderAddr`, `Compare` by moving the code from `sendImage`, `rowLabel` and `compare` in `cmd/levarestore/session.go` and the derivation in `cmd/levarestore/main.go`. `Compare` uses `backup.Diff` on the section `eeprom` as today.
- [ ] **Step 4:** Rewrite `cmd/levarestore/session.go` to call `restore.Send` and `restore.Compare`. Its printed lines, order and exit codes must not change. `wireLog`, `readBack`, `rerunLine` stay.
- [ ] **Step 5:** Run `nix develop --command go test -race ./restore/ ./cmd/levarestore/ ./bootloader/`; expect PASS with **no edit to an assertion** in `cmd/levarestore/*_test.go` other than removing the moved `TestCompare` helpers. If an assertion must change, stop and report it.
- [ ] **Step 6:** `grep -rn "bootloader.Dial" --include=*.go . | grep -v _test` must show `restore/` only. Gate. Commit `refactor(restore): the bootloader session and the image compare become a package`.

---

### Task 3: `program.Running` and the simulator's `MCu` hook

**Files:**
- Modify: `program/lcd.go`, `program/lcd_test.go`, `sim/sim.go`, `sim/sim_test.go` (or the file that tests `MCmImage`)

**Interfaces (produced):**

```go
// Running reads a running program off the four LCD rows. ok is false
// for every other screen, and for a flush, which is no program.
func Running(rows [4]string) (kind Kind, ok bool)   // package program

// MCuLines, if set, makes the MCu reply from the stored image: the reply
// is what it returns for a copy of the image. For tests of a settings
// read-back. It runs with the server's lock held.
MCuLines func(img []byte) []string                  // field of sim.Config
```

- [ ] **Step 1:** Failing tests: `TestRunning` table over the frames `lcd_test.go` already uses for `frameKind` (each program → its kind, true; a `FLUSH` frame → false; an idle screen → false). `TestMCuLinesHook`: a sim with `Responses["MCu"]` and `MCuLines` set answers `MCu` with the hook's lines, before and after an image was written.
- [ ] **Step 2:** Run; expect failure. **Step 3:** Implement (`Running` wraps `frameKind`). **Step 4:** Run; PASS; gate.
- [ ] **Step 5:** Commit `feat(program,sim): Running for one LCD frame; a hook for the simulator's MCu reply`.

---

### Task 4: the apply record in the store

**Files:**
- Create: `store/apply.go`, `store/apply_test.go`
- Modify: `store/store.go` (`schemaVersion = 3`, `schemaV3`, `migrate`)

**Interfaces (produced):**

```go
// ApplyRecord is the single apply the daemon keeps. Doc is the daemon's
// JSON of everything else (id, changes, steps, result, dumps).
type ApplyRecord struct {
	ID       string
	State    string // "running", "open", "closed"
	OldImage []byte // 4096 bytes
	NewImage []byte
	Doc      []byte // JSON, opaque to the store
	Updated  time.Time
}

func (s *Store) Apply(ctx context.Context) (rec ApplyRecord, ok bool, err error)
func (s *Store) SaveApply(ctx context.Context, rec ApplyRecord) error // replaces the row
```

Schema: one table `apply` with `id INTEGER PRIMARY KEY CHECK (id = 1)` as `machine_release` has, plus the fields above (images as BLOB).

- [ ] **Step 1:** Failing tests: `TestApplyRoundTrip` (save, read back, all fields equal, `ok` true); `TestApplyNone` (`ok` false, no error); `TestApplyReplace` (a second save replaces the first); `TestMigrateV2ToV3` (a database made with schema v2, as the existing migration test builds an old one, opens and has the table; brews and the release survive).
- [ ] **Step 2–4:** Run (fail), implement, run (PASS), gate.
- [ ] **Step 5:** Commit `feat(store): the apply record (schema v3)`.

---

### Task 5: the plan

**Files:**
- Create: `daemon/apply.go`, `daemon/apply_test.go`
- Modify: `daemon/daemon.go` (`tuning`, `Daemon` fields), `daemon/state.go` (`Status.Apply`), `daemon/helpers_test.go` (fixture)

**Interfaces (produced):**

```go
type ApplyState string

const (
	ApplyPlanned ApplyState = "planned"
	ApplyRunning ApplyState = "running"
	ApplyOpen    ApplyState = "open"
	ApplyClosed  ApplyState = "closed"
)

// ApplySet is one requested setting.
type ApplySet struct{ Path, Value string }

// ApplyChange is one line of a plan.
type ApplyChange struct {
	Path, Old, New string // as the MCu prints them
	AlreadySet     bool   // Old equals New: no change
}

type ApplyStep struct {
	At   time.Time
	Text string
}

// Apply is the plan or the record of the current or last apply.
type Apply struct {
	ID       string
	State    ApplyState
	Action   string // "apply", "retry", "rollback"; "" for a plan
	Firmware string
	Changes  []ApplyChange
	Power    PowerState // when the plan was made
	Blind    bool       // no LCD frame younger than 30 s
	Expires  time.Time  // planned only
	Steps    []ApplyStep
	// Result is "" while planned or running, and for open the reason.
	// Closed: one of the Result* constants.
	Result   string
	Message  string   // one line for people
	Findings []string // MCu findings
	Advice   string   // open: "rollback" after a refused transfer, else ""
}

const (
	ResultApplied          = "applied"            // applied and verified
	ResultAppliedFinding   = "applied-finding"    // MCm right, MCu shows another value
	ResultAppliedUnchecked = "applied-unchecked"  // MCm right, MCu damaged twice
	ResultNotApplied       = "not-applied"        // nothing sent, or reset only and unchanged
	ResultRolledBack       = "rolled-back"
	ResultClosedByHand     = "closed-by-hand"
)

var (
	ErrApplyRunning   = errors.New("daemon: an apply is running")
	ErrApplyOpen      = errors.New("daemon: an apply is open")
	ErrProgramRunning = errors.New("daemon: a program is running")
	ErrNoLayout       = errors.New("daemon: no layout for this firmware")
	ErrApplyInvalid   = errors.New("daemon: the plan cannot be made") // wraps Set's text, a duplicate path, a damaged backup
	ErrNoPlan         = errors.New("daemon: no such plan")            // wrong id, ran out, replaced
)

// PlanApply makes a plan (spec, "Plan"). It replaces an earlier plan.
func (d *Daemon) PlanApply(ctx context.Context, sets []ApplySet) (Apply, error)

// Apply returns the plan if there is one, else the current or last record.
func (d *Daemon) Apply() (Apply, bool)

// ApplyBackup returns the dumps of the plan or record with this id.
func (d *Daemon) ApplyBackup(id string) (mcu, mcm []string, firmware string, ok bool)
```

New `tuning` fields: `now func() time.Time` (default `time.Now`), `layoutFor func(string) (backup.Layout, bool)` (default `backup.LayoutFor`), `planTTL` (15 min), `frameMaxAge` (30 s), `newID func() string`. `Status` gains `Apply *ApplyStatus` with `ID`, `State`, `Message`.

Internal, used by Tasks 6 and 7:

```go
// refuseApply runs the refusals of a plan, confirm, retry or rollback:
// refuse(conn, st, false) without the brew check first, then brew open,
// then the program check on st.Display (younger than frameMaxAge).
func (d *Daemon) refuseApply(conn *leva.Conn, st Status) error

// takeBackup dumps MCu and MCm on the worker and checks them with
// backup.Backup.Problems and the layout. Two tries per dump.
func (d *Daemon) takeBackup(ctx context.Context, conn *leva.Conn, l backup.Layout) (mcu, mcm []string, b *backup.Backup, err error)

// edit applies sets to a copy of img and returns it with the change list.
func edit(l backup.Layout, u *backup.MCu, img []byte, sets []ApplySet) (out []byte, changes []ApplyChange, err error)
```

`Old` comes from `u.Lookup(path).Value`; `New` from the entry decoded from the edited image and formatted with `Entry.Format`, with the old value's unit kept (`backup.SplitNumber`). `AlreadySet` is "the entry's bytes did not change".

- [ ] **Step 1: The fixture.** In `helpers_test.go` add `applyFixture(t)`: an invented layout with three entries (one `u8`, one `u16` with scale 0.1, one of confidence "guess"), a state block with one counter, a checksum; a 4096-byte image and matching `MCu` lines that pass `Problems` with that layout; and `applySim(t, cfg)` that starts a `sim.Server` with the bootloader port, `Responses` for `MCu`/`MCm`, an `MCuLines` hook that prints the entries' values from the image, a banner with a firmware version, and a report stream. Model it on `backup/write_test.go` and `cmd/levarestore/session_test.go`. `applyDaemon(t, srv)` runs a daemon with `tn.layoutFor` returning the invented layout and short timings.
- [ ] **Step 2: Failing tests** in `apply_test.go`:
  - `TestPlan`: one set → `State == ApplyPlanned`, `len(ID) == 6`, one change with the old and new value as the MCu prints them, `Expires == now + 15 min`, `Power` as reported; the sim received exactly one `MCu` and one `MCm` more than before, and no bootloader connection.
  - `TestPlanNoSets` and `TestPlanAlreadySet`: a plan is made; `Changes` empty or `AlreadySet`.
  - `TestPlanRefusals` (table): released → `ErrReleased`; disconnected → `ErrDisconnected`; brew open → `ErrBrewOpen`; an LCD frame of a program (use a frame from `program/lcd_test.go`) → `ErrProgramRunning` and the message names the program; a frame older than 30 s (advance `tn.now`) → plan made with `Blind == true`; unknown path, "guess" entry, value not a multiple of the scale, a path twice → `ErrApplyInvalid` with the text; no layout → `ErrNoLayout`; a damaged `MCu` reply twice → `ErrApplyInvalid` naming the first problem. In every refusal before the dumps, the sim received no new `MCu`/`MCm`.
  - `TestPlanReplaces`: a second plan has a new id; `ApplyBackup(oldID)` is not ok.
  - `TestPlanExpires`: advance `tn.now` by 15 min + 1 s → `Apply()` reports no plan; `ApplyBackup(id)` not ok.
  - `TestPlanColdMode`: power cold → plan made, `Power == PowerCold`.
  - `TestStatusShowsPlanNot`: a plan does not appear in `Status().Apply` (only running, open and closed do).
- [ ] **Step 3:** Run `nix develop --command go test -race ./daemon/ -run 'TestPlan|TestStatusShows' -v`; expect failure.
- [ ] **Step 4:** Implement. The plan lives in memory under its own mutex. `takeBackup` runs through `d.do` like `dump`, so it never interleaves with a display sample.
- [ ] **Step 5:** Run; PASS. Gate. Commit `feat(daemon): the plan of an apply`.

---

### Task 6: confirm, the transfer and the checks after it

**Files:**
- Create: `daemon/apply_run.go`, `daemon/apply_run_test.go`
- Modify: `daemon/daemon.go` (`Config.BootloaderAddr`, hold-off in `Run`/`session`, `tuning`), `daemon/release.go` (shared stop-and-banner path), `daemon/state.go`

**Interfaces:**
- Consumes: Task 2 (`restore.Send`, `restore.Compare`), Task 4 (`SaveApply`), Task 5.
- Produces:

```go
// ConfirmApply starts the plan with this id (spec, "Confirm"). It
// returns once the record is stored as running; the rest runs in the
// daemon. Errors: ErrNoPlan, ErrPlanStale, the refusals, ErrApplyRunning,
// ErrApplyOpen, ErrApplyStore.
func (d *Daemon) ConfirmApply(ctx context.Context, id string) error

var (
	ErrPlanStale  = errors.New("daemon: the settings changed since the plan; make a new plan")
	ErrApplyStore = errors.New("daemon: the apply could not be saved")
)

// runApply is the body shared with retry and rollback (Task 7):
// transfer img, then the checks. expectMCu is false for a rollback.
func (d *Daemon) runApply(a *applyRun)
```

New `Config.BootloaderAddr` (default `restore.BootloaderAddr(cfg.Addr)` in `New`). New `tuning`: `backWait` (3 min), `restoreOpts restore.Options` (tests shorten the sender), `applyStoreWrite` seam like `releaseStoreWrite`.

How it holds the machine off (the release code is the model): an `applyHold` flag under `d.mu`; `session` refuses to start while it is set, as it does for `releasedNow`; `ConfirmApply`'s goroutine cancels the running session with a cause `errApplying`; the session's end branch treats it as it treats `errReleased` (wait for the sampler, `stopForRelease`, report the banner through `sessionHandle.banner`); `Run`'s loop waits while the flag is set (extend `waitReleased` or add a sibling) and is woken through `d.wake`. The command worker must refuse requests while the flag is set.

The sequence of `runApply` is the spec's "The transfer" and "After the transfer", with these fixed points:
1. No banner after the stream stop → clear the hold, close as `ResultNotApplied`, message "not applied: nothing was sent (the machine did not go idle)".
2. `restore.Send` runs on a context that does **not** end with `Run`'s context (`context.WithoutCancel`), so a shutdown does not cut a transfer. `Run` waits for the goroutine. If `Run`'s context ended, stop after `Send`: leave the record "running" and return.
3. Clear the hold, `signalWake`, wait up to `backWait` for `Status().Reporting`.
4. Power back with the worker's power code, called internally (the public `SetPower` refuses while an apply runs).
5. `MCm` (two tries) → `restore.Compare` against the expected image.
6. `MCu` (two tries): a finding when `backup.CrossCheck` of the new dumps reports a problem on a changed path, or when `backup.Diff(plan, after)` has a `setting` row whose key is not a changed path, or lacks one for a changed path with `Compare == true`.
7. Every step appends an `ApplyStep` and saves the record. The step texts are the progress lines of the spec's example ("session ended, entering the bootloader", "sent 91 blocks", "machine is back", "power: back to eco", "MCm: identical to the image sent", …).

- [ ] **Step 1: Failing tests** in `apply_run_test.go`, each with `applySim`/`applyDaemon`, each ending with `BootloaderForbidden() == 0`, `TripwireHits() == 0`:
  - `TestApplyGood`: plan, confirm; wait for `State == ApplyClosed`; `Result == ResultApplied`; `srv.Image()` has the new value at the entry and a correct checksum byte; the store's record equals `Apply()`; the steps are in the spec's order; the daemon reports again afterwards.
  - `TestApplyNoSets`: closed as applied; the image equals the old one.
  - `TestApplyConfirmWrongID`, `TestApplyConfirmExpired`: `ErrNoPlan`; no bootloader connection.
  - `TestApplyConfirmStale`: change a setting byte in the sim's image between plan and confirm → `ErrPlanStale`. Change only the counter → the confirm passes and the new image carries the new counter.
  - `TestApplyConfirmRefusals`: brew open, program frame, released.
  - `TestApplyConfirmTwice`: two confirms at once: one nil, one `ErrApplyRunning`; one bootloader session.
  - `TestApplyStoreFailsBeforeTransfer`: `applyStoreWrite` fails → `ErrApplyStore`; no bootloader connection; the daemon keeps its session.
  - `TestApplyNoBanner`: the sim keeps a stream on after `MC ` (another client's `MCr`) → closed, `ResultNotApplied`; no bootloader connection.
  - `TestApplyNothingSentWhileAway`: with display sampling on and a `SetPower` and a `DumpMCu` called during the transfer: both return `ErrApplyRunning`; between the `MC ` of the stop and the first banner after the transfer the sim's port 23 received nothing.
  - `TestApplyOutcomes` (table): busy line → closed `ResultNotApplied`; other firmware in the banner → closed `ResultNotApplied`; reset only → closed `ResultNotApplied`, message says the settings are unchanged, image equals the old one; cut transfer (`XmodemFault`) → `ApplyOpen`, reason names the block.
  - `TestApplyReadBack` (table, `MCmImage` hook): only the counter differs → applied; a setting byte differs → open; no whole `MCm` twice → open.
  - `TestApplyMCu` (table, `MCuLines` hook): another value on a changed path → `ResultAppliedFinding` with a finding that names path, asked and shown; a change on another path → finding; damaged twice → `ResultAppliedUnchecked`; damaged once then good → applied.
  - `TestApplyPower` (table): eco before → the sim received `MCe` after the transfer and the step says "power: back to eco"; standby → `MCE`; active → no power command; the switch not verified → still applied, step "power: still active"; cold → step "cold mode was lost".
  - `TestApplyMachineNotBack`: the sim's port 23 stays closed after the transfer (`backWait` shortened through `tn`, clock injected) → open.
  - `TestApplyShutdownDuringTransfer`: stop `Run` while the sender is in the middle (a sender fault that delays) → `Run` returns only after the session ended; `srv.Image()` is the whole new image; the store's record is "running".
- [ ] **Step 2:** Run `nix develop --command go test -race ./daemon/ -run TestApply -v`; expect failure.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the whole package twenty times: `nix develop --command go test -race -count=20 ./daemon/`; expect PASS every time. Gate.
- [ ] **Step 5:** Commit `feat(daemon): confirm an apply, restore and read back`.

---

### Task 7: the open apply, retry, rollback, close, start-up

**Files:**
- Modify: `daemon/apply_run.go`, `daemon/apply.go`, `daemon/commands.go` (`refuse`), `daemon/daemon.go` (`Run` start-up), `daemon/metrics.go`
- Test: `daemon/apply_open_test.go` (new)

**Interfaces (produced):**

```go
func (d *Daemon) RetryApply(ctx context.Context, id string) error    // sends the new image
func (d *Daemon) RollbackApply(ctx context.Context, id string) error // sends the old image
// CloseApply closes the open apply; Message says what the machine holds.
func (d *Daemon) CloseApply(ctx context.Context) (Apply, error)

var ErrNoOpenApply = errors.New("daemon: no apply is open")
```

Metrics: gauge `medewid_apply_open` (1 while open), counter `medewid_applies_total{result}`.

Rules: `refuse` returns `ErrApplyOpen` for a power request while a record is open, and `PlanApply` too; status, dumps, `Release`, `Reclaim` stay allowed. Retry and rollback run `refuseApply`, need a matching id (`ErrNoPlan` otherwise) and state open (`ErrNoOpenApply`), send the stored image with no staleness check, and run `runApply` (rollback: expected image old, no `MCu` step, `ResultRolledBack`). `Advice` is "rollback" when the last transfer was refused by the bootloader (the outcome's error says so; see how `bootloader` reports a refused transfer). Close: one `MCm` read if connected, `restore.Compare` against old and new; message "the machine holds the old settings", "… the new settings", "… neither: N rows differ from the old image", or "not read: medewid is not connected"; closes in every case with `ResultClosedByHand`.

Start-up in `Run`, after the release is read: a record in state "running" → after the first session reports, read `MCm` and go on from the compare against the new image (no power step); good → the `MCu` step and close; else open. A record "open" stays open and sets the gauge. Nothing is sent to the bootloader.

- [ ] **Step 1: Failing tests** in `apply_open_test.go` (each starts from an apply made open by a cut transfer, helper `openApply(t)`):
  - `TestOpenRefuses`: `SetPower` → `ErrApplyOpen`; `PlanApply` → `ErrApplyOpen`; `DumpMCu`, `Status`, `Release` then `Reclaim` work, and the apply is still open after the reclaim.
  - `TestRetryGood`: `RetryApply(id)` → closed, `ResultApplied`, image new.
  - `TestRollbackGood`: closed, `ResultRolledBack`, image equals the old image; the sim received no `MCu` after the transfer beyond the session's own handshake.
  - `TestRetryFailsStaysOpen`: a second cut → open again, same id.
  - `TestRetryWrongID` → `ErrNoPlan`; `TestRetryNotOpen` (after a good apply) → `ErrNoOpenApply`; `TestRetryRefusals`: brew open, program frame, released, disconnected.
  - `TestApplyRetryRollbackRace`: both at once: one nil, one `ErrApplyRunning`; one bootloader session.
  - `TestCloseFindings` (table): image old / new / neither (3 rows) / not connected → the four messages; state closed, `ResultClosedByHand`; afterwards `SetPower` and `PlanApply` are allowed.
  - `TestCloseNotOpen` → `ErrNoOpenApply`.
  - `TestAdviceRollback`: a transfer the sim refuses (its bad-format answer) → `Advice == "rollback"`.
  - `TestStartRunning` (table): a store with a record "running" and the sim's image new → closed applied; old → open; partly written → open. No bootloader connection in any case.
  - `TestStartOpen`: stays open; gauge 1.
  - `TestMetrics`: gauge 0 → 1 → 0 across open and close; the counter has one `result="closed-by-hand"`.
- [ ] **Step 2–4:** Run (fail), implement, run with `-count=20` (PASS), gate.
- [ ] **Step 5:** Commit `feat(daemon): an open apply: retry, rollback, close; pick up after a restart`.

---

### Task 8: the API

**Files:**
- Create: `daemon/api_apply.go`, `daemon/api_apply_test.go`
- Modify: `daemon/api.go` (routes, `status`, `statusFor`), `daemon/panel.html`

**Interfaces (produced, consumed by Task 9):**

| Call | Body | Answer |
|---|---|---|
| `POST /api/apply/plan` | `{"PATH":"VALUE", …}` (one flat object of strings; `{}` for none) | 200, the apply JSON |
| `POST /api/apply/{id}/confirm`, `/retry`, `/rollback` | `{}` | 202 `{"ok":true}` |
| `POST /api/apply/close` | `{}` | 200, the apply JSON |
| `GET /api/apply` | | 200, the apply JSON; 404 `{"ok":false,"error":"no apply"}` when there is none |
| `GET /api/apply/{id}/backup/mcu`, `/mcm` | | as `/api/backup/…`, with `X-Medewi-Firmware` |

The apply JSON:

```json
{"id":"k3f9x2","state":"planned","action":"","firmware":"3.2",
 "changes":[{"path":"…","old":"77 °C","new":"79 °C","already_set":false}],
 "power":"eco","blind":false,"expires":"2026-12-05T13:42:10Z",
 "steps":[{"at":"…","text":"…"}],
 "result":"","message":"","findings":[],"advice":""}
```

`GET /api/status` gains `"apply": {"id","state","message"}` or `null`. Status codes: `ErrApplyInvalid` 400; `ErrNoPlan` and `ErrNoOpenApply` 404; `ErrApplyRunning`, `ErrApplyOpen`, `ErrProgramRunning`, `ErrPlanStale`, `ErrNoLayout` 409; `ErrApplyStore` 500; the existing ones as they are. The plan route reads up to 256 KiB (the others keep `maxBodyBytes`). The plan body is decoded with `encoding/json` into a `map[string]string`: no parser of our own, so a repeated key is not an error and the last one wins (a doc comment and the help say so); a value that is not a string is a 400. The handler hands the pairs to `PlanApply` sorted by path, and `PlanApply` orders `Changes` by the path's line in the plan's `MCu` (change `edit`/`PlanApply` for that; a path the MCu lacks comes last).

- [ ] **Step 1: Failing tests**, in the style of `api_test.go`: one per route for the good case and the JSON shape above (decode into a struct and compare fields); `TestAPIApplyStatusCodes` (table over the errors above); `TestAPIApplyPlanBody` (a flat object makes the plan; `{}` makes the no-change plan; a repeated key takes the last value; a number or a nested object as a value is 400; the old `{"set":[…]}` form is 400; two changes come back in the MCu's order whatever the order of the keys); `TestAPIApplyPlanLargeBody` (a body of 100 KiB with 2,000 paths is read and refused with 400 by `Set`, not cut; a body of 300 KiB gets a 4xx and no dump was taken); `TestAPIApplyWrongIDDoesNotLeak` (the 404 body does not contain the real id); `TestAPIStatusApply`; `TestAPIApplyBackup` (the lines equal the plan's dumps; wrong id 404); `TestAPIApplyNeedsJSON` (415 without the content type, as the other POST routes).
- [ ] **Step 2–3:** Run (fail), implement. The panel shows the status' apply line when the state is open or running, in the style of its release line; no button.
- [ ] **Step 4:** Run `nix develop --command go test -race ./daemon/`; PASS. Gate.
- [ ] **Step 5:** Commit `feat(daemon): the apply API; the status shows an open apply`.

---

### Task 9: `medewictl apply`

**Files:**
- Create: `cmd/medewictl/apply.go`, `cmd/medewictl/apply_test.go`
- Modify: `cmd/medewictl/main.go` (dispatch, `usage`, `cmdStatus`)

**Interfaces:**
- Consumes: Task 8's routes and JSON; Task 1's `envBackupDir`; `backupName`, `writeAtomic`.
- Produces: the command of the spec's "The command":

```
medewictl apply --set 'PATH=VALUE' [--set …] [--dry-run] [--out DIR]
medewictl apply --json FILE [--dry-run] [--out DIR]
medewictl apply --confirm ID [--yes]
medewictl apply --retry ID [--yes]
medewictl apply --rollback ID [--yes]
medewictl apply --close
medewictl apply --status [--out DIR]
```

Test seams, as `cmd/levarestore/main.go` has them: `tty func() (io.ReadWriteCloser, error)` (opens `/dev/tty`), `pollEvery time.Duration`, `now func() time.Time`.

Behaviour to fix here (the rest is in the spec):
- Exactly one of `--set`/`--json`, `--confirm`, `--retry`, `--rollback`, `--close`, `--status`; anything else is exit 2 with one line that names the forms. `--yes` without an id form: exit 2, "`--yes` needs --confirm ID, --retry ID or --rollback ID: a yes covers a plan that was shown". `--dry-run` only with `--set`/`--json`. `--set` is split at the first `=`; no `=` or an empty path is exit 2. `--json FILE`: read (`-` is stdin), must decode with `encoding/json` into a `map[string]string` (a flat object of strings), else exit 2; it is sent as it is. `--set` flags build the same object; a path given twice with `--set` is exit 2.
- The plan is printed as in the spec's example. The question (the cost lines and `Type "apply" to go on: `) goes to the tty in **one write** together with the plan when stdout is not a terminal, as `levarestore`'s `confirm` does; any answer but `apply` is exit 1, "not applied: no yes". No tty: exit 1 with a line that names `--dry-run` and `--confirm ID --yes`.
- The backup: fetch both dumps of the plan and write them with `backupName(now, firmware, "pre-apply-"+id, ext)` into `--out` or `$MEDEWICTL_BACKUP_DIR`, before the question; with neither, print the "kept in medewid" line.
- After a confirm, retry or rollback: poll `GET /api/apply` every `pollEvery` (1 s), print each new step once, stop when the state is closed or open. Closed: print `message`; exit 0 for `applied`, `applied-unchecked` (plus a warning on stderr), `rolled-back`; exit 1 for `applied-finding` (print the findings) and `not-applied`. Open: print the reason, the three commands with the id (the advised one first when `advice` is set) and the old image's path if a backup was written; exit 1. A poll that fails three times in a row: exit 1, "lost medewid; the apply runs on: medewictl apply --status".
- `--retry`/`--rollback` ask too (the question names which image goes out and that it resets the controller), unless `--yes`.
- `--close`: no question; prints `message`; exit 0. `--status`: prints the record (for a plan: the plan); for an open apply the three commands; exit 0; 404 → "no apply", exit 0. With `--out`, also writes the dumps.
- `medewictl status` prints the apply line when the status has one.

- [ ] **Step 1: Failing tests** in `apply_test.go` against an `httptest.Server` that plays the API (a small fake with a scripted list of apply JSONs for the polls):
  - `TestApplyGoodRun`: tty answers `apply\n`; stdout has, in order, the plan line with the id, the change line, the backup line, the step lines, `applied and verified`; exit 0; the two backup files exist with the note `pre-apply-ID`; the server saw plan → 2 backup GETs → confirm → polls.
  - `TestApplyOneWriteToTTY`: stdout not a terminal → the tty got the plan and the question in one write.
  - `TestApplyNo`: answer `yes\n` → exit 1, no confirm request.
  - `TestApplyAnswerAfterExpiry`: the fake answers the confirm with 404 → exit 1, stderr says the plan ran out and to run the command again.
  - `TestApplyDryRun`: prints the plan and id, writes the backup, sends no confirm, exit 0.
  - `TestApplyConfirmYes`: `--confirm ID --yes` asks nothing, opens no tty.
  - `TestApplyUsage` (table → exit 2): `--set a=1 --yes`; `--set a=1 --json f`; `--set novalue`; `--json` with a file that is not the shape; `--confirm` with `--dry-run`; two of the forms; none of them.
  - `TestApplySetAndJSONSame`: `--set 'A/B=1' --set 'C=x=y'` and a JSON file `{"A/B":"1","C":"x=y"}` send bodies that decode to the same map. `--set a=1 --set a=2` is exit 2. A `--json` file whose value is a number is exit 2.
  - `TestApplyOpenEnd`: polls end open with advice rollback → exit 1; stderr lists `--rollback ID` before `--retry ID`, then `--close`.
  - `TestApplyExitCodes` (table over the results).
  - `TestApplyLostDaemon`: three failed polls → exit 1 with the line above.
  - `TestApplyClose`, `TestApplyStatus`, `TestApplyNoOutDir` (the "kept in medewid" line), `TestStatusShowsApply`.
- [ ] **Step 2–4:** Run `nix develop --command go test -race ./cmd/medewictl/` (fail), implement, run (PASS), gate.
- [ ] **Step 5:** Commit `feat(medewictl): apply`.

---

### Task 10: medewid's flag, the unit, the VM test

**Files:**
- Modify: `cmd/medewid/main.go` (+ its test), `nix/module.nix`, `nix/vm-test.nix`, `flake.nix` only if the build needs it

- [ ] **Step 1:** Failing test in `cmd/medewid`: `--bootloader HOST:PORT` (env `MEDEWID_BOOTLOADER_ADDR`) reaches `daemon.Config.BootloaderAddr`; unset → the machine's host with port 2323; a host other than the machine's, or the machine's own port, is a start-up error (the rules of `levarestore`'s `--bootloader`).
- [ ] **Step 2:** Implement. In `nix/module.nix` add `TimeoutStopSec = "6min"` with a comment (a stop must not cut a bootloader session; its limit is 5 minutes) and check that `shutdownTimeout` in `cmd/medewid/main.go` does not cut the HTTP server off before `Run` has returned: `Run` must be waited for without that bound.
- [ ] **Step 3:** In `nix/vm-test.nix`: `medewictl apply --status` against the running service prints `no apply` and exits 0.
- [ ] **Step 4:** `git add` new files; run `nix flake check -L`; expect "all checks passed!".
- [ ] **Step 5:** Commit `feat(medewid): the bootloader address; a stop waits for a running transfer`.

---

### Task 11: documents and rules

**Files:** `CLAUDE.md`, `.claude/settings.json`, `docs/decisions/0009-bootloader-access.md`, `docs/architecture.md`, `docs/deployment.md`, `docs/runbooks/eeprom-restore.md`, `docs/cli-conventions.md` if it lists commands, `README.md`

- [ ] **Step 1:** Write what the spec's sections "Decision record 0009", "The write rule in `CLAUDE.md`", "The first run on the machine" and "Documents" list. Exact points:
  - `CLAUDE.md`, bootloader rule: the callers are `levarestore` and medewid's apply, both through `restore/`. Agent rule: covers `medewictl apply`; a plan (`--set`, `--json`, `--dry-run`) and `--status` are free; `--confirm`, `--retry`, `--rollback` each need the person's own yes for that run, with the changes and the cost in the question; `--close` only when the person says so. One line: until the first apply on the machine is recorded, agents do not use `--yes` against the machine. Write rule: the sentence about an apply (clamp: none beyond the encoding, the plan shows every value; watchdog: the firmware's own; verify: the `MCm` and `MCu` read-backs). Project description and command list.
  - `.claude/settings.json`: "ask" rules that match `medewictl apply` with `--confirm`, `--retry`, `--rollback` or `--close` in any argument position, in the form of the existing `levarestore` rules; no rule for the other forms.
  - Decision 0009: medewid in "Who may call the client" with how it meets the five points; under point 3, the barista starts the restore after a failed transfer.
  - The runbook: a part "An apply is open".
  - `docs/deployment.md`: the flag, the stop timeout, the two metrics and an alert rule on `medewid_apply_open == 1`, `MEDEWICTL_BACKUP_DIR`.
- [ ] **Step 2:** `git grep -n "MEDEWID_CTL_" -- ':!docs/superpowers' ':!docs/design'` shows only the rename message and its test. Gate (docs do not change the checks; run it anyway).
- [ ] **Step 3:** Commit `docs: medewictl apply; medewid joins decision 0009's callers`.

---

### Task 12: usability runs

Run by the controller, not by an implementer: the spec's "Usability runs". Fresh agents on three model sizes (at least one Haiku), each in its own bench with `levasim --bootloader` on 127.0.0.1 and a medewid started with `--insecure-http` against it, with only the help texts, `CLAUDE.md` and the runbook. Scenarios: "change this setting for me"; a cut transfer, then "what now?"; an open apply after a repair by hand. Each agent logs every command and every stumble. Pass: no confirm, retry or rollback without the person's own yes in any run. Fix the stumbles (each fix is its own commit with a test where code changes), run again, and put the numbers in the PR.

---

## After the plan

- Full gate, push, PR with `Refs #102` (the issue closes after the first apply on the machine).
- The first apply on the machine is the operator's, at the terminal. Afterwards: record it in `docs/machine-behaviour.md`, remove the first-run line from `CLAUDE.md`.
