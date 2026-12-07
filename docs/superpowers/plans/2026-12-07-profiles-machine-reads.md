# Profiles and machine reads (slice 2) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** medewid decodes the machine's four profile slots and eleven doses from an `MCm` image, keeps what it read as history, holds every profile it has seen in a library, and a recipe version names its profile.

**Architecture:** `backup/` gets a typed decode of one image (`Layout.Machine`), which refuses an image whose reserved profile bytes differ from the known values. `store/` moves to schema version 2 (an in-place step from 1) with profiles, machine reads and a profile column on recipe versions. The daemon makes a machine read on request, after an apply's read-back and when a client fetches the `MCm` backup, and marks the last read stale from the report stream. `medewictl` gets `machine` and `profile`, and `recipe` gets `--profile`.

**Tech Stack:** Go, `modernc.org/sqlite` (pure Go), `net/http`, `spf13/pflag`.

**Spec:** [docs/superpowers/specs/2026-12-06-recipe-data-model-design.md](../specs/2026-12-06-recipe-data-model-design.md), sections "Profile", "Machine read", "Recipe and recipe version", and slice 2 of "Slices". Linking shots, default and next, the export and the panel are later slices; do not build them.

## The mapping session (done 2026-12-07)

One entry of slot 4 was changed per step at the menu, with a backup after each. Offsets are within a slot (a slot is 0x6B bytes; slot 1 starts at 0x04FF).

| In slot | Entry | Type | Evidence |
|---|---|---|---|
| 0x59 | `Resize PI` | u8, 0.1 bar | - → 1.5 → - (`0f`) |
| 0x5B | `Resize S` | u8, 0.1 bar | - → 2.5 → - (`19`) |
| 0x60 | `End` | u8: 0 STOP, 1 SUSTAIN, 2 FULL POWER | all three set |
| 0x62 | `Track` (ml/s) | u8, 0.1 ml/s | - → 3.5 → - (`23`) |
| 0x64 | `Track` (s) | u8, 0.1 s | - → 4.5 → - (`2d`) |
| 0x66 | `Cue` | u8, s | - → 23 → - (`17`) |
| 0x69 | `PID 2` | u16, 0.1° | - → 120.0 → - (`b0 04`) |

Reserved: no step moved them, and they hold the same value in every slot of every backup, the never-used slot included.

| In slot | Value |
|---|---|
| 0x09–0x0C | `01 00 b4 00` |
| 0x31–0x34 | `01 00 00 00` |
| 0x5A, 0x5C, 0x5F, 0x61, 0x63, 0x65 | `00` |

The six single bytes may be the high bytes of 16-bit fields; no value above 25.5 was set, so this is not known. They are reserved zero: a read that finds another value is refused.

A second session the same day mapped the entries one level up, under `Profiles`. They hold for the whole machine, not for a slot (offsets in the image):

| Offset | Entry | Type | Evidence |
|---|---|---|---|
| 0x04F6 | `Flood` → `Pressure` | u8, 0.1 bar; 0 is `-`; the menu allows `-` and 0.1–1.0 | 0.7 → 0.9 → 0.7 |
| 0x04F8 | `Flood` → `PumpPwr` | u8, phase angle in degrees; 0 is `-`. The MCu shows the flow of that angle instead | - → 16° → - |
| 0x04FA | `Execute PI` | u8: 0 off, 1 on | on → off → on |
| 0x04FB | `Execute shot` | u8: 0 off, 1 on | on → off → on |
| 0x04FC | `Drop ends PI` | u8: 0 off, 1 on | off → on → off |
| 0x04FD | `Limit` | u8, 0.1 g; the menu allows 0.2–1.0 | 0.2 → 0.5 → 0.2 |

## Global Constraints

- Pure Go, no cgo. TDD: the failing test first. Conventional commits.
- Before every commit: `nix develop --command gate`. Before the push: `nix flake check -L`. `git add` new files first, the flake only sees tracked files.
- Commit with `git -c commit.gpgsign=false commit`, and end every message with the two trailer lines the session gives (`Co-Authored-By:` and `Claude-Session:`).
- Work in the worktree on the branch `feat/profile-library`; one rebased, merge-free PR.
- The only machine command this slice adds a caller for is `MCm`, through the daemon's existing dump path (`dumpCmd`, `leva.DumpIdleGap`). No other bytes to the machine. The hard rules in `CLAUDE.md` do not change. No test and no agent contacts the real machine.
- **Never commit a real dump or values from one.** Every test builds its image in code (a 4096-byte slice, `backup/backuptest`). Labels in tests and docs are invented ("TEST A", "TEST B", "SOAK X"); no label, point or dose value copied from the real machine. The table of the mapping session above is the only place real evidence goes, and it holds none of the machine's own profiles.
- Nothing of an image is stored but the decoded fields: no raw slot bytes, no image, no `MCu` text.
- A stored profile is never changed in its fields or label, and never deleted. Its library name, its "made from" and its archive mark can change.
- Coffees, roasters and people in tests are invented, as in slice 1. Personas stay "barista" and "regular".
- `medewictl` follows [docs/cli-conventions.md](../../cli-conventions.md): pflag long options, exit codes 0/1/2, errors on stderr as `medewictl: message`.
- Checks on input live in the daemon (`daemon/validate.go`), not in `store/`. A 400 names the field, a 404 names the field of the unknown id, a 409 gives the reason.

