# Linking shots to recipes (slice 3) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Every shot is linked to a recipe version when it closes, carries what the machine reported when its pump started, and can be moved, weighed and compared with its recipe; a batch counts its doses down.

**Architecture:** The schema moves to version 3 in place: the brew row gains the link and the reported values, and one row holds the default and the next recipe. Linking, moving, the deviation and the suggestion are store functions that run in one transaction each; the comparison itself is a pure function. The daemon records the reported values when a brew opens and links it when it closes. Routes and `medewictl` commands sit on top. Nothing in this slice talks to the machine.

**Tech Stack:** Go, `modernc.org/sqlite` (pure Go), `net/http`, `spf13/pflag`, the repo's `systime`.

**Spec:** [docs/superpowers/specs/2026-12-06-recipe-data-model-design.md](../specs/2026-12-06-recipe-data-model-design.md), sections "Batch" (doses left), "Default and next", "Brew" (with "Deviation and suggestion"), "How it is used", and slice 3 of "Slices". The export and the panel are later slices; do not build them.

## Global Constraints

- Pure Go, no cgo. TDD: the failing test first. Conventional commits.
- Before every commit: `nix develop --command gate`. Before the push: `nix flake check -L`. `git add` new files first, the flake only sees tracked files.
- Commit with `git -c commit.gpgsign=false commit`, and end every message with the two trailer lines the session gives (`Co-Authored-By:` and `Claude-Session:`).
- Work on the branch `feat/recipe-linking`; one rebased, merge-free PR.
- No bytes to the machine beyond what medewid sends today. No test and no agent contacts the real machine. The hard rules in `CLAUDE.md` do not change.
- medewi never moves a shot by itself. It links a shot once, when it closes; every later change is the barista's.
- The default path never asks for input: a shot with no default and no next is stored unlinked, and nothing fails.
- A recipe version and a stored profile are never changed. A brew's reported values are written once, when the brew opens.
- Coffees, roasters, labels and people in tests are invented ("medium roast A", "dark roast B", "TEST A"). Personas stay "barista" and "regular". No value from a real dump.
- Checks on input live in the daemon (`daemon/validate.go`), not in `store/`. A 400 names the field, a 404 names the field of the unknown id, a 409 gives the reason.
- `medewictl` follows [docs/cli-conventions.md](../../cli-conventions.md): pflag long options, `--since/-s` and `--until/-u` through `systime`, exit codes 0/1/2, errors on stderr as `medewictl: message`.
- Timing tests use the daemon's and the tests' fake clocks with exact times, never wider bounds.

## Fixed values

- **Next holds for 30 minutes.** A shot takes the next recipe when its pump started at or after the tap and no later than 30 minutes after it.
- **Temperature tolerance: 0.5 °C.** Setpoint and version temperature differ when they are more than 0.5 °C apart.
- **Grams:** in 1–40 g, out 1–200 g (as in slice 1).
- **Link values** in the database and the JSON: `default`, `next`, `moved`, or the empty string.

## Review Focus

1. **A shot with nothing to link to** (no default, no next, a default whose batch was finished meanwhile). It is stored unlinked, no error is logged as a failure, and the brew closes as before. A store error while linking must not lose the brew's summary. (Tasks 3, 5)
2. **Next that ran out or was used.** A tap 31 minutes before the shot does not count; a tap after the pump started does not count for that shot; the first shot uses the tap up and the second goes to the default; a flush does not use it up. (Task 3)
3. **A recipe changed between pump start and close**, or added after the shot. The link goes to the version that was current when the pump started; a move to a recipe younger than the shot takes its first version. (Task 3)
4. **A profile that cannot be resolved:** no machine read, a stale read, the label in no slot or in two slots, a masked setpoint, a version without a profile. Unknown is never a deviation; the suggestion needs a profile or label match and never the temperature alone. (Tasks 4, 5)
5. **Doses left around the portioning:** shots linked before the portioning was entered do not count; shots after it do, truncated ones and ones with an open suggestion included; a shot moved away stops counting and counts for the batch it was moved to; the count can go below zero and the batch stays open. (Tasks 3, 6)

## File Structure

