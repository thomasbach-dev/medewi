# Recipe store and inventory (slice 1) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** medewid holds roasters, coffees, batches, drinks, recipes and recipe versions in a fresh database, and `medewictl` can add, change and list them.

**Architecture:** The schema starts again at version 1 (kept in SQLite's `user_version`); a database of the old schema is refused, never deleted. The `store` package gets one file per group of tables and does no text checking. The daemon checks every input and serves the records as JSON under `/api`. `medewictl` gets one command per record kind on top of those routes. Nothing in this slice talks to the machine.

**Tech Stack:** Go, `modernc.org/sqlite` (pure Go), `net/http` (`ServeMux` patterns), `spf13/pflag`, the repo's `systime` package.

**Spec:** [docs/superpowers/specs/2026-12-06-recipe-data-model-design.md](../specs/2026-12-06-recipe-data-model-design.md). This plan is slice 1 of its "Slices" section. Profiles, machine reads, the link from a brew to a recipe, default and next, the export and the panel are later slices; do not build them.

## Global Constraints

- Pure Go, no cgo. TDD: the failing test first. Conventional commits.
- Before every commit: `nix develop --command gate`. Before the push: `nix flake check -L`. `git add` new files first, the flake only sees tracked files.
- Commit with `git -c commit.gpgsign=false commit`, and end every message with the two trailer lines the session gives (`Co-Authored-By:` and `Claude-Session:`).
- Work in its own worktree on the branch `feat/recipe-store`; one rebased, merge-free PR.
- No bytes to the machine beyond what medewid sends today. The hard rules in `CLAUDE.md` do not change.
- Tests and docs use invented coffees ("medium roast A", "dark roast B", roaster "Roaster One" in "Sampletown"). No real coffee, roaster or personal names. Personas stay "barista" and "regular".
- `medewictl` follows [docs/cli-conventions.md](../../cli-conventions.md): pflag long options, times through `systime`, exit codes 0/1/2, errors on stderr as `medewictl: message`.
- A recipe version is never edited or deleted. A stored profile is not part of this slice: a version has no profile field yet (slice 2 adds the column).
- The ratio is never stored. It is target out divided by the batch's grams in.
- medewid never deletes or rewrites a database of the old schema.

## Review Focus

1. **An old database with an open apply.** medewid stops; the message must say to close the apply with the previous version first, and the file must be byte-for-byte unchanged. (Task 1)
2. **Names that differ only in case or outer spaces** ("Espresso", " espresso "). They are the same drink, roaster or coffee-of-a-roaster: the text is trimmed before storing and compared without case; the second one is a 409, not a second row. (Tasks 2, 5)
3. **Dates that cannot be.** `2026-02-30` is refused. A first freeze date before the roast date is refused. A date in the future is accepted (a typed-ahead entry is not an error). (Tasks 2, 5)
4. **An id that does not exist inside a body** (a coffee's `roaster_id`, a batch's `coffee_id`, a recipe's `batch_id` or `drink_id`). The answer is 404 with a message that names the field, not a 500 from the foreign key. (Tasks 5–7)
5. **`medewictl … set` that changes nothing**, and values that start with a dash (`--by=-2`). The first is a usage error (exit 2) and sends nothing; the second works in the `=` form. (Tasks 8–10)

## File Structure

| File | Responsibility |
|---|---|
| `store/schema.go` (new) | the version-1 schema, `Open`'s version check, `ErrOldSchema`, `ErrConflict`, the mapping of SQLite constraint errors |
| `store/store.go` (modify) | brews, points, release: the schema constants and `migrate` move out, the rest stays |
| `store/date.go` (new) | `Date` |
| `store/inventory.go` (new) | roasters, coffees, drinks |
| `store/batch.go` (new) | batches |
| `store/recipe.go` (new) | recipes and versions |
| `daemon/validate.go` (new) | text, date and number checks; `notes.go` uses the text check |
| `daemon/api_inventory.go` (new) | routes for roasters, coffees, drinks |
| `daemon/api_batch.go` (new) | routes for batches |
| `daemon/api_recipe.go` (new) | routes for recipes |
| `cmd/medewictl/inventory.go` (new) | `roaster`, `coffee`, `drink` |
| `cmd/medewictl/batch.go` (new) | `batch` |
| `cmd/medewictl/recipe.go` (new) | `recipe` |
| `docs/decisions/0010-recipe-data-model.md` (new) | the decision record |

Each new file has a `_test.go` next to it.

---

### Task 1: The fresh schema and the refusal of an old database

**Files:**
- Create: `store/schema.go`, `store/schema_test.go`
- Modify: `store/store.go` (remove `schemaVersion`, `schemaV1`–`schemaV3`, `migrate`), `store/store_test.go` (remove the migration tests for versions 1→3 and the `schema_version = 99` test), `cmd/medewid/main.go:227` (the message)

**Interfaces:**
- Produces:
  - `var ErrOldSchema = errors.New("store: database of the old schema")`
  - `var ErrConflict = errors.New("store: conflict")`
  - `func constraintErr(err error) error`: maps a SQLite unique violation (extended result code 2067, and 1555 for a primary key) to `ErrConflict` and a foreign-key violation (787) to `ErrNotFound`; any other error is returned unchanged. Use `errors.As` with `*sqlite.Error` and its `Code()`.
  - `Open(path string) (*Store, error)` keeps its signature.

The schema is one constant `schema` in `store/schema.go`, applied in one transaction when `PRAGMA user_version` is 0 and the file has no tables; then `PRAGMA user_version = 1`. There is no `schema_version` table any more. `Open` decides in this order:

1. a table named `schema_version` exists → `ErrOldSchema` (wrapped with the path), nothing is written;
2. `user_version` is 1 → open;
3. `user_version` is 0 and `sqlite_master` has no tables → create;
4. anything else → `fmt.Errorf("store: unsupported schema version %d (want 1)", v)`.

The check for the old schema must run before any write, WAL switch included: open the file read-only for it (`?mode=ro`) when it exists, then reopen with the usual DSN.

```sql
CREATE TABLE brews (            -- as before
	id INTEGER PRIMARY KEY, started_at TEXT NOT NULL, ended_at TEXT, kind TEXT,
	duration_s REAL, peak_bar REAL, volume_ml REAL, notes TEXT NOT NULL DEFAULT ''
);
CREATE TABLE brew_points (      -- as before
	brew_id INTEGER NOT NULL REFERENCES brews(id), seq INTEGER NOT NULL, t_ms INTEGER NOT NULL,
	temp REAL, setpoint REAL, pressure REAL, flow REAL, heat REAL, PRIMARY KEY(brew_id, seq)
);
CREATE TABLE machine_release (id INTEGER PRIMARY KEY CHECK (id = 1), until TEXT NOT NULL);
CREATE TABLE apply (            -- as before
	id INTEGER PRIMARY KEY CHECK (id = 1), apply_id TEXT NOT NULL, state TEXT NOT NULL,
	old_image BLOB NOT NULL, new_image BLOB NOT NULL, doc BLOB NOT NULL, updated TEXT NOT NULL
);
CREATE TABLE roasters (
	id INTEGER PRIMARY KEY,
	name TEXT NOT NULL UNIQUE COLLATE NOCASE,
	location TEXT NOT NULL DEFAULT '', website TEXT NOT NULL DEFAULT '', notes TEXT NOT NULL DEFAULT ''
);
CREATE TABLE coffees (
	id INTEGER PRIMARY KEY,
	name TEXT NOT NULL COLLATE NOCASE,
	roaster_id INTEGER REFERENCES roasters(id),
	roasted_on TEXT, first_frozen_on TEXT,
	notes TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX coffees_name ON coffees (name, COALESCE(roaster_id, 0));
CREATE TABLE drinks (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE COLLATE NOCASE);
CREATE TABLE batches (
	id INTEGER PRIMARY KEY,
	coffee_id INTEGER NOT NULL REFERENCES coffees(id),
	opened_on TEXT NOT NULL,
	grams_in REAL, basket TEXT NOT NULL DEFAULT '',
	doses_frozen INTEGER, frozen_on TEXT, portioned_at TEXT,
	correction INTEGER NOT NULL DEFAULT 0,
	finished_at TEXT
);
CREATE TABLE recipes (
	id INTEGER PRIMARY KEY,
	batch_id INTEGER NOT NULL REFERENCES batches(id),
	drink_id INTEGER NOT NULL REFERENCES drinks(id),
	created_at TEXT NOT NULL,
	UNIQUE (batch_id, drink_id)
);
CREATE TABLE recipe_versions (
	id INTEGER PRIMARY KEY,
	recipe_id INTEGER NOT NULL REFERENCES recipes(id),
	seq INTEGER NOT NULL,
	created_at TEXT NOT NULL,
	temperature_c REAL NOT NULL, grind TEXT NOT NULL, target_out_g REAL NOT NULL,
	dose TEXT NOT NULL DEFAULT '', dose_volume_ml REAL,
	note TEXT NOT NULL DEFAULT '',
	UNIQUE (recipe_id, seq)
);
CREATE TRIGGER recipe_versions_fixed_update BEFORE UPDATE ON recipe_versions
	BEGIN SELECT RAISE(ABORT, 'a recipe version is never changed'); END;
CREATE TRIGGER recipe_versions_fixed_delete BEFORE DELETE ON recipe_versions
	BEGIN SELECT RAISE(ABORT, 'a recipe version is never deleted'); END;
```

Dates are `YYYY-MM-DD` text, times use the existing `ts()`.

- [ ] **Step 1: Write the failing tests** in `store/schema_test.go`

```go
func TestOpenFreshIsVersion1(t *testing.T)
// Open on a new path; PRAGMA user_version == 1; all nine tables exist; no table "schema_version".
// Close, Open again: no error, still 1.

func TestOpenRefusesOldSchema(t *testing.T)
// Build an old file with database/sql directly: CREATE TABLE schema_version (version INTEGER NOT NULL);
// INSERT 3; CREATE TABLE brews (id INTEGER PRIMARY KEY, started_at TEXT NOT NULL); one row; close.
// sum := sha256 of the file. Open(path): errors.Is(err, ErrOldSchema), err.Error() contains path.
// sha256 of the file == sum; no path+"-wal" and no path+"-shm" file exists.

func TestOpenRefusesUnknownVersion(t *testing.T)
// Fresh Open, close, set PRAGMA user_version = 7 by hand: Open fails, message contains
// "unsupported schema version 7 (want 1)".

func TestOpenRefusesForeignTables(t *testing.T)
// A file with user_version 0 and one table "other": Open fails with the unsupported-version error
// and creates no table.

func TestRecipeVersionsAreFixed(t *testing.T)
// Insert roaster-less coffee, batch, drink, recipe, version with raw SQL on s.db.
// UPDATE recipe_versions SET grind='x' fails with "never changed"; DELETE fails with "never deleted".

func TestConstraintErr(t *testing.T)
// Two drinks named "espresso" and "ESPRESSO" by raw INSERT: constraintErr(second error) is ErrConflict.
// A batch with coffee_id 999: constraintErr is ErrNotFound. constraintErr(io.EOF) == io.EOF.
```

- [ ] **Step 2: Run them, expect FAIL**

Run: `nix develop --command go test -race ./store/ -run 'TestOpen|TestRecipeVersionsAreFixed|TestConstraintErr' -v`
Expected: compile errors (`ErrOldSchema`, `constraintErr` undefined).

- [ ] **Step 3: Implement** `store/schema.go` as described; delete the old constants and `migrate` from `store/store.go`; delete the tests in `store/store_test.go` that exercise versions 1–3 and version 99.

- [ ] **Step 4: The message in medewid.** In `cmd/medewid/main.go`, when `errors.Is(err, store.ErrOldSchema)`, exit 1 with exactly this text (one line per sentence, `PATH` is the `--db` value):

```
medewid: PATH holds a database of the old schema, which this version does not read.
medewid has not changed the file and will not delete it.
If an apply is open in it, close it first with the previous medewid version (medewictl apply --status shows it).
Then move the file away and start medewid again: it creates a new, empty database.
```

Test in `cmd/medewid/main_test.go`: `TestOldDatabaseStops` builds the old file as above, runs the command with `--db` on it, asserts exit code 1, all four lines on stderr and the unchanged checksum.

- [ ] **Step 5: Run the package tests and the gate, expect PASS**

Run: `nix develop --command go test -race ./store/ ./cmd/medewid/` then `nix develop --command gate`

- [ ] **Step 6: Commit**: `feat(store)!: the schema starts again at version 1; an old database is refused`

---

### Task 2: Store: dates, roasters, coffees, drinks

**Files:**
- Create: `store/date.go`, `store/date_test.go`, `store/inventory.go`, `store/inventory_test.go`

**Interfaces:**
- Consumes: `constraintErr`, `ErrNotFound`, `ErrConflict`.
- Produces:

```go
// Date is a calendar day as "2006-01-02".
type Date string
func ParseDate(s string) (Date, error)   // refuses anything time.Parse("2006-01-02") refuses
func DateOf(t time.Time) Date            // t's own location
func (d Date) DaysUntil(o Date) int      // o - d in days; negative when o is earlier

type Roaster struct{ ID int64; Name, Location, Website, Notes string }
type Coffee struct {
	ID            int64
	Name          string
	RoasterID     *int64
	RoasterName   string // read only; "" without a roaster
	RoastedOn     *Date
	FirstFrozenOn *Date
	Notes         string
}
func (c Coffee) AgeAtFreezingDays() *int // nil unless both dates are set
type Drink struct{ ID int64; Name string }

func (s *Store) AddRoaster(ctx context.Context, r Roaster) (int64, error)
func (s *Store) UpdateRoaster(ctx context.Context, r Roaster) error
func (s *Store) Roasters(ctx context.Context) ([]Roaster, error)   // by name, without case
func (s *Store) AddCoffee(ctx context.Context, c Coffee) (int64, error)
func (s *Store) UpdateCoffee(ctx context.Context, c Coffee) error
func (s *Store) Coffees(ctx context.Context) ([]Coffee, error)     // newest id first
func (s *Store) AddDrink(ctx context.Context, name string) (int64, error)
func (s *Store) RenameDrink(ctx context.Context, id int64, name string) error
func (s *Store) Drinks(ctx context.Context) ([]Drink, error)       // by id
```

Every `Add…`/`Update…`/`Rename…` passes its error through `constraintErr`. An update of an unknown id returns `ErrNotFound`. Lists return an empty, non-nil slice when there are no rows. The store checks no text; that is the caller's job, as for notes.

- [ ] **Step 1: Write the failing tests**

```go
func TestParseDate(t *testing.T)
// "2026-11-03" ok; "2026-02-30", "03.11.2026", "2026-11-3", "" fail.
// Date("2026-11-03").DaysUntil("2026-11-24") == 21; the reverse == -21.

func TestRoasters(t *testing.T)
// Add {Name:"Roaster One", Location:"Sampletown", Website:"https://roaster.example"}; Roasters returns it.
// Add "roaster one" → ErrConflict. Update of id 99 → ErrNotFound. Update changes all four fields.
// Empty store: Roasters returns len 0 and != nil.

func TestCoffees(t *testing.T)
// Add "medium roast A" with the roaster, RoastedOn 2026-11-03, FirstFrozenOn 2026-11-24:
// Coffees()[0].RoasterName == "Roaster One", *AgeAtFreezingDays() == 21.
// Without FirstFrozenOn: AgeAtFreezingDays() == nil.
// Same name, same roaster → ErrConflict; same name, no roaster → ok; same name, no roaster again → ErrConflict.
// RoasterID 99 → ErrNotFound. Update to RoasterID nil clears RoasterName.

func TestDrinks(t *testing.T)
// Add "espresso", "cappuccino"; "Espresso" → ErrConflict; RenameDrink(1,"ristretto"); rename to
// "cappuccino" → ErrConflict; RenameDrink(99, "x") → ErrNotFound.
```

- [ ] **Step 2: Run, expect FAIL** — `nix develop --command go test -race ./store/ -run 'TestParseDate|TestRoasters|TestCoffees|TestDrinks' -v`
- [ ] **Step 3: Implement** `store/date.go` and `store/inventory.go`.
- [ ] **Step 4: Run, expect PASS**; then the gate.
- [ ] **Step 5: Commit**: `feat(store): roasters, coffees and drinks`

---

### Task 3: Store: batches

**Files:**
- Create: `store/batch.go`, `store/batch_test.go`

**Interfaces:**
- Consumes: Task 2's `Date`, `Coffee`, `AddCoffee`.
- Produces:

```go
type Batch struct {
	ID          int64
	CoffeeID    int64
	CoffeeName  string     // read only
	OpenedOn    Date
	GramsIn     *float64
	Basket      string
	DosesFrozen *int       // nil until portioned
	FrozenOn    *Date      // nil until portioned
	PortionedAt *time.Time // read only: when the portioning was entered
	Correction  int
	FinishedAt  *time.Time // read only
}
// DosesLeft is DosesFrozen + Correction; nil until the batch is portioned.
// (Slice 3 subtracts the shots linked after PortionedAt.)
func (b Batch) DosesLeft() *int

type Portion struct{ GramsIn float64; Basket string; Doses int; FrozenOn Date }

func (s *Store) AddBatch(ctx context.Context, coffeeID int64, openedOn Date) (int64, error)
func (s *Store) Batch(ctx context.Context, id int64) (Batch, error)
func (s *Store) Batches(ctx context.Context, includeFinished bool) ([]Batch, error) // newest id first
func (s *Store) UpdateBatch(ctx context.Context, b Batch) error
func (s *Store) PortionBatch(ctx context.Context, id int64, p Portion, at time.Time) error
func (s *Store) FinishBatch(ctx context.Context, id int64, at time.Time) error
func (s *Store) ReopenBatch(ctx context.Context, id int64) error
```

Rules:
- `UpdateBatch` writes `OpenedOn`, `GramsIn`, `Basket`, `Correction`, and for a portioned batch also `DosesFrozen` and `FrozenOn`. On a batch that is not portioned, a non-nil `DosesFrozen` or `FrozenOn` is `ErrConflict`. On a portioned batch, a nil `DosesFrozen`, `FrozenOn` or `GramsIn` is `ErrConflict`. It never changes `CoffeeID`, `PortionedAt` or `FinishedAt`.
- `PortionBatch` sets grams in, basket, doses, frozen-on and `portioned_at = at` in one transaction, and in the same transaction sets the coffee's `first_frozen_on` to `p.FrozenOn` when it is NULL. A batch that is already portioned or finished is `ErrConflict`.
- `FinishBatch` on a finished batch and `ReopenBatch` on an open one succeed and change nothing.

- [ ] **Step 1: Write the failing tests**

```go
func TestBatchBeforePortioning(t *testing.T)
// AddBatch(coffee, "2026-11-20"); Batch(id): GramsIn, DosesFrozen, FrozenOn, PortionedAt, FinishedAt nil,
// DosesLeft() == nil, CoffeeName == "medium roast A". AddBatch(99, …) → ErrNotFound.
// UpdateBatch with DosesFrozen set → ErrConflict. UpdateBatch with GramsIn 18.5 and Basket "18 g VST" ok.

func TestPortionBatch(t *testing.T)
// Coffee without FirstFrozenOn. PortionBatch(id, {18, "18 g VST", 16, "2026-11-24"}, at):
// batch has all four values and PortionedAt == at; *DosesLeft() == 16;
// the coffee's FirstFrozenOn is now 2026-11-24.
// A second batch of the same coffee portioned with FrozenOn 2026-12-10: the coffee keeps 2026-11-24.
// PortionBatch on the first batch again → ErrConflict.
// UpdateBatch Correction -2 → *DosesLeft() == 14. UpdateBatch with DosesFrozen nil → ErrConflict.

func TestFinishAndReopen(t *testing.T)
// Batches(false) lists the batch; FinishBatch; Batches(false) is empty and non-nil, Batches(true) has it
// with FinishedAt set. PortionBatch on a finished, unportioned batch → ErrConflict.
// ReopenBatch; Batches(false) lists it again. FinishBatch(99) → ErrNotFound.
```

- [ ] **Step 2: Run, expect FAIL** — `nix develop --command go test -race ./store/ -run 'Batch|Finish' -v`
- [ ] **Step 3: Implement** `store/batch.go`.
- [ ] **Step 4: Run, expect PASS**; then the gate.
- [ ] **Step 5: Commit**: `feat(store): batches with portioning and a dose count`

---

### Task 4: Store: recipes and versions

**Files:**
- Create: `store/recipe.go`, `store/recipe_test.go`

**Interfaces:**
- Consumes: Tasks 2 and 3.
- Produces:

```go
type RecipeVersion struct {
	ID           int64
	Seq          int       // 1 for the first version
	CreatedAt    time.Time
	TemperatureC float64
	Grind        string
	TargetOutG   float64
	Dose         string    // the machine dose's name; "" when not given
	DoseVolumeML *float64
	Note         string
}
type Recipe struct {
	ID, BatchID, DrinkID  int64
	CoffeeName, DrinkName string
	GramsIn               *float64 // the batch's
	DosesLeft             *int     // the batch's
	BatchFinished         bool
	CreatedAt             time.Time
	Current               RecipeVersion
}
// Ratio is Current.TargetOutG / GramsIn; nil without grams in.
func (r Recipe) Ratio() *float64

func (s *Store) AddRecipe(ctx context.Context, batchID, drinkID int64, v RecipeVersion, at time.Time) (int64, error)
func (s *Store) AddRecipeVersion(ctx context.Context, recipeID int64, v RecipeVersion, at time.Time) (RecipeVersion, error)
func (s *Store) Recipe(ctx context.Context, id int64) (Recipe, error)
func (s *Store) Recipes(ctx context.Context, includeFinished bool) ([]Recipe, error) // by coffee name, then drink name
func (s *Store) RecipeVersions(ctx context.Context, recipeID int64) ([]RecipeVersion, error) // newest first
```

Rules: `AddRecipe` stores the recipe and its version 1 in one transaction. A second recipe for the same batch and drink is `ErrConflict`; an unknown batch or drink is `ErrNotFound`. `AddRecipe` and `AddRecipeVersion` on a finished batch are `ErrConflict`. `ID`, `Seq` and `CreatedAt` of the `v` passed in are ignored; `Seq` is the recipe's highest plus one, taken inside the transaction. There is no function that changes or deletes a version.

- [ ] **Step 1: Write the failing tests**

```go
func TestAddRecipe(t *testing.T)
// Batch portioned with 18 g, drink "cappuccino". AddRecipe(b, d, {TemperatureC:92, Grind:"2.4",
// TargetOutG:45, Dose:"Dbl Espresso", DoseVolumeML:&62}, at). Recipe(id): Current.Seq == 1,
// Current.CreatedAt == at, CoffeeName, DrinkName set, *GramsIn == 18, *Ratio() == 2.5, *DosesLeft == 16.
// Same pair again → ErrConflict. Drink 99 → ErrNotFound. Batch 99 → ErrNotFound.
// A batch without grams in: Ratio() == nil.

func TestRecipeVersions(t *testing.T)
// AddRecipeVersion(id, {93, "2.2", 45, …, Note:"a bit sour"}, at2) returns Seq 2.
// Recipe(id).Current.Seq == 2 and Grind "2.2". RecipeVersions(id) has Seq 2, then Seq 1, and Seq 1
// still reads 92 and "2.4". RecipeVersions(99) → ErrNotFound. AddRecipeVersion(99, …) → ErrNotFound.

func TestRecipesOfFinishedBatches(t *testing.T)
// Two batches with one recipe each; finish one. Recipes(false) has one, Recipes(true) two with
// BatchFinished set on the right one. AddRecipeVersion on the finished one → ErrConflict.
// A new batch of the same coffee has no recipes: Recipes(false) still has one.
```

- [ ] **Step 2: Run, expect FAIL** — `nix develop --command go test -race ./store/ -run Recipe -v`
- [ ] **Step 3: Implement** `store/recipe.go`.
- [ ] **Step 4: Run, expect PASS**; then the gate.
- [ ] **Step 5: Commit**: `feat(store): recipes as lists of fixed versions`

---

### Task 5: API: checks, roasters, coffees, drinks

**Files:**
- Create: `daemon/validate.go`, `daemon/validate_test.go`, `daemon/api_inventory.go`, `daemon/api_inventory_test.go`
- Modify: `daemon/notes.go` (`validNote` calls `validText(text, maxNote)`), `daemon/api.go` (`a.inventoryRoutes(mux)` after `a.applyRoutes(mux)`; `maxBodyBytes` stays, these bodies fit)

**Interfaces:**
- Consumes: Task 2.
- Produces, in `daemon/validate.go`:

```go
const (maxName = 100; maxText = 200)
// validText: at most max bytes of valid UTF-8 on one line, no control characters, no U+2028/2029/FFFD.
func validText(s string, max int) bool
// cleanName trims outer white space; ok is false for an empty result or one validText(…, maxName) refuses.
func cleanName(s string) (name string, ok bool)
// inRange reports lo <= v <= hi; false for NaN.
func inRange(v, lo, hi float64) bool
// storeStatus maps store.ErrNotFound to 404, store.ErrConflict to 409, anything else to 500.
func storeStatus(err error) int
```

Routes and bodies (all JSON; every answer of a POST or PUT is the stored record; lists are arrays, `[]` when empty):

| Route | Body | Record |
|---|---|---|
| `GET /api/roasters`, `POST /api/roasters`, `PUT /api/roasters/{id}` | `name`, `location`, `website`, `notes` | body + `id` |
| `GET /api/coffees`, `POST /api/coffees`, `PUT /api/coffees/{id}` | `name`, `roaster_id` (number or null), `roasted_on`, `first_frozen_on` (`"YYYY-MM-DD"` or null), `notes` | body + `id`, `roaster_name`, `age_at_freezing_days` (number or null) |
| `GET /api/drinks`, `POST /api/drinks`, `PUT /api/drinks/{id}` | `name` | `id`, `name` |

A PUT replaces the whole record: a field left out is its empty value. Checks, each a 400 whose message names the JSON field: `name` through `cleanName`; `location`, `website`, `notes` through `validText(…, maxText)` after trimming; a date through `store.ParseDate`; `first_frozen_on` before `roasted_on` is refused ("first_frozen_on is before roasted_on"). An unknown `roaster_id` is 404 "roaster_id: no such roaster". A duplicate is 409 with a message that says which name exists already. A path id that is not a positive number is 400. Errors use the existing `writeErr`.

- [ ] **Step 1: Write the failing tests** (handler from `NewHandler(d, nil)` as in `daemon/api_test.go`; `apiDo` and `decode` exist there)

```go
func TestValidText(t *testing.T)
// "ok" true; 201 bytes false at max 200; "a\nb", "a\tb", "a b", "�" false; "" true.
// cleanName("  Espresso ") == ("Espresso", true); cleanName("   ") ok false.

func TestAPIRoasters(t *testing.T)
// GET on an empty store: 200 and body "[]\n".
// POST {"name":" Roaster One ","location":"Sampletown","website":"https://roaster.example"}: 200,
// record has id 1 and name "Roaster One". POST {"name":"roaster one"}: 409.
// POST {"name":""}: 400, error contains "name". PUT /api/roasters/1 {"name":"Roaster Uno"}: 200,
// location now "". PUT /api/roasters/9: 404. PUT /api/roasters/x: 400.
// POST with Content-Type text/plain: 415.

func TestAPICoffees(t *testing.T)
// POST {"name":"medium roast A","roaster_id":1,"roasted_on":"2026-11-03","first_frozen_on":"2026-11-24"}:
// roaster_name "Roaster One", age_at_freezing_days 21.
// roasted_on "2026-02-30": 400 naming roasted_on. first_frozen_on before roasted_on: 400.
// roaster_id 9: 404, error contains "roaster_id". roasted_on in 2030: 200.
// PUT with roaster_id null: roaster_name "", age stays when both dates are sent.

func TestAPIDrinks(t *testing.T)
// POST espresso, POST "Espresso " → 409; PUT /api/drinks/1 {"name":"ristretto"} → 200; GET lists it.
```

- [ ] **Step 2: Run, expect FAIL** — `nix develop --command go test -race ./daemon/ -run 'TestValidText|TestAPIRoasters|TestAPICoffees|TestAPIDrinks' -v`
- [ ] **Step 3: Implement.** The handlers call the store directly through `a.d.Store()`; they need no machine session and work while the machine is released.
- [ ] **Step 4: Run, expect PASS** (also `-run TestNote` and the existing note tests); then the gate.
- [ ] **Step 5: Commit**: `feat(daemon): API for roasters, coffees and drinks`

---

### Task 6: API: batches

**Files:**
- Create: `daemon/api_batch.go`, `daemon/api_batch_test.go`
- Modify: `daemon/api_inventory.go` (register the routes in `inventoryRoutes`)

**Interfaces:**
- Consumes: Task 3, Task 5's checks, the daemon's clock `d.tn.now()` for `portioned_at` and `finished_at`.
- Produces:

| Route | Body |
|---|---|
| `GET /api/batches` (`?all=1` includes finished ones) | |
| `POST /api/batches` | `coffee_id`, `opened_on` |
| `PUT /api/batches/{id}` | `opened_on`, `grams_in`, `basket`, `correction`, `doses_frozen`, `frozen_on` |
| `POST /api/batches/{id}/portion` | `grams_in`, `basket`, `doses`, `frozen_on` |
| `POST /api/batches/{id}/finish`, `POST /api/batches/{id}/reopen` | none (no content type needed) |

Record: `id`, `coffee_id`, `coffee_name`, `opened_on`, `grams_in`, `basket`, `doses_frozen`, `frozen_on`, `portioned_at`, `correction`, `finished_at`, `doses_left`; unset values are `null`.

Checks (400, naming the field): every date is required where the table lists it and goes through `store.ParseDate`; `grams_in` in 1–40; `doses` and `doses_frozen` in 1–500; `correction` in −500…500; `basket` through `validText(…, maxText)`, trimmed. `store.ErrConflict` is 409 with the reason: "the batch is already portioned", "the batch is finished", "portion the batch first" (for `doses_frozen` or `frozen_on` on an unportioned batch), "a portioned batch needs grams_in, doses_frozen and frozen_on".

- [ ] **Step 1: Write the failing tests**

```go
func TestAPIBatchLifecycle(t *testing.T)
// POST {"coffee_id":1,"opened_on":"2026-11-20"}: 200, doses_left null, grams_in null.
// POST …/portion {"grams_in":18,"basket":"18 g VST","doses":16,"frozen_on":"2026-11-24"}: 200,
// doses_left 16, portioned_at equals the test clock. GET /api/coffees: first_frozen_on "2026-11-24".
// portion again: 409 "already portioned".
// PUT with correction -2 (and the other fields as read): doses_left 14.
// POST …/finish: finished_at set; GET /api/batches: "[]"; GET /api/batches?all=1: one. reopen: listed again.

func TestAPIBatchChecks(t *testing.T)
// coffee_id 9: 404 naming coffee_id. opened_on missing: 400. grams_in 0 and 41: 400. doses 0: 400.
// PUT with doses_frozen on an unportioned batch: 409 "portion the batch first".
// PUT /api/batches/9: 404. portion of batch 9: 404.
```

- [ ] **Step 2: Run, expect FAIL** — `nix develop --command go test -race ./daemon/ -run TestAPIBatch -v`
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run, expect PASS**; then the gate.
- [ ] **Step 5: Commit**: `feat(daemon): API for batches`

---

### Task 7: API: recipes

**Files:**
- Create: `daemon/api_recipe.go`, `daemon/api_recipe_test.go`
- Modify: `daemon/api_inventory.go` (register the routes)

**Interfaces:**
- Consumes: Task 4, Task 5's checks, `d.tn.now()`.
- Produces:

| Route | Body |
|---|---|
| `GET /api/recipes` (`?all=1` includes recipes of finished batches) | |
| `POST /api/recipes` | `batch_id`, `drink_id`, `version` |
| `GET /api/recipes/{id}` | |
| `POST /api/recipes/{id}/versions` | a version |

A version body: `temperature_c`, `grind`, `target_out_g` (all required), `dose`, `dose_volume_ml` (number or null), `note`. A version record adds `id`, `seq`, `created_at`.

A recipe record: `id`, `batch_id`, `drink_id`, `coffee_name`, `drink_name`, `grams_in`, `doses_left`, `batch_finished`, `created_at`, `ratio` (number or null, rounded to two decimals), `current` (a version record). `GET /api/recipes/{id}` adds `versions`, newest first.

Checks (400, naming the field): `temperature_c` in 80–105; `target_out_g` in 1–200; `dose_volume_ml` in 1–999; `grind` not empty after trimming and `validText(…, maxName)`; `dose` `validText(…, maxName)`; `note` `validText(…, maxText)`. Unknown `batch_id` or `drink_id`: 404 naming the field (look the two up before the insert, so the message can say which). A second recipe for the pair: 409 "this batch has a recipe for this drink already (recipe N)". A finished batch: 409 "the batch is finished".

- [ ] **Step 1: Write the failing tests**

```go
func TestAPIRecipe(t *testing.T)
// POST {"batch_id":1,"drink_id":1,"version":{"temperature_c":92,"grind":"2.4","target_out_g":45,
// "dose":"Dbl Espresso","dose_volume_ml":62}}: 200, current.seq 1, ratio 2.5, grams_in 18, doses_left 16.
// Same again: 409, error contains "recipe 1".
// POST /api/recipes/1/versions {"temperature_c":93,"grind":"2.2","target_out_g":45,"note":"a bit sour"}:
// 200, seq 2. GET /api/recipes/1: current.seq 2, versions [seq 2, seq 1], versions[1].grind "2.4".
// GET /api/recipes: one entry without "versions". GET /api/recipes/9: 404.

func TestAPIRecipeChecks(t *testing.T)
// temperature_c 79.9 and 105.1: 400 naming temperature_c. grind "": 400. target_out_g 0: 400.
// dose_volume_ml 1000: 400. batch_id 9: 404 naming batch_id; drink_id 9: 404 naming drink_id.
// After POST /api/batches/1/finish: a new version is 409 "finished"; GET /api/recipes is "[]",
// GET /api/recipes?all=1 has it with batch_finished true.
// A batch without grams in: ratio null.
```

- [ ] **Step 2: Run, expect FAIL** — `nix develop --command go test -race ./daemon/ -run TestAPIRecipe -v`
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run, expect PASS**; then the gate.
- [ ] **Step 5: Commit**: `feat(daemon): API for recipes and their versions`

---

### Task 8: medewictl: roaster, coffee, drink

**Files:**
- Create: `cmd/medewictl/inventory.go`, `cmd/medewictl/inventory_test.go`
- Modify: `cmd/medewictl/main.go` (dispatch and `usage`)

**Interfaces:**
- Consumes: Task 5's routes; `env`, `config.client()`, `get`, `postJSON`, `do` in `main.go`.
- Produces, for Tasks 9 and 10:

```go
// recordMain is the entry of a record command, called from runEnv the way applyMain is:
//   if f, ok := recordCommands[sub]; ok { return f(cfg, rest, e) }
var recordCommands = map[string]func(cfg *config, args []string, e env) int{}
// putJSON is postJSON with PUT.
func putJSON(client *http.Client, url string, v any) (*http.Response, []byte, error)
// apiCall runs one request and decodes a 200 body into out (nil: ignore). For any other status it
// prints "medewictl: <the body's error text>" and returns exit code 1; a transport error is 1 too.
func apiCall(e env, client *http.Client, method, url string, body, out any) int
// dateArg reads a date option: "none" clears (nil), otherwise a systime timestamp
// ("2026-11-24", "today", "yesterday") reduced to its local day.
func dateArg(s string, now time.Time) (*string, error)
// idArg reads a positive record id.
func idArg(s string) (int64, error)
```

Commands (the first word after the command is the action; a missing or unknown action is a usage error, exit 2):

```
medewictl roaster list
medewictl roaster add NAME [--location CITY] [--website URL] [--notes TEXT]
medewictl roaster set ID [--name NAME] [--location CITY] [--website URL] [--notes TEXT]
medewictl coffee list
medewictl coffee add NAME [--roaster ID] [--roasted DATE] [--frozen DATE] [--notes TEXT]
medewictl coffee set ID [--name NAME] [--roaster ID|none] [--roasted DATE|none] [--frozen DATE|none] [--notes TEXT]
medewictl drink list
medewictl drink add NAME
medewictl drink rename ID NAME
```

`set` reads the list, takes the record with that id (unknown: exit 1, "no roaster 9"), overwrites the fields whose flags were given (`pflag`'s `Changed`), and PUTs the whole record. `set` with no flag given is a usage error and sends nothing. `add` and `set` print the stored record as one list line. List lines:

```
#1  Roaster One, Sampletown  https://roaster.example
#2  medium roast A (Roaster One)  roasted 2026-11-03, frozen 2026-11-24 (21 days old)
#1  espresso
```

Parts that are empty are left out with their separators. An empty list prints `no roasters` (`no coffees`, `no drinks`) and exits 0.

- [ ] **Step 1: Write the failing tests** against an `httptest` TLS server as `main_test.go` does (`exec(t, srv, args...)`); the fake server records method, path and body.

```go
func TestRoasterAdd(t *testing.T)
// "roaster","add","Roaster One","--location","Sampletown": POST /api/roasters with
// {"name":"Roaster One","location":"Sampletown","website":"","notes":""}; stdout "#1  Roaster One, Sampletown\n"; exit 0.

func TestCoffeeSetKeepsOtherFields(t *testing.T)
// Server lists coffee 2 with roaster 1 and both dates. "coffee","set","2","--frozen","2026-11-25":
// one GET, one PUT /api/coffees/2 whose body has first_frozen_on "2026-11-25" and still roaster_id 1,
// roasted_on "2026-11-03", the name and notes.
// "coffee","set","2","--roaster","none": PUT body has roaster_id null.
// "coffee","set","2": exit 2, no request at all. "coffee","set","9","--name","x": exit 1, stderr "no coffee 9".

func TestCoffeeDates(t *testing.T)
// e.now fixed at 2026-12-07 10:00 local: "--roasted","today" sends "2026-12-07"; "yesterday" "2026-12-06".
// "--roasted","03.11.2026": exit 2, stderr names --roasted, no request.

func TestListsAndErrors(t *testing.T)
// "drink","list" on [] prints "no drinks\n". Server answers 409 {"ok":false,"error":"the drink espresso exists already"}
// to "drink","add","espresso": exit 1, stderr "medewictl: the drink espresso exists already\n".
// "roaster": exit 2. "roaster","frobnicate": exit 2. "roaster","--help": exit 0.
```

- [ ] **Step 2: Run, expect FAIL** — `nix develop --command go test -race ./cmd/medewictl/ -run 'TestRoaster|TestCoffee|TestLists' -v`
- [ ] **Step 3: Implement**, and add the commands to `usage` in `main.go` in the style of the existing entries.
- [ ] **Step 4: Run, expect PASS** (`help_test.go` checks the usage text: extend it if it lists commands); then the gate.
- [ ] **Step 5: Commit**: `feat(medewictl): roaster, coffee and drink commands`

---

### Task 9: medewictl: batch

**Files:**
- Create: `cmd/medewictl/batch.go`, `cmd/medewictl/batch_test.go`
- Modify: `cmd/medewictl/main.go` (`usage`)

**Interfaces:**
- Consumes: Task 6's routes; Task 8's `recordCommands`, `apiCall`, `putJSON`, `dateArg`, `idArg`.

```
medewictl batch list [--all]
medewictl batch open COFFEE_ID [--opened DATE]            # default: today
medewictl batch portion ID --grams-in G --basket TEXT --doses N [--frozen DATE]   # default: today
medewictl batch set ID [--opened DATE] [--grams-in G] [--basket TEXT] [--doses N] [--frozen DATE]
medewictl batch correct ID --by=N                         # adds N (may be negative) to the correction
medewictl batch finish ID
medewictl batch reopen ID
```

`portion` needs `--grams-in`, `--basket` and `--doses` (missing: exit 2, naming the flag). `set` and `correct` read the batch from `GET /api/batches?all=1` and PUT the whole record; `correct --by=0` and `set` without flags are usage errors. Every command prints the batch as its list line:

```
#3  medium roast A  opened 2026-11-20  18.0 g in, 18 g VST  frozen 2026-11-24  doses left: 14 (16 frozen, -2 corrected)
#4  dark roast B  opened 2026-12-05  not portioned
#2  dark roast B  opened 2026-10-02  18.0 g in  finished 2026-11-30
```

`(… corrected)` appears only for a correction other than 0. An empty list prints `no open batches` (`no batches` with `--all`).

- [ ] **Step 1: Write the failing tests**

```go
func TestBatchOpenAndPortion(t *testing.T)
// now = 2026-12-07 local. "batch","open","1": POST /api/batches {"coffee_id":1,"opened_on":"2026-12-07"}.
// "batch","portion","3","--grams-in","18","--basket","18 g VST","--doses","16": POST /api/batches/3/portion
// {"grams_in":18,"basket":"18 g VST","doses":16,"frozen_on":"2026-12-07"}; stdout is the list line with
// "doses left: 16 (16 frozen)". Without --doses: exit 2, stderr names --doses, no request.

func TestBatchCorrect(t *testing.T)
// Server lists batch 3 with correction -1. "batch","correct","3","--by=-1": PUT body correction -2 and the
// other five fields as listed. "--by=0": exit 2. "batch","correct","9","--by=1": exit 1 "no batch 9".

func TestBatchList(t *testing.T)
// The three lines above from three records; "batch","list" requests /api/batches, "--all" /api/batches?all=1.
// [] prints "no open batches\n".
```

- [ ] **Step 2: Run, expect FAIL** — `nix develop --command go test -race ./cmd/medewictl/ -run TestBatch -v`
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run, expect PASS**; then the gate.
- [ ] **Step 5: Commit**: `feat(medewictl): batch commands`

---

### Task 10: medewictl: recipe

**Files:**
- Create: `cmd/medewictl/recipe.go`, `cmd/medewictl/recipe_test.go`
- Modify: `cmd/medewictl/main.go` (`usage`)

**Interfaces:**
- Consumes: Task 7's routes; Task 8's helpers.

```
medewictl recipe [list] [--all]
medewictl recipe add --batch ID --drink ID --temp C --grind TEXT --out G [--dose NAME] [--dose-ml ML] [--note TEXT]
medewictl recipe set ID [--temp C] [--grind TEXT] [--out G] [--dose NAME] [--dose-ml ML|none] [--note TEXT]
medewictl recipe show ID
```

`recipe` alone is `recipe list`. `add` needs its five required flags. `set` adds a version: it reads `GET /api/recipes/{id}`, takes the current version, overwrites the fields whose flags were given and posts it to `/versions`. The note is never carried over: it is the given `--note` or empty. `set` with no flag other than `--note` is a usage error ("recipe set changes nothing").

The list, per recipe (compare the sketch in the spec; the default marker and the profile come in later slices):

```
#1  medium roast A / cappuccino   18.0 g in  grind 2.4
    92.0 °C, 45 g out (1:2.5), Dbl Espresso 62 ml
    doses left: 14
```

Without grams in, `g in` and `(1:…)` are left out; without a dose, the dose part; without a portioning, `doses left: not portioned`. `show` prints the same three lines, then one line per version, newest first:

```
    v2  2026-12-07 08:10  93.0 °C, grind 2.2, 45 g out, Dbl Espresso 62 ml  — a bit sour
    v1  2026-12-05 07:02  92.0 °C, grind 2.4, 45 g out, Dbl Espresso 62 ml
```

Times are local. An empty list prints `no recipes`.

- [ ] **Step 1: Write the failing tests**

```go
func TestRecipeAdd(t *testing.T)
// "recipe","add","--batch","3","--drink","1","--temp","92","--grind","2.4","--out","45","--dose","Dbl Espresso",
// "--dose-ml","62": POST /api/recipes {"batch_id":3,"drink_id":1,"version":{"temperature_c":92,"grind":"2.4",
// "target_out_g":45,"dose":"Dbl Espresso","dose_volume_ml":62,"note":""}}; stdout is the three list lines.
// Without --grind: exit 2 naming --grind, no request.

func TestRecipeSetAddsAVersion(t *testing.T)
// Server: recipe 1, current as above with note "first try". "recipe","set","1","--grind","2.2","--note","a bit sour":
// POST /api/recipes/1/versions with grind "2.2", note "a bit sour", and temperature 92, target 45, dose and
// dose_volume_ml 62 carried over. "recipe","set","1","--temp","93": the posted note is "".
// "recipe","set","1","--dose-ml","none": dose_volume_ml null. "recipe","set","1","--note","x": exit 2, no POST.

func TestRecipeListAndShow(t *testing.T)
// "recipe" and "recipe","list" both GET /api/recipes and print the three lines; a recipe without grams_in
// prints "#2  dark roast B / espresso   grind 1.9" and "89.0 °C, 32 g out, Espresso 41 ml" and
// "doses left: not portioned". "recipe","show","1" prints the v2 line before the v1 line, v2 ending in "— a bit sour".
// [] prints "no recipes\n".
```

- [ ] **Step 2: Run, expect FAIL** — `nix develop --command go test -race ./cmd/medewictl/ -run TestRecipe -v`
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run, expect PASS**; then the gate.
- [ ] **Step 5: Commit**: `feat(medewictl): recipe commands`

---

### Task 11: Decision record and docs

**Files:**
- Create: `docs/decisions/0010-recipe-data-model.md`
- Modify: `docs/decisions/README.md` (the table), `docs/architecture.md` (the store's tables, the new routes, the build order), `docs/use-cases.md` (a status paragraph under UC3 and UC10), `docs/deployment.md` (the old database: what medewid prints and what the operator does), `README.md` (the new commands), `CLAUDE.md` ("What this is": recipes and inventory exist; recipe execution is still to come)

No test cycle; the gate still runs.

- [ ] **Step 1: Write `0010-recipe-data-model.md`** in the form of the other records (date, status accepted, context → decision → consequences). The decision, from the spec:
  1. A recipe belongs to one batch (one portioning of a coffee) and one drink; a new batch starts without recipes.
  2. A recipe is a list of versions; a version is never changed, and a shot will point at a version.
  3. A profile is fixed once stored and is kept as decoded fields only; the library holds more profiles than the machine has slots.
  4. medewi's recipe is the truth; the machine holds a loaded copy, and medewi records what the machine reported next to what the recipe says.
  5. The roaster is its own record; the first freeze date belongs to the coffee, the day of weighing and freezing to the batch.
  6. The database started again at version 1 without a migration.
  Context names decision 0007, which left the model open. Consequences: the five slices and what each adds; the mapping session before slice 2; issue #114 for "was the machine at temperature".
- [ ] **Step 2: Update the other documents.** `docs/deployment.md` gets the four-line message of Task 1 and the steps: stop medewid, check `medewictl apply --status` with the old version, move the file, start.
- [ ] **Step 3: Run the gate**, then `nix flake check -L` (the full gate before the push).
- [ ] **Step 4: Commit**: `docs: decision 0010 and the docs for the recipe store`