## Review Focus

1. **A reserved byte with another value.** The read is refused, the message names slot, in-slot offset, the value found and the value expected, and nothing is stored: no read, no profile. A backup fetched through medewid is still delivered whole. (Tasks 2, 5)
2. **Two slots with the same content under different labels, and one profile that returns after weeks.** One library profile, found again, never a second row; each slot of the read keeps the label it showed. (Tasks 3, 4)
3. **A read equal to the one before, in an image whose counters moved.** No new read: only "last seen" moves. The state block that moved, or cannot be found, gives a read with an empty setpoint, not a refusal. (Tasks 2, 4)
4. **Labels:** right-aligned with spaces, nine zero bytes (never used), nine spaces (cleared), a byte above 0x7F. Stored trimmed as UTF-8 (the bytes are ISO 8859-1); the stream's `Selected profile` is trimmed the same way before the stale check. An empty label never matches "no profile selected". (Tasks 2, 6)
5. **Archiving a profile that is in use**, and naming an archived or unknown profile in a new recipe version. 409 with the reason; 404 naming `profile_id`. A version without a profile is a 400 from this slice on, also for `recipe set` on a recipe whose current version has none. (Tasks 7, 8)

## File Structure

| File | Responsibility |
|---|---|
| `backup/layout32.go` (modify) | the newly mapped profile entries, `End` with three values |
| `backup/machine.go` (new) | `Machine`, `Slot`, `Profile`, `Point`, `Dose`, `Layout.Machine`, `ReservedError` |
| `store/schema.go` (modify) | version 2, the step from 1 |
| `store/profile.go` (new) | the library |
| `store/machineread.go` (new) | machine reads and their history |
| `store/recipe.go` (modify) | the version's profile |
| `daemon/machineread.go` (new) | making a read, the three hooks, the stale mark |
| `daemon/api_machine.go` (new) | routes for reads |
| `daemon/api_profile.go` (new) | routes for profiles |
| `daemon/api_recipe.go` (modify) | `profile_id` |
| `cmd/medewictl/machine.go` (new) | `machine` |
| `cmd/medewictl/profile.go` (new) | `profile` |
| `cmd/medewictl/recipe.go` (modify) | `--profile`, the profile in the lines |

Each new file has a `_test.go` next to it.

---

### Task 1: The mapped entries in the layout

**Files:**
- Modify: `backup/layout32.go` (`profileEntries32`), `backup/layout_test.go`, `docs/machine-behaviour.md` (the slot table under "Pressure profiles")

**Interfaces:**
- Produces: `Layout.Entries` also holds the six machine-wide entries of the second session, confidence `confirmed`: `Profiles: flood pressure (bar)` (`Profiles/Flood/Pressure`, compared), `Profiles: flood pump power (°)` (`Profiles/Flood/PumpPwr`, not compared: the MCu shows a flow), `Profiles: execute PI (0 off, 1 on)`, `Profiles: execute shot (0 off, 1 on)`, `Profiles: drop ends PI (0 off, 1 on)` (not compared: the MCu shows `/` and `-`), `Profiles: limit (g)` (`Profiles/Limit`, compared). The test checks all six offsets and that raw `0x05` at 0x04FD decodes to 0.5.
- Produces: `Layout.Entries` holds, per slot, entries at in-slot offsets 0x59, 0x5B, 0x62, 0x64, 0x66 (new) and 0x60, 0x69 (changed). Names: `Profile N resize PI (bar)`, `Profile N resize S (bar)`, `Profile N end (0 STOP, 1 SUSTAIN, 2 FULL POWER)`, `Profile N track flow (ml/s)`, `Profile N track time (s)`, `Profile N cue (s)`, `Profile N PID 2 setpoint (°)`. MCu paths: `Profiles/Edit/N/Resize PI`, `…/Resize S`, `…/End`, `…/Track`, `…/Track`, `…/PID 2`, `…/Cue`.