| File | Responsibility |
|---|---|
| `store/schema.go` (modify) | version 3, the step from 2 |
| `store/store.go` (modify) | the brew row's new fields, `BeginBrew` with the reported values, lists with a time range |
| `store/choice.go` (new) | default and next |
| `store/link.go` (new) | linking at close, moving, weights, the suggestion's fate |
| `store/deviation.go` (new) | the comparison and the search for a suggestion (pure) |
| `store/batch.go` (modify) | doses left counts linked shots; finishing clears default and next |
| `daemon/daemon.go` (modify) | reported values at `begin`, linking at `finish` |
| `daemon/api_brew.go` (new) | the brew JSON, move, weights, suggestion; the list's range |
| `daemon/api_choice.go` (new) | default and next |
| `daemon/api_batch.go`, `api_recipe.go` (modify) | what finishing cleared; the warning on a new version; marks in the recipe list |
| `cmd/medewictl/brew.go` (new) | `brews`, `brew` |
| `cmd/medewictl/recipe.go`, `batch.go` (modify) | `recipe default|next`, the marks, the finish message |

Each new file has a `_test.go` next to it.

---

### Task 1: Schema version 3 and the brew row

**Files:**
- Modify: `store/schema.go`, `store/schema_test.go`, `store/store.go`, `store/store_test.go`, `daemon/daemon.go` (the one call of `BeginBrew`)

**Interfaces:**
- `schemaUserVersion = 3`. `Open`: a new file gets `schema`, `schemaV2`, `schemaV3`; a file at 1 gets V2 then V3; a file at 2 gets V3; each upgrade in one transaction with `user_version`. Higher: `unsupported schema version N (want 3)`.

```sql
ALTER TABLE brews ADD COLUMN recipe_version_id INTEGER REFERENCES recipe_versions(id);
ALTER TABLE brews ADD COLUMN link TEXT NOT NULL DEFAULT '';
ALTER TABLE brews ADD COLUMN reported_label TEXT NOT NULL DEFAULT '';
ALTER TABLE brews ADD COLUMN reported_setpoint_c REAL;
ALTER TABLE brews ADD COLUMN reported_profile_id INTEGER REFERENCES profiles(id);
ALTER TABLE brews ADD COLUMN grams_in_g REAL;
ALTER TABLE brews ADD COLUMN grams_out_g REAL;
ALTER TABLE brews ADD COLUMN suggested_recipe_id INTEGER REFERENCES recipes(id);
CREATE INDEX brews_version ON brews (recipe_version_id);
CREATE TABLE choice (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	default_recipe_id INTEGER REFERENCES recipes(id),
	next_recipe_id INTEGER REFERENCES recipes(id),
	next_set_at TEXT
);
INSERT INTO choice (id) VALUES (1);
```

- Produces:

```go
// Reported is what the machine said when a brew's pump started.
type Reported struct {
	Label     string   // the selected profile's label, trimmed; "" when none
	SetpointC *float64 // nil when masked
	ProfileID *int64   // the last read's profile under that label; nil when unknown
}

func (s *Store) BeginBrew(ctx context.Context, startedAt time.Time, rep Reported) (int64, error)

// Brew gains (all read only here):
//   Reported Reported
//   Link string; VersionID *int64
//   RecipeID *int64; VersionSeq int; CoffeeName, DrinkName string   // of the linked version
//   GramsInG, GramsOutG *float64
//   SuggestedRecipeID *int64
func (s *Store) Brew(ctx context.Context, id int64) (Brew, error)                     // ErrNotFound
func (s *Store) BrewsBetween(ctx context.Context, since, until *time.Time, limit int) ([]Brew, error) // newest first; nil is open
```

- `Brews(ctx, limit)` stays and is `BrewsBetween(ctx, nil, nil, limit)`. `since`/`until` compare with `started_at`, both inclusive.

- [ ] **Step 1: Failing tests:** `TestOpenUpgradesV2` (a version-2 file with a brew → version 3, the brew has link `""` and no version, `choice` has its one row); `TestOpenUpgradesV1ToV3`; `TestOpenRefusesNewer` for 4; `TestBeginBrewReported` (label, setpoint and profile read back; all three empty read back as `""`, nil, nil); `TestBrewsBetween` (bounds inclusive, nil bounds, limit); `TestBrewNotFound`.
- [ ] **Step 2:** They fail. Implement. In `daemon/daemon.go` pass `store.Reported{}` for now (Task 5 fills it).
- [ ] **Step 3:** Tests pass; gate.
- [ ] **Step 4:** Commit `feat(store): schema version 3 with the brew's link and reported values`.

### Task 2: Default and next

**Files:**
- Create: `store/choice.go`, `store/choice_test.go`
- Modify: `store/batch.go`, `store/batch_test.go`

**Interfaces:**
- Produces:

```go
const NextHolds = 30 * time.Minute

type Choice struct {
	DefaultRecipeID *int64
	NextRecipeID    *int64
	NextSetAt       *time.Time
}
// NextUntil is NextSetAt + NextHolds; nil without a next.
func (c Choice) NextUntil() *time.Time

func (s *Store) Choice(ctx context.Context, now time.Time) (Choice, error) // a next that ran out by now is not returned
func (s *Store) SetDefault(ctx context.Context, recipeID *int64) error      // nil clears
func (s *Store) SetNext(ctx context.Context, recipeID *int64, at time.Time) error

// Cleared says what finishing a batch took away.
type Cleared struct{ Default, Next bool }
func (s *Store) FinishBatch(ctx context.Context, id int64, at time.Time) (Cleared, error)
```

- `SetDefault` and `SetNext`: an unknown recipe gives `ErrNotFound`; a recipe of a finished batch gives `ErrConflict`.
- `FinishBatch` in one transaction: marks the batch, then clears `default_recipe_id` and the next (id and time) where they point at a recipe of this batch. Finishing a finished batch clears nothing and returns the zero `Cleared`. `ReopenBatch` restores nothing.

- [ ] **Step 1: Failing tests:** `TestChoiceEmpty`; `TestSetDefault` (set, replace, clear; unknown → `ErrNotFound`; finished batch → `ErrConflict`); `TestSetNextRunsOut` (set at 10:00: `Choice` at 10:30:00 has it, at 10:30:01 not; the row is not rewritten by reading); `TestFinishBatchClears` (default in the batch and next in another → `Cleared{Default: true}`, next stays; both in it → both; neither → zero; reopen restores nothing).
- [ ] **Step 2:** They fail. Implement; update the callers of `FinishBatch` (`daemon/api_batch.go` ignores `Cleared` until Task 6; tests).
- [ ] **Step 3:** Tests pass; gate.
- [ ] **Step 4:** Commit `feat(store): default and next recipe`.

### Task 3: Linking, moving, weights, doses left

**Files:**
- Create: `store/link.go`, `store/link_test.go`
- Modify: `store/batch.go`, `store/batch_test.go`

**Interfaces:**
- Consumes: `Choice`, `NextHolds`, `Brew`, the recipe tables.
- Produces:

```go
// LinkBrew links a closed brew: to the next recipe if one was set at or
// before the brew's start, no more than NextHolds before it, and its batch
// is open; else to the default if its batch is open; else to nothing. The
// version is the recipe's version that was current at the brew's start. A
// next that was used is cleared. It returns how the brew was linked ("" for
// not at all). Linking a brew that has a link or a version changes nothing.
func (s *Store) LinkBrew(ctx context.Context, brewID int64) (link string, err error)

// MoveBrew links the brew to recipeID's version that was current at the
// brew's start (its first version if the recipe is younger), sets link
// "moved" and clears the suggestion. nil unlinks: no version, link "moved".
func (s *Store) MoveBrew(ctx context.Context, brewID int64, recipeID *int64) error

func (s *Store) SetBrewWeights(ctx context.Context, brewID int64, gramsIn, gramsOut *float64) error // full replace
func (s *Store) DropSuggestion(ctx context.Context, brewID int64) error
```