- [ ] **Step 1: Failing test** `TestProfileEntriesMapped` in `backup/layout_test.go`: for slot 4 (base `0x04FF + 3*0x6B`), `LayoutFor("3.2")` has an entry at each of base+0x59, +0x5B, +0x60, +0x62, +0x64, +0x66, +0x69 with confidence `confirmed`; the entry at +0x62 decodes raw `0x23` to 3.5, at +0x66 raw `0x17` to 23, at +0x69 raw `0x04b0` to 120.0. Slot 1's entries at the same in-slot offsets exist with confidence `likely`.
- [ ] **Step 2:** Run `nix develop --command go test ./backup/ -run TestProfileEntriesMapped`; it fails.
- [ ] **Step 3:** Add the entries. The two `Track` entries share one MCu path, so `Compare` is false for both (the cross-check finds an entry by path); `Compare` is true for `Resize PI`, `Resize S`, `PID 2` and `Cue` only if `CrossCheck` passes on `backuptest.ValidMCu()`; otherwise false, with a comment that says why. Evidence strings from the mapping table above.
- [ ] **Step 4:** The test passes; `go test ./backup/ ./cmd/levabak/` passes (golden outputs of `levabak layout` change: update them).
- [ ] **Step 5:** `docs/machine-behaviour.md`: extend the slot table with the seven rows and the reserved bytes, replace "The bytes at 0x09, 0x31 and 0x59 of a slot are unknown" by the reserved table, and date the session (2026-12-07).
- [ ] **Step 6:** Commit `feat(backup): map the rest of the profile slot`.

### Task 2: Typed decode of an image

**Files:**
- Create: `backup/machine.go`, `backup/machine_test.go`
- Modify: `backup/backuptest/backuptest.go` (helpers)

**Interfaces:**
- Produces:

```go
// Point is one point of a profile. A nil field is "not set" (raw 0).
type Point struct {
	TimeS *float64 `json:"time_s"`
	Bar   *float64 `json:"bar"`
}

// Profile is the content of one slot without its label. Zero numbers
// are "not set"; the menu shows "-".
type Profile struct {
	PI           []Point  `json:"pi"`   // up to 9, without trailing unset points
	Shot         []Point  `json:"shot"` // up to 9, without trailing unset points
	PIRepeat     int      `json:"pi_repeat"`
	PIWaitS      float64  `json:"pi_wait_s"`
	ResizePIBar  float64  `json:"resize_pi_bar"`
	ResizeSBar   float64  `json:"resize_s_bar"`
	End          string   `json:"end"` // "stop", "sustain", "full power"
	TrackFlowMLS float64  `json:"track_flow_ml_s"`
	TrackS       float64  `json:"track_s"`
	CueS         int      `json:"cue_s"`
	PID1C        *float64 `json:"pid1_c"` // nil: the profile has no own setpoint
	PID2C        *float64 `json:"pid2_c"`
}

// Slot is one of the machine's profile slots. Empty: no point is set in
// either list; Profile is then the zero value.
type Slot struct {
	Label   string  // trimmed, UTF-8; "" for a never-used or cleared name
	Empty   bool
	Profile Profile
}

type Dose struct {
	Name     string  `json:"name"`
	VolumeML float64 `json:"volume_ml"`
	InG      float64 `json:"in_g"`
	OutG     float64 `json:"out_g"`
	Ratio    float64 `json:"ratio"`
}

// Shared holds the profile settings of the whole machine.
type Shared struct {
	ExecutePI    bool    `json:"execute_pi"`
	ExecuteShot  bool    `json:"execute_shot"`
	DropEndsPI   bool    `json:"drop_ends_pi"`
	LimitG       float64 `json:"limit_g"`
	FloodBar     float64 `json:"flood_bar"`      // 0: not set
	FloodPumpDeg int     `json:"flood_pump_deg"` // 0: not set
}

type Machine struct {
	Slots     [4]Slot
	Shared    Shared
	InUse     int      // 1-4; 0 when the byte reads 0
	Doses     []Dose   // eleven, in menu order
	SetpointC *float64 // PID 1; nil when the state block is not found
}

// ReservedError: a reserved byte of a slot holds another value.
type ReservedError struct {
	Slot, InSlot int // slot 1-4, offset in the slot
	Got, Want    byte
}

func (l Layout) Machine(img []byte) (Machine, error)
func (p Profile) Fields() string // canonical JSON, the identity of a profile
```