- "Current at the brew's start": the version with the highest `seq` whose `created_at` is not after the brew's `started_at`. `LinkBrew` with a recipe that has no such version (the recipe is younger than the shot) links to nothing from that recipe and falls through to the next candidate.
- `MoveBrew`: unknown brew or recipe → `ErrNotFound` (the recipe's wrapped as `recipe_id: %w`); a brew of kind `flush` or one still open → `ErrConflict`. A finished batch's recipe is allowed (a shot may belong to a batch finished since).
- `Batch` gains `ShotsLinked int` (read only): brews linked to a version of a recipe of this batch whose `started_at` is not before `portioned_at`; 0 while not portioned. `DosesLeft()` = `DosesFrozen − ShotsLinked + Correction`. Every linked brew counts, whatever its kind and suggestion.
- All four functions run in one transaction each.

- [ ] **Step 1: Failing tests** (a helper builds two open batches with one recipe each and brews at given times, closed as shots):
  - `TestLinkBrewDefault`, `TestLinkBrewNothing` (no choice → `""`, the row untouched), `TestLinkBrewDefaultBatchFinished` (default cleared by the finish → `""`).
  - `TestLinkBrewNext`: tap at 10:00, shot started 10:05 → `next`, the next is cleared; a second shot → `default`. Tap at 10:00, shot at 10:30:00 → `next`; at 10:30:01 → `default` and the tap is still stored. Tap at 10:06 for a shot started 10:05 → `default`, the tap stays.
  - `TestLinkBrewVersionAtStart`: versions at 09:00 and 10:10, shot started 10:05 and linked at 10:11 → version 1.
  - `TestLinkBrewRecipeYounger`: the default recipe was created after the shot started → `""`.
  - `TestLinkBrewOnce`: a second call changes nothing, also after the default changed.
  - `TestMoveBrew`: to another recipe → its version at the start, `moved`, the suggestion cleared; to a younger recipe → its first version; `nil` → unlinked, `moved`; a flush → `ErrConflict`; unknown ids.
  - `TestSetBrewWeights` (set both, clear one), `TestDropSuggestion`.
  - `TestDosesLeftCountsLinkedShots`: 10 frozen, correction −1; two shots before the portioning time and three after → 6; one of the three moved to the other batch → 7 here, and the other batch (portioned, 5 frozen) → 4; 12 shots → a negative count, the batch not finished.
- [ ] **Step 2:** They fail. Implement.
- [ ] **Step 3:** Tests pass; gate.
- [ ] **Step 4:** Commit `feat(store): link shots to recipes, move them, count doses down`.

### Task 4: Deviation and suggestion

**Files:**
- Create: `store/deviation.go`, `store/deviation_test.go`
- Modify: `store/link.go`, `store/link_test.go`

**Interfaces:**
- Produces:

```go
const TemperatureTolerance = 0.5 // °C

// Match is the outcome of one comparison.
type Match int
const (
	Unknown Match = iota // cannot be compared; never a deviation
	Same
	Differs
)

// Deviation compares what the machine reported with a version.
type Deviation struct {
	Profile, Temperature Match
}
func (d Deviation) Any() bool // one of the two Differs

// Compare: the profile is Same/Differs by id when both ids are known; else
// by label (the reported label against the version's profile label) when
// the reported label is not empty and the version has a profile; else
// Unknown. The temperature is Unknown without a reported setpoint.
func Compare(rep Reported, v RecipeVersion) Deviation

// Suggest returns the one recipe among candidates whose current version has
// Profile == Same and Temperature == Same against rep; ok is false for none
// or more than one.
func Suggest(rep Reported, candidates []Recipe) (recipeID int64, ok bool)
```

- `LinkBrew` gains the suggestion, in its transaction: when the brew was linked and `Compare` against its version says `Any()`, the candidates are the current versions of all recipes of open batches but the linked one; a single match is stored in `suggested_recipe_id`. An unlinked brew gets no suggestion.
- `RecipeVersion` already carries `ProfileID` and `ProfileLabel`.

- [ ] **Step 1: Failing tests:** `TestCompare` as a table: both ids equal / different; reported id unknown with equal / different label; empty reported label; version without profile; setpoint nil; 92.0 against 92.5 (`Same`) and against 92.6 (`Differs`); labels compared exactly, after trimming. `TestSuggest`: one match; two matches → none; a match on temperature with profile `Unknown` → none; no candidates. `TestLinkBrewSuggestion`: default "medium roast A" (TEST A, 92.0), another open recipe "dark roast B" (TEST B, 89.0); a shot reported TEST B at 89.0 → linked to A with B suggested; reported TEST A at 92.0 → none; reported TEST B at 95.0 → deviating, none; B's batch finished → none.
- [ ] **Step 2:** They fail. Implement.
- [ ] **Step 3:** Tests pass; gate.
- [ ] **Step 4:** Commit `feat(store): deviation of a shot from its recipe, and the suggestion`.

### Task 5: The daemon records and links

**Files:**
- Modify: `daemon/daemon.go` (`begin`, `finish`), `daemon/machineread.go` (a lookup), `daemon/daemon_test.go` or a new `daemon/link_test.go`

**Interfaces:**
- Consumes: `store.Reported`, `BeginBrew`, `LinkBrew`; the daemon's `selected` label and `readLabels` (slice 2), `Status.Setpoint`, `Status.MachineReadStale`.
- `begin` builds the `Reported`: the label is the stream's selected label of the report that opened the brew; the setpoint is that report's; the profile is the one of the last machine read whose slot carries the label, and nil when there is no read, the read is stale, the label is empty, or no slot or more than one slot carries it. The daemon keeps the slots' profile ids in memory next to their labels (set where `readLabels` is set), so `begin` costs no query.
- `finish`: after `FinishBrew` succeeded, and when `sum.Normal == brew.Shot` (a shot, or a truncated brew that looked like one), call `LinkBrew`. An error is logged (`slog.Error`) and changes nothing else; the summary is already stored. The log line of a closed brew gains `link`.
- A brew closed by `CloseDangling` after a crash is not linked.

- [ ] **Step 1: Failing tests** (simulator fixtures as the existing brew tests use; a read stored through `recordRead`): `TestBrewRecordsReported` (the stored brew has the label, the setpoint and the profile id of the slot); `TestBrewReportedUnknownProfile` (no read; a stale read; the label in two slots → label and setpoint stored, profile nil); `TestShotLinkedToDefault`; `TestFlushNotLinked` (and it does not use up a next); `TestShotWithoutDefault` (stored, unlinked, no error log); `TestLinkErrorKeepsSummary` (a store whose link fails: the brew has its summary).
- [ ] **Step 2:** They fail. Implement.
- [ ] **Step 3:** Tests pass; gate.
- [ ] **Step 4:** Commit `feat(daemon): record what the machine reported and link each shot`.

### Task 6: Routes

**Files:**
- Create: `daemon/api_brew.go`, `daemon/api_brew_test.go`, `daemon/api_choice.go`, `daemon/api_choice_test.go`
- Modify: `daemon/api.go` (the brew JSON and the `brews` handler move to `api_brew.go`), `daemon/api_batch.go`, `daemon/api_recipe.go`, their tests

**Interfaces:**
- A brew in JSON keeps its fields and gains: `link`; `recipe` (null, or `{recipe_id, version_id, version_seq, coffee_name, drink_name}`); `reported` (`{label, setpoint_c, profile_id, profile_name}`); `grams_in_g`, `grams_out_g`; `deviation` (null when unlinked, else `{profile, temperature}` with `same`, `differs` or `unknown`, plus `says` = `{profile_name, profile_label, temperature_c}` of the version); `suggestion` (null, or `{recipe_id, coffee_name, drink_name}`). The deviation is computed on reading with `store.Compare`. `Status.LastBrew` uses the same JSON.
- `GET /api/brews` gains `since` and `until` (RFC 3339; a bad value is a 400 naming it).
- `POST /api/brews/{id}/move` body `{"recipe_id": 4}`, `{"recipe_id": null}` (unlink) or `{"suggested": true}` (the stored suggestion; 409 `the brew has no suggestion` without one) → the brew. 404 for an unknown brew, 404 naming `recipe_id`, 409 for a flush (`a flush belongs to no recipe`) and an open brew.
- `PUT /api/brews/{id}/weights` body `{"grams_in_g": 18.2|null, "grams_out_g": 44|null}` (full replace; ranges from "Fixed values") → the brew.
- `DELETE /api/brews/{id}/suggestion` → the brew; no suggestion is fine.
- `GET /api/choice` → `{"default_recipe_id", "next_recipe_id", "next_until"}`; `PUT /api/choice/default` and `PUT /api/choice/next` with `{"recipe_id": 4|null}` → the choice. 404 naming `recipe_id`; 409 `recipe_id: the batch of recipe #4 is finished`. Next uses the daemon's clock.
- `POST /api/batches/{id}/finish` answers the batch plus `"cleared": {"default": bool, "next": bool}`.
- A batch's `doses_left` now counts shots (the JSON does not change).
- A recipe in `GET /api/recipes` and `GET /api/recipes/{id}` gains `"default": bool`, `"next": bool`, `"next_until"`.
- `POST /api/recipes` and `POST /api/recipes/{id}/versions`: when the version's profile has its own PID 1 setpoint and it is more than the tolerance away from the version's temperature, the answer gains `"warnings": ["temperature_c: 92.0 °C, but profile \"TEST A\" sets 94.0 °C"]`. The version is stored either way.

- [ ] **Step 1: Failing tests:** the brew JSON for an unlinked brew, a linked one without deviation, one with a deviation and a suggestion; `since`/`until`; move by id, by `suggested`, to null, and each refusal; weights set, cleared, out of range (400 naming the field); drop the suggestion; choice get/set/clear and the refusals, next's `next_until` from the clock; finish with `cleared`; the recipe list's marks; the warning present and absent (a profile without its own setpoint gives none).
- [ ] **Step 2:** They fail. Implement.
- [ ] **Step 3:** Tests pass; gate.
- [ ] **Step 4:** Commit `feat(daemon): routes for linked brews, default and next`.

### Task 7: `medewictl`

**Files:**
- Create: `cmd/medewictl/brew.go`, `cmd/medewictl/brew_test.go`
- Modify: `cmd/medewictl/recipe.go`, `batch.go`, `main.go` (commands, usage), `help_test.go`, their tests

**Interfaces:**
- `medewictl brews [--since T] [--until T] [--limit N]` (default: the last 20). `medewictl brew show ID`, `brew move ID (--to RECIPE | --suggested | --none)`, `brew weigh ID [--in G|none] [--out G|none]` (no flag → exit 2; the one not given is carried over), `brew drop-suggestion ID`. The existing `medewictl note ID TEXT` stays.
- `medewictl recipe default (ID|none)`, `recipe next (ID|none)`.
- `medewictl recipe` (the list) marks each recipe in a first column: `default`, `next` (with `until 10:30`), `open`; the default first, then next, then the rest.
- `medewictl batch finish ID` adds, when something was cleared: `the default recipe is cleared; shots link to nothing until you set one` and/or `the next recipe is cleared`.
- `recipe add` and `recipe set` print each warning on stderr as `medewictl: warning: <text>` and exit 0.
- Output, fixed by tests (times local; `—` separates a note as in `recipe`):

```
#412 07:14  shot  31.2 s  61 ml  medium roast A / cappuccino v2  (default)
#413 16:02  shot  27.8 s  40 ml  medium roast A / cappuccino v2  (default)
     ran with TEST B at 89.0 °C; the recipe says "soak" at 92.0 °C
     fits: dark roast B / espresso   →  medewictl brew move 413 --suggested
#414 16:40  shot  29.0 s  44 ml  (not linked)
#415 16:55  flush  4.1 s  30 ml
```

  A brew of another day than today prints its date before the time. The `ran with` line appears when the deviation differs in a field, and names only the fields that differ (`ran at 89.0 °C; the recipe says 92.0 °C`). Weights print after the volume when set: `18.2 g in  44 g out (1:2.4)`; the ratio uses the brew's grams in, else the batch's. A moved brew shows `(moved)`.

- [ ] **Step 1: Failing tests** against a fake server: each command's request and output, the four lines above, the exit-2 cases (no flag for `weigh`, two of `--to/--suggested/--none`), `--in none`, the finish messages, the warnings on stderr with exit 0, the recipe list's order and marks, a time zone other than UTC.
- [ ] **Step 2:** They fail. Implement.
- [ ] **Step 3:** Tests pass; gate.
- [ ] **Step 4:** Commit `feat(medewictl): brews with their recipe, default and next`.

### Task 8: Docs

**Files:**
- Modify: `docs/decisions/0010-recipe-data-model.md` (what slice 3 settled: linked once at close; next for one shot or 30 minutes; the version at pump start; the deviation is computed, the suggestion stored; the tolerance; every linked shot counts a dose), `docs/architecture.md`, `docs/use-cases.md` (UC2, UC3, UC10 status), `docs/deployment.md` (the upgrade to version 3; brews from before stay unlinked and can be moved), `README.md`, `CLAUDE.md` ("What this is")

- [ ] **Step 1:** Write them from the code, not from this plan.
- [ ] **Step 2:** `nix flake check -L` passes.
- [ ] **Step 3:** Commit `docs: linking shots to recipes`.

## Calls made in this plan

- **The reported profile is resolved when the pump starts**, from the read medewi holds at that moment. A later read does not change it.
- **The version is the one current at pump start**, for the automatic link too, not only for a move.
- **A next counts only when it was tapped before the pump started.** A tap during or after the shot is a move.
- **The deviation is not stored.** Versions, profiles and the reported values never change, so it can be computed on reading. The suggestion is stored, because it depends on which recipes were open at the time.
- **Any brew but a flush can be moved**, also a truncated one, and also to a recipe of a finished batch. Unlinking is a move to nothing.
- **A crash-closed brew is not linked.** What it looked like is not known.
- **The warning for a version whose temperature differs from its profile's own setpoint** is part of this slice, since it uses the same tolerance.
- **Brews from before the upgrade** have no reported values and no link. They can be moved by hand; they show no deviation.