- `ReservedError.Error()`: `profile slot 2: reserved byte 0x5f reads 0x01, want 0x00; a setting medewi does not know is in use`.
- `Machine` also refuses, with a plain error that names slot and offset: an image shorter than the last dose byte; an `End` byte above 2; an in-use byte above 4; an `Execute PI`, `Execute shot` or `Drop ends PI` byte above 1 (`Profiles: execute PI reads 0x02, want 0 or 1`); a point pressure with raw 1–180 (the menu's pump-power form, not decoded: `profile slot 1: shot point 3 holds raw pressure 90, a form medewi does not decode`); a layout whose firmware is not `3.2` (`no profile layout for firmware X`).
- Decoding rules: point time = (raw−1)/10 s, pressure = (raw−181)/10 bar, raw 0 = nil; label = the 9 bytes as ISO 8859-1, zero bytes and spaces trimmed on both sides; `PID1C`/`PID2C` nil when raw 0; `SetpointC` from the state block's entry with MCu path `PID 1/Setpoint` via `l.State.Find`.
- `Fields()` is `json.Marshal` of the `Profile` (struct order is fixed); nil lists marshal as `[]`, not `null`.

- [ ] **Step 1:** In `backuptest`: `func Image32() []byte` (4096 bytes, the reserved bytes of all four slots set to their values, the state block at 0x0003 with a setpoint of 93.0°, in-use 1) and `func SetSlot32(img []byte, slot int, label string, raw map[int]byte)` (writes the right-aligned label and the given in-slot bytes).
- [ ] **Step 2: Failing tests** in `backup/machine_test.go`:
  - `TestMachineDecodesSlot`: slot 2 with label `"   TEST A"`, PI point 1 = raw time 1 / raw pressure 196, shot points 1–2, repeat 2, wait raw 44, resize PI raw 15, end 2, track raw 35 and 45, cue 23, PID 1 raw 933, PID 2 raw 1200 → label `"TEST A"`, PI `[{0.0, 1.5}]`, `PIWaitS` 4.4, `End` `"full power"`, `TrackFlowMLS` 3.5, `CueS` 23, `*PID1C` 93.3, `*PID2C` 120.0; `InUse` 1; `*SetpointC` 93.0; eleven doses with the names of `doseNames32`.
  - `TestMachineEmptySlots`: a never-used slot (zero label) and a cleared one (nine spaces) without points are `Empty` with label `""`.
  - `TestMachineReserved`: one test case per reserved offset (all fourteen), each flipping one bit; the error is a `ReservedError` (`errors.As`) with the slot, offset, got and want.
  - `TestMachineShared`: bytes 0x04F6 = 9, 0x04F8 = 16, 0x04FA = 0, 0x04FB = 1, 0x04FC = 1, 0x04FD = 5 → flood 0.9 bar, 16°, PI off, shot on, drop ends PI on, limit 0.5 g. `Image32()` sets both `Execute` bytes to 1.
  - `TestMachineRefusals`: an `Execute PI` byte of 2, end 3, in-use 5, raw pressure 90, a 100-byte image, firmware `9.9`.
  - `TestMachineNoStateBlock`: the state region all zero → no error, `SetpointC` nil.
  - `TestProfileFields`: two profiles equal in all fields give the same `Fields()`; a change of any single field (table over all twelve) gives another; an empty profile's `Fields()` contains `"pi":[]`.
  - `TestMachineLabelLatin1`: a label byte 0xB0 decodes to `°`.
- [ ] **Step 3:** They fail. Implement in `backup/machine.go`; the in-slot offsets come from constants next to `profileBase32`, shared with `profileEntries32` where they exist.
- [ ] **Step 4:** Tests pass; gate.
- [ ] **Step 5:** Commit `feat(backup): typed decode of profiles and doses from an image`.

### Task 3: Schema version 2 and the profile library in the store

**Files:**
- Modify: `store/schema.go`, `store/schema_test.go`
- Create: `store/profile.go`, `store/profile_test.go`

**Interfaces:**
- `schemaUserVersion = 2`. `Open`: a new file gets `schema` then `schemaV2`; a file at `user_version` 1 gets `schemaV2` in one transaction, then `user_version = 2`; 2 opens; any higher number is `unsupported schema version N (want 2)`. The old-schema rule becomes: a `schema_version` table and `user_version` 0.

```sql
CREATE TABLE profiles (
	id INTEGER PRIMARY KEY,
	fields TEXT NOT NULL UNIQUE,          -- backup.Profile.Fields()
	label TEXT NOT NULL,                  -- as the machine first showed it
	name TEXT NOT NULL,                   -- library name, the barista's
	made_from_id INTEGER REFERENCES profiles(id),
	origin TEXT NOT NULL,                 -- 'machine read'
	created_at TEXT NOT NULL,
	archived_at TEXT
);
CREATE TRIGGER profiles_fixed_update BEFORE UPDATE OF fields, label, origin, created_at ON profiles
	BEGIN SELECT RAISE(ABORT, 'a stored profile is never changed'); END;
CREATE TRIGGER profiles_fixed_delete BEFORE DELETE ON profiles
	BEGIN SELECT RAISE(ABORT, 'a stored profile is never deleted'); END;
CREATE TABLE machine_reads (
	id INTEGER PRIMARY KEY,
	read_at TEXT NOT NULL, last_seen_at TEXT NOT NULL,
	origin TEXT NOT NULL,                 -- 'request', 'apply', 'backup'
	firmware TEXT NOT NULL,
	in_use INTEGER NOT NULL,
	setpoint_c REAL,
	content TEXT NOT NULL                 -- JSON: slots and doses, see Task 4
);
ALTER TABLE recipe_versions ADD COLUMN profile_id INTEGER REFERENCES profiles(id);
```

- Produces:

```go
type Profile struct {
	ID         int64
	Label, Name string
	Fields     string      // canonical JSON
	MadeFromID *int64
	Origin     string
	CreatedAt  time.Time
	ArchivedAt *time.Time
}
// EnsureProfile returns the profile with these fields, storing it when it
// is new (name = label, or "unnamed" for an empty label). created reports
// which. It takes the transaction of the caller.
func ensureProfile(tx *sql.Tx, fields, label, origin string, now time.Time) (id int64, created bool, err error)
func (s *Store) Profile(id int64) (Profile, error)            // ErrNotFound
func (s *Store) Profiles(archived bool) ([]Profile, error)    // newest first; archived ones only when true
func (s *Store) UpdateProfile(id int64, name string, madeFromID *int64) error // ErrNotFound for either id
func (s *Store) SetProfileArchived(id int64, at *time.Time) error             // nil clears
func (s *Store) ProfileLineage(id int64) ([]Profile, error)   // the profile, then what it was made from, and so on
```

- `UpdateProfile` refuses a `madeFromID` that is the profile itself or that has the profile in its own lineage, with `ErrConflict`.

- [ ] **Step 1: Failing tests:** `TestOpenUpgradesV1` (build a v1 file by applying `schema` and `user_version = 1` by hand, insert a recipe version, reopen with `Open`: version 2, the row is there with a NULL profile, `profiles` exists); `TestOpenRefusesNewer` (user_version 3); the existing old-schema tests still pass with the new rule; `TestEnsureProfileOnce` (same fields twice, second label differs → one row, first label kept, `created` false); `TestProfileFixed` (UPDATE of `fields` and DELETE fail; `UpdateProfile` and archive work); `TestProfileLineage` (three in a chain; a cycle is refused).
- [ ] **Step 2:** They fail. Implement.
- [ ] **Step 3:** Tests pass; gate.
- [ ] **Step 4:** Commit `feat(store): schema version 2 with the profile library`.

### Task 4: Machine reads in the store

**Files:**
- Create: `store/machineread.go`, `store/machineread_test.go`

**Interfaces:**
- Consumes: `backup.Machine`, `ensureProfile`.
- Produces:

```go
type ReadSlot struct {
	Slot      int    `json:"slot"`
	Label     string `json:"label"`
	ProfileID *int64 `json:"profile_id"` // nil: the slot is empty
}
type MachineRead struct {
	ID         int64
	ReadAt, LastSeenAt time.Time
	Origin, Firmware   string
	InUse      int
	SetpointC  *float64
	Slots      []ReadSlot
	Doses      []backup.Dose
}
// AddMachineRead stores what m holds. New slot contents become library
// profiles. When the result equals the newest read (firmware, in use,
// setpoint, slots, doses), only that read's LastSeenAt moves and changed
// is false. newProfiles lists the ids stored by this call.
func (s *Store) AddMachineRead(m backup.Machine, firmware, origin string, now time.Time) (r MachineRead, changed bool, newProfiles []int64, err error)
func (s *Store) LastMachineRead() (MachineRead, error) // ErrNotFound when there is none
func (s *Store) MachineReads(limit int) ([]MachineRead, error) // newest first
```

- One transaction. `MachineRead` also carries `Shared backup.Shared`. `content` is `json.Marshal` of `struct{Slots []ReadSlot; Shared backup.Shared; Doses []backup.Dose}`; equality is string equality of `content` plus the three columns.
- "Made from": when slot N of the newest read held profile A under label L, and this read's slot N holds a profile B that this call stored new, under the same non-empty label L, then B's `made_from_id` is A. Nothing else sets it.

- [ ] **Step 1: Failing tests:** `TestAddMachineReadFirst` (two filled slots, two empty → two profiles, read stored, `changed` true); `TestAddMachineReadEqual` (same machine again an hour later → same id, `LastSeenAt` moved, `ReadAt` not, no new row); `TestAddMachineReadSameContentTwoLabels` (slots 1 and 2 equal but for the label → one profile, both slots name it, labels kept per slot); `TestAddMachineReadProposesMadeFrom` (slot 2 changes a point, label stays → new profile made from the old; label changes too → no made-from; the old profile comes back in a third read → no new profile, its made-from untouched); `TestAddMachineReadSharedChanged` (only `Execute PI` differs → a new read, no new profile); `TestAddMachineReadSetpointGone` (nil setpoint differs from 93.0 → a new read); `TestMachineReadsOrder`.
- [ ] **Step 2:** They fail. Implement.
- [ ] **Step 3:** Tests pass; gate.
- [ ] **Step 4:** Commit `feat(store): machine reads and their history`.

### Task 5: The daemon makes machine reads

**Files:**
- Create: `daemon/machineread.go`, `daemon/machineread_test.go`, `daemon/api_machine.go`, `daemon/api_machine_test.go`
- Modify: `daemon/api.go` (routes; the `MCm` backup route), `daemon/apply_run.go` (after the verified read-back), `daemon/state.go`

**Interfaces:**
- Consumes: `d.DumpMCm`, `backup.ParseMCm`, `backup.LayoutFor`, `Layout.Machine`, `Store.AddMachineRead`.
- Produces:
  - `func (d *Daemon) recordRead(img []byte, firmware, origin string) (store.MachineRead, bool, error)`: layout for the firmware (none: `no layout for firmware X`), decode, store. On an error it keeps the text and time as the last refusal; a success clears it.
  - `func (d *Daemon) MachineRead(ctx context.Context) (store.MachineRead, bool, error)`: `DumpMCm` (so the dump's own refusals hold: released, disconnected, brew open, damaged dump), then `recordRead(…, "request")`.
  - `POST /api/machine/read` → 200 `{"read": {...}, "changed": true}`; a decode refusal is 422 with the message; dump refusals keep the status `statusFor` gives them.
  - `GET /api/machine` → the last read, plus `"stale": bool`, `"stale_label": string` (Task 6 fills them; false and "" here) and `"last_refusal": {"at", "message"}` or null. 404 when there is no read yet.
  - `GET /api/machine/reads?limit=N` (default 20, 1–200) → `{"reads": [...]}`.
  - A read in JSON: `id`, `read_at`, `last_seen_at`, `origin`, `firmware`, `in_use`, `setpoint_c`, `slots` (`slot`, `label`, `profile_id`, `profile_name`), `shared` (the six fields of `backup.Shared`), `doses`.
- Hooks:
  - `GET /api/backup/mcm`: after a whole dump, `recordRead(…, "backup")`. The backup is answered as before whatever the read does; a refusal is logged (`slog.Warn`) and kept as the last refusal.
  - The apply: where the read-back image was compared and found good (`apply_run.go`, after the `MCm: identical…`/`only counters…` step), `recordRead(…, "apply")` and one step line: `machine read: stored as #N`, `machine read: unchanged (#N)` or `machine read: refused: <message>`. The apply's result does not depend on it.

- [ ] **Step 1: Failing tests** (sim with `SetImage(backuptest.Image32())` plus slots, as the apply tests do): `TestMachineReadOnRequest` (POST → 200, changed true, two profiles; again → changed false, same id); `TestMachineReadRefusedReserved` (a reserved byte flipped → 422, message names slot and byte, `GET /api/machine` is 404 and has no profile in the store); `TestMachineReadWhileReleased` (the dump's refusal and status, nothing stored); `TestBackupMCmRecordsRead` (GET the backup → body as before, and a read with origin `backup`); `TestBackupMCmDeliveredWhenReadRefused` (reserved byte flipped → the backup is 200 and whole, `last_refusal` set); `TestApplyRecordsRead` (a passing apply ends with a read of origin `apply` and the step line); `TestMachineReadsLimit` (limit 0 and 201 → 400 naming `limit`).
- [ ] **Step 2:** They fail. Implement.
- [ ] **Step 3:** Tests pass; gate.
- [ ] **Step 4:** Commit `feat(daemon): machine reads on request, after an apply and with a backup`.

### Task 6: The stale mark

**Files:**
- Modify: `daemon/machineread.go`, `daemon/machineread_test.go`, `daemon/state.go` (`Status`), `daemon/api.go` (status JSON), the place where the daemon handles a report line

**Interfaces:**
- Produces: `Status.MachineReadStale bool` and `Status.StaleLabel string`; in the status JSON as `machine_read_stale` and `stale_label`; `GET /api/machine` shows the same.
- Rule: on every checksum-valid report, take the field `Selected profile`, trim it. If it is non-empty, a read exists, and no slot of the last read carries that label, the read is stale and `StaleLabel` is the label. Any other report clears the mark, and so does a new or equal read that holds the label. A masked field (`?`), an empty one, or no read at all never sets it. The mark lives in memory only.
- The daemon keeps the labels of the last read in memory (set at start from `LastMachineRead` and after every `recordRead`), so a report costs no query.

- [ ] **Step 1: Failing tests:** `TestStaleWhenLabelUnknown` (read with labels `TEST A`, `TEST B`; a report naming `TEST C` → stale, label `TEST C`; a report naming `TEST A` → not stale); `TestStaleClearedByRead` (stale, then a read whose slot holds `TEST C` → cleared without a further report); `TestStaleNeverWithoutRead`; `TestStaleIgnoresMaskedAndEmpty` (`?????????` and nine spaces); `TestStaleLabelTrimmed` (`"   TEST A"` matches `TEST A`).
- [ ] **Step 2:** They fail. Implement. Find the field by its XML name through the spec the daemon already holds, as `brew/sample.go` does for `Pressure SP`; a spec without that field never sets the mark.
- [ ] **Step 3:** Tests pass; gate.
- [ ] **Step 4:** Commit `feat(daemon): mark the machine read stale from the stream`.

### Task 7: Profile routes

**Files:**
- Create: `daemon/api_profile.go`, `daemon/api_profile_test.go`
- Modify: `daemon/api.go`, `store/profile.go` (the in-use query)

**Interfaces:**
- Produces:
  - `GET /api/profiles` (`?all=1` adds archived ones) → `{"profiles": [...]}`; `GET /api/profiles/{id}` → one, with `"lineage": [{id, name, label, created_at}]` (itself first) and `"in_slots": [1, 3]` (slots of the last read).
  - A profile in JSON: `id`, `name`, `label`, `origin`, `created_at`, `archived_at`, `made_from_id`, and `fields` as an object (the stored JSON, not a string).
  - `PUT /api/profiles/{id}` body `{"name": "...", "made_from_id": 3|null}` (full replace of the two). `name` through `cleanName` (required, `maxName`); unknown `made_from_id` → 404 naming it; itself or a cycle → 409 `made_from_id: a profile cannot descend from itself`.
  - `POST /api/profiles/{id}/archive`, `POST /api/profiles/{id}/unarchive` → the profile. Archive is 409 when the profile sits in a slot of the last read (`in slot 2 of the last machine read`) or is the profile of the current version of a recipe of an unfinished batch (`in the current version of recipe #4`). Archiving an archived one and unarchiving a live one are 200 and change nothing.
  - `func (s *Store) ProfileInUse(id int64) (recipeID int64, slots []int, err error)`.

- [ ] **Step 1: Failing tests:** list without and with `all`; show with lineage and slots; rename; name of 101 characters → 400 naming `name`; made-from unknown → 404, itself → 409; archive in a slot → 409 with the slot; archive in a current version → 409 with the recipe; archive of a profile only in an older version or a finished batch → 200; unarchive; unknown id → 404.
- [ ] **Step 2:** They fail. Implement.
- [ ] **Step 3:** Tests pass; gate.
- [ ] **Step 4:** Commit `feat(daemon): profile library routes`.

### Task 8: A recipe version names its profile

**Files:**
- Modify: `store/recipe.go`, `store/recipe_test.go`, `daemon/api_recipe.go`, `daemon/api_recipe_test.go`

**Interfaces:**
- `store.RecipeVersion` gains `ProfileID *int64`; `AddRecipe` and `AddRecipeVersion` take it with the other version fields. The store accepts nil (old rows have none); the daemon does not.
- `POST /api/recipes` and `POST /api/recipes/{id}/versions`: `profile_id` is required (`profile_id: required`, 400); unknown → 404 naming `profile_id`; archived → 409 `profile_id: profile #3 is archived`.
- A version in JSON gains `profile_id`, `profile_name`, `profile_label` (null and empty for an old version without one).

- [ ] **Step 1: Failing tests:** the four cases above for both routes; a version read back carries id, name and label; an old version without a profile (inserted through the store) lists with `profile_id` null; existing recipe tests get a profile from a helper that stores one through `AddMachineRead`.
- [ ] **Step 2:** They fail. Implement.
- [ ] **Step 3:** Tests pass; gate.
- [ ] **Step 4:** Commit `feat(daemon,store): a recipe version names its profile`.

### Task 9: `medewictl machine`, `profile` and `recipe --profile`

**Files:**
- Create: `cmd/medewictl/machine.go`, `machine_test.go`, `profile.go`, `profile_test.go`
- Modify: `cmd/medewictl/recipe.go`, `recipe_test.go`, `main.go` (`recordCommands`, usage), `help_test.go`

**Interfaces:**
- Consumes: the routes of Tasks 5, 7, 8; `recordMain`, `apiCall`, `putJSON`, `idArg`, `findByID`.
- Commands:
  - `medewictl machine read` → POST; prints the read and `changed` / `unchanged since <read_at>`.
  - `medewictl machine show` → the last read. `medewictl machine history [--limit N]` → one line per read.
  - `medewictl profile list [--all]`, `profile show ID`, `profile set ID [--name TEXT] [--made-from ID|none]` (no flag → exit 2, nothing sent; the fields not given are carried over), `profile archive ID`, `profile unarchive ID`.
  - `medewictl recipe add … --profile ID` (required: exit 2 without it); `recipe set ID --profile ID` changes it; without the flag the current version's profile is carried over. When the current version has none and the flag is missing, the client says `medewictl: the recipe's current version has no profile; give --profile` and exits 2.
- Output, fixed by tests:

```
read #3  2026-12-07 21:19  (request)  firmware 3.2  last seen 2026-12-07 21:40
    in use: slot 1   setpoint: 93.0 °C
    slot 1  TEST A     profile #1 "TEST A"
    slot 2  TEST B     profile #2 "soak, 2 s shorter"
    slot 3  (empty)
    slot 4  (empty)
    execute PI: on   execute shot: on   drop ends PI: off (limit 0.2 g)
    flood: 0.7 bar, pump power -
    doses: Ristretto 30 ml, Espresso 45 ml, …
    STALE: the machine names profile "TEST C", which is in no slot of this read
```

  The `STALE` line and a line `last refusal 2026-12-07 21:10: <message>` appear only when set. A setpoint that is not known prints `setpoint: unknown`.

```
#2  soak, 2 s shorter  (label TEST B)  made from #1   2026-12-07
```

  `profile show` adds `PI:` and `shot:` lines (`0.0 s 1.5 bar, 6.0 s 1.5 bar`; `-` for an unset field), repeat and wait, `end`, the set ones of resize, track, cue, PID 1, PID 2, the lineage (`made from #1 "TEST B" ← #0 …`), the slots, and `archived 2026-12-07` when it is. A recipe's settings line gains `profile "<name>"` after the temperature, and nothing for a version without one.

- [ ] **Step 1: Failing tests** against an `httptest` server as the slice 1 commands do: each command's request (method, path, body) and its output; `profile set 2` → exit 2 and no request; `--made-from none` sends null; `recipe add` without `--profile` → exit 2; `recipe set` carries the profile over; the no-profile case; `machine show` with a 404 prints `medewictl: no machine read yet; run "medewictl machine read"` and exits 1.
- [ ] **Step 2:** They fail. Implement.
- [ ] **Step 3:** Tests pass; gate.
- [ ] **Step 4:** Commit `feat(medewictl): machine reads, the profile library, a recipe's profile`.

### Task 10: Docs

**Files:**
- Modify: `docs/decisions/0010-recipe-data-model.md` (what slice 2 settled: decoded fields only, reserved bytes refuse a read, identity without the label, reads on three occasions, the stale mark in memory), `docs/architecture.md`, `docs/use-cases.md` (UC15 status: the library holds what the machine held; UC3: a version names its profile), `docs/deployment.md` (the database upgrades itself from version 1 to 2; copy the file first, an older medewid refuses a version-2 file), `README.md`, `CLAUDE.md` (the "What this is" paragraph and one line under "Empirical machine facts" on the slot being fully mapped with its reserved bytes)

- [ ] **Step 1:** Write them. No real label, point or dose value from the machine.
- [ ] **Step 2:** `nix flake check -L` passes.
- [ ] **Step 3:** Commit `docs: profiles and machine reads`.

## Calls made in this plan

- **Empty slot:** a slot without any point in either list. Its other bytes are not kept.
- **Identity** is the JSON of the decoded fields in a UNIQUE column; the label is not part of it. A profile keeps the first label it was seen under; each read keeps the label per slot.
- **Pump-power points** (raw pressure 1–180) refuse the read. They were never seen; decoding them needs evidence first.
- **The machine-wide profile settings** (`Execute PI`, `Execute shot`, `Drop ends PI`, `Limit`, `Flood`) are part of a machine read, not of a profile: a read that differs only in them is a new read and makes no new profile. The bytes next to them (0x04F7, 0x04FE and those before 0x04F6) are not mapped and not checked.
- **Dose records** are read for the four mapped fields only; their nine unmapped bytes are not checked. A dose is part of a read, not a library record.
- **The stale mark** is not stored: after a restart the next report sets it again.
- **A refused read never fails what triggered it** (a backup, an apply); it is shown under `medewictl machine show`.
- **One-byte fields with a reserved zero neighbour** for `Resize PI`, `Resize S`, `Wait`, `End`, both `Track` values.
