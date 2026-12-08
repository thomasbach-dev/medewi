# The export (slice 4) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `medewictl export` writes one JSON document with coffees, batches, recipes, every version, the linked shots and the profiles they refer to, which an agent can read without the schema at hand.

**Architecture:** The store gets two read queries. The daemon builds the document from the store's records in one function (`buildExport`) and serves it at `GET /api/export`. `medewictl export` fetches it and writes it indented to stdout or a file. Nothing is written to the database, and nothing in this slice talks to the machine.

**Tech Stack:** Go, `modernc.org/sqlite` (pure Go), `net/http`, `encoding/json`, `spf13/pflag`, the repo's `systime`.

**Spec:** [docs/superpowers/specs/2026-12-06-recipe-data-model-design.md](../specs/2026-12-06-recipe-data-model-design.md), section "Export", the coffee's age at freezing in "Coffee", and slice 4 of "Slices". The panel is slice 5; do not build it.

## Global Constraints

- Pure Go, no cgo. TDD: the failing test first. Conventional commits.
- Before every commit: `nix develop --command gate`. Before the push: `nix flake check -L`. `git add` new files first, the flake only sees tracked files.
- Commit with `git -c commit.gpgsign=false commit`, and end every message with the two trailer lines the session gives (`Co-Authored-By:` and `Claude-Session:`).
- Work on the branch `feat/recipe-export`; one rebased, merge-free PR.
- No bytes to the machine. No test and no agent contacts the real machine. The hard rules in `CLAUDE.md` do not change.
- The export only reads. No schema change: the database stays at version 3.
- JSON only. Field names carry their units (`_g`, `_ml`, `_s`, `_ms`, `_c`, `_bar`, `_days`, `_percent`, `_ml_per_s`). A value that is not known is `null`, never 0 or "". A list is `[]` when empty, never `null`.
- Times are RFC 3339 in UTC; days are `YYYY-MM-DD`.
- Coffees, roasters, labels and people in tests are invented ("medium roast A", "dark roast B", "TEST A"). Personas stay "barista" and "regular". No value from a real dump.
- Checks on input live in the daemon, not in `store/`. A 400 names the field, a 404 names the field of the unknown id.
- `medewictl` follows [docs/cli-conventions.md](../../cli-conventions.md): pflag long options, `--since/-s` and `--until/-u` through `systime`, exit codes 0/1/2, errors on stderr as `medewictl: message`.

## Fixed values

- **Format mark:** `"format": "medewi-export/1"`.
- **The `about` text**, verbatim, one string:
  `One coffee is one bag. A batch is one portioning of it into frozen doses. A recipe is one drink from one batch; a change after tasting adds a version, and no version is ever edited. Each shot sits under the version it is linked to. Field names carry their units. null means not known. A profile is referred to by profile_id and listed once under profiles; its fields are what the machine held in the slot. deviation compares what the machine reported at pump start with the version: same, differs or unknown.`
- **Curve columns**, in this order: `t_ms`, `temperature_c`, `setpoint_c`, `pressure_bar`, `flow_ml_per_s`, `heater_percent`.
- **Ratios** are grams out per gram in, rounded to 2 decimals.
- **Filters:** at most one of coffee, batch, recipe. `since` and `until` are inclusive and compare with a shot's start and a version's creation time.
- **The curve is not thinned out.** (The design leaves it to the builder; a shot is about 120 rows.)

## The document

```json
{
  "format": "medewi-export/1",
  "exported_at": "2026-12-08T10:00:00Z",
  "about": "…",
  "filter": {"coffee_id": null, "batch_id": null, "recipe_id": null, "since": null, "until": null, "curves": false},
  "shots_not_linked": 2,
  "coffees": [{
    "id": 1, "name": "medium roast A",
    "roaster": {"name": "roaster A", "location": "", "website": "", "notes": ""},
    "roasted_on": "2026-11-01", "first_frozen_on": "2026-11-15", "age_at_freezing_days": 14, "notes": "",
    "batches": [{
      "id": 1, "opened_on": "2026-11-20", "frozen_on": "2026-11-21", "portioned_at": "2026-11-21T09:00:00Z",
      "grams_in_g": 18, "basket": "18 g", "doses_frozen": 12, "doses_correction": 0, "doses_left": 9,
      "finished_at": null,
      "recipes": [{
        "id": 1, "drink": "cappuccino", "created_at": "…", "is_default": true,
        "versions": [{
          "id": 1, "seq": 1, "created_at": "…", "is_current": false,
          "profile_id": 3, "profile_name": "soak", "temperature_c": 92, "grind": "2.4",
          "target_out_g": 45, "ratio_out_per_in": 2.5,
          "machine_dose": "Dbl Espresso", "machine_dose_volume_ml": 62, "note": "first try",
          "shots": [{
            "id": 412, "started_at": "…", "kind": "shot", "duration_s": 31.2, "volume_ml": 61,
            "peak_pressure_bar": 9.1,
            "grams_in_g": 18, "grams_in_source": "batch", "grams_out_g": 44, "ratio_out_per_in": 2.44,
            "note": "a bit sour", "link": "default",
            "reported": {"profile_label": "soak", "setpoint_c": 92, "profile_id": 3},
            "deviation": {"profile": "same", "temperature": "same"},
            "curve": {"columns": ["t_ms", "…"], "rows": [[0, 92.1, 92, 0.4, 0, 12]]}
          }]
        }]
      }]
    }]
  }],
  "profiles": [{"id": 3, "name": "soak", "label": "soak", "origin": "machine-read", "created_at": "…",
                "archived_at": null, "made_from_id": null, "fields": {"pi": [], "shot": []}}]
}
```

Rules:

- `roaster` is `null` for a coffee without one.
- Versions and shots are listed oldest first, so that the journal reads from top to bottom. Coffees by name, batches by opening day then id, recipes by drink name.
- `grams_in_g` of a shot is the shot's own value, else the batch's; `grams_in_source` is `"shot"`, `"batch"` or `null`.
- `ratio_out_per_in` of a version is target out by the batch's grams in; of a shot, grams out by its `grams_in_g`. `null` when one of the two is missing.
- `curve` is left out of the JSON unless curves were asked for. A masked value in a row is `null`.
- `profiles` holds every profile that a listed version or a listed shot's `reported.profile_id` refers to, archived ones too, once each, ordered by id. `fields` is the stored JSON as it is.
- `shots_not_linked` counts the shots in the time range that medewi examined and that are linked to no recipe. They are not in the document.
- **What a filter keeps.** Without a filter: every coffee, batch (finished ones too) and recipe, also empty ones. With coffee, batch or recipe: only that chain. With `since` or `until`: only the shots in the range; a recipe stays when it has a shot in the range or a version created in the range, with all of its versions; a batch without a kept recipe and a coffee without a kept batch are dropped.

## Review Focus

1. **Nothing to export:** an empty database, or a range in which nothing happened. The answer is a valid document with `"coffees": []` and `"profiles": []`, and `medewictl export` exits 0. (Tasks 2, 3)
2. **Missing values:** a batch that is not portioned (no grams in, no doses), a version from before profiles, a shot with an unknown volume, a masked setpoint at pump start, a masked curve value. Each is `null`, no ratio is computed from it, and nothing is 0. (Task 2)
3. **A profile that left the lists:** an archived profile under an old version, and a profile that only a shot's `reported` names. Both are under `profiles`. (Task 2)
4. **The range's edges:** a shot that started exactly at `since` or `until` is in; a recipe whose only event in the range is a new version is kept with no shots; a shot moved to another recipe is under the version it is linked to now, once. (Tasks 1, 2)
5. **Wrong input:** two of coffee, batch and recipe at once; an id that does not exist; `since` after `until`; a value that is no time. The daemon answers 400 or 404 with the field named, and `medewictl export` exits 2 for what it can see itself and 1 for what the daemon refuses. (Tasks 2, 3)

## File Structure

| File | Responsibility |
|---|---|
| `store/export.go` (new) | the linked brews of a time range; the count of unlinked shots |
| `daemon/export.go` (new) | the document's types and `buildExport` |
| `daemon/api_export.go` (new) | `GET /api/export`: the filter from the query, the errors |
| `daemon/api.go` (modify) | register the route |
| `cmd/medewictl/export.go` (new) | `medewictl export` |
| `cmd/medewictl/main.go` (modify) | the usage text |
| docs (modify) | `architecture.md`, `use-cases.md` (UC6), `decisions/0010`, `README.md`, `CLAUDE.md` |

Each new Go file has a `_test.go` next to it.

---

### Task 1: The store's two queries

**Files:**
- Create: `store/export.go`, `store/export_test.go`

**Interfaces:**
- Consumes: `brewSelect`, `scanBrew`, `ts` (`store/store.go`); the helpers of `store/link_test.go` for recipes and linked brews.
- Produces:
  - `func (s *Store) LinkedBrews(ctx context.Context, since, until *time.Time) ([]Brew, error)`: every brew with a recipe version, started at or after `since` and at or before `until` (a nil bound is open), oldest first, no limit.
  - `func (s *Store) CountUnlinkedShots(ctx context.Context, since, until *time.Time) (int, error)`: the brews in the same range with `link_checked_at IS NOT NULL AND recipe_version_id IS NULL`.

- [ ] **Step 1: Write the failing tests** in `store/export_test.go`:
  - `TestLinkedBrews`: three shots linked by default at 10:00, 11:00 and 12:00, one flush, one shot closed with no default. No bounds: the three linked ones, oldest first, with `RecipeID`, `VersionID` and `VersionSeq` set. `since` 11:00 and `until` 11:00: exactly the second. `since` 12:00:01: none, and the result has length 0.
  - `TestLinkedBrewsMoved`: a shot moved to another recipe is listed once, with the new recipe's id.
  - `TestCountUnlinkedShots`: with the brews of the first test the count is 1; the flush does not count; after `MoveBrew(ctx, id, nil)` of a linked shot it is 2; a range that leaves the unlinked shot out gives 0.
- [ ] **Step 2: Run them:** `nix develop --command go test ./store/ -run 'TestLinkedBrews|TestCountUnlinkedShots'`. Expected: they do not compile.
- [ ] **Step 3: Implement both** in `store/export.go`, with the range clauses as in `BrewsBetween`.
- [ ] **Step 4: Run the tests again.** Expected: PASS.
- [ ] **Step 5: Gate and commit:** `feat(store): linked brews of a range and the count of unlinked shots`.

### Task 2: The document and its route

**Files:**
- Create: `daemon/export.go`, `daemon/export_test.go`, `daemon/api_export.go`, `daemon/api_export_test.go`
- Modify: `daemon/api.go` (call `a.exportRoutes(mux)` next to the other route groups)

**Interfaces:**
- Consumes: Task 1's two functions; `Store.Coffees`, `Roasters`, `Batches(ctx, true)`, `Recipes(ctx, true)`, `RecipeVersions` (newest first: reverse it), `Choice`, `Points`, `Profile`; `store.Compare`, `matchJSON`, `timeParam`, `writeJSON`, `writeErr`, `fieldErr`.
- Produces:
  - `type exportFilter struct { CoffeeID, BatchID, RecipeID *int64; Since, Until *time.Time; Curves bool }`, with the JSON tags of `filter` above.
  - `func buildExport(ctx context.Context, st *store.Store, f exportFilter, now time.Time) (exportDoc, error)`. An id in `f` that does not exist gives `*unknownIDError{Field string}` with `Field` one of `coffee`, `batch`, `recipe`.
  - `GET /api/export` with the query parameters `coffee`, `batch`, `recipe` (ids), `since`, `until` (RFC 3339, read with `timeParam`), `curve` (`1` or `true`). 200 with the document. 400: more than one of the three ids (field `coffee`, `batch` or `recipe`: name the second one given), an id that is no positive number, `since` after `until` (field `since`), a `curve` value other than `1`, `true`, `0`, `false` or none. 404: an unknown id, the field named.
  - The JSON types `exportDoc`, `exportCoffee`, `exportRoaster`, `exportBatch`, `exportRecipe`, `exportVersion`, `exportShot`, `exportReported`, `exportDeviation`, `exportCurve`, `exportProfile`, with exactly the field names of "The document". `exportShot.Curve` is `*exportCurve` with `omitempty`; `exportCurve.Rows` is `[][]*float64` with `t_ms` as a float.

- [ ] **Step 1: Write the failing tests** in `daemon/export_test.go`, on a store filled through the store's own functions (the helpers of `daemon/link_test.go`), with a fixed `now`:
  - `TestExportEmpty`: an empty store gives `format` `medewi-export/1`, `exported_at` = `now`, the `about` text, and after `json.Marshal` the document contains `"coffees":[]` and `"profiles":[]`.
  - `TestExportChain`: one roaster, one coffee with roast day 2026-11-01 and first freeze 2026-11-15, one portioned batch (18 g, 12 doses), one recipe with two versions, one shot under each with grams out 44 on the first. Assert: `age_at_freezing_days` 14; versions in order seq 1, 2 with `is_current` false, true; the version's `ratio_out_per_in` 2.5 for 45 g out; the first shot's `grams_in_g` 18, `grams_in_source` `"batch"`, `ratio_out_per_in` 2.44; `doses_left` 10; `is_default` true after `SetDefault`; both shots' `deviation` values; the marshalled document has no `"curve"` key.
  - `TestExportMissingValues`: a batch not portioned, a version stored without a profile, a shot with `VolumeML` nil and a masked reported setpoint. Assert in the marshalled JSON: `"grams_in_g":null`, `"doses_left":null`, `"profile_id":null`, `"volume_ml":null`, `"setpoint_c":null`, both ratios `null`, `"grams_in_source":null`, deviation temperature `"unknown"`.
  - `TestExportOwnGramsIn`: a shot with its own grams in 17.5 and grams out 35 on a batch of 18 g: `grams_in_g` 17.5, source `"shot"`, ratio 2.
  - `TestExportProfiles`: a version with profile A, later archived; a shot whose reported profile is B, which no version names. `profiles` holds A and B once each, ordered by id, A with `archived_at` set, `fields` equal to the stored JSON.
  - `TestExportFilters`: two coffees, the first with two batches, each batch with a recipe and a shot. `CoffeeID`: only that coffee, both batches. `BatchID`: its coffee with that batch alone. `RecipeID`: one coffee, one batch, one recipe. An unknown id in each of the three: `*unknownIDError` with the field.
  - `TestExportRange`: shots at 10:00, 11:00, 12:00 on recipe 1; recipe 2 (another batch of another coffee) has no shot and a second version at 11:30; recipe 3 has nothing in the range. `Since` 11:00, `Until` 12:00: recipe 1 with the shots of 11:00 and 12:00 and all its versions; recipe 2 with both versions and `"shots":[]`; recipe 3's coffee is gone. `shots_not_linked` counts only the range.
  - `TestExportCurves`: `Curves` true and a shot with two points, the second with a masked pressure: `columns` as fixed above, two rows, the first value of a row is `t_ms`, the masked value is `null`.
- [ ] **Step 2: Run them.** Expected: they do not compile.
- [ ] **Step 3: Implement the types and `buildExport`** in `daemon/export.go`. Read the lists once each (coffees, roasters, batches, recipes, the linked brews of the range, the choice), group in memory, then apply "What a filter keeps". Profiles are read one by one for the ids collected.
- [ ] **Step 4: Run the tests again.** Expected: PASS.
- [ ] **Step 5: Write the failing route tests** in `daemon/api_export_test.go`, with the API test helpers of `daemon/api_test.go`:
  - `TestAPIExport`: 200, `Content-Type` JSON, `format` as fixed, `filter.batch_id` echoes `?batch=1`, `filter.curves` true for `?curve=1`.
  - `TestAPIExportRefusals`, as a table: `?coffee=1&batch=1` → 400 naming `batch`; `?recipe=x` → 400 naming `recipe`; `?recipe=99` → 404 naming `recipe`; `?since=2026-12-02T00:00:00Z&until=2026-12-01T00:00:00Z` → 400 naming `since`; `?since=yesterday` → 400; `?curve=maybe` → 400 naming `curve`.
- [ ] **Step 6: Implement the handler and register the route.** A store error is logged and answered with 500 `store error`, as the other handlers do.
- [ ] **Step 7: Run the daemon tests.** Expected: PASS.
- [ ] **Step 8: Gate and commit:** `feat(daemon): the export document and GET /api/export`.

### Task 3: `medewictl export`

**Files:**
- Create: `cmd/medewictl/export.go`, `cmd/medewictl/export_test.go`
- Modify: `cmd/medewictl/main.go` (the usage text: one line for `export`)

**Interfaces:**
- Consumes: `GET /api/export` (Task 2); `recordCommands`, `newAction`, `timeOpt`, `get`, `writeAtomic` and the test server helpers of the other `cmd/medewictl/*_test.go` files.
- Produces: `medewictl export [--coffee ID | --batch ID | --recipe ID] [--since T] [--until T] [--curve] [--output FILE]`.
  - It prints the daemon's document indented with two spaces and a final newline: to stdout, or with `--output/-o FILE` to that file through `writeAtomic`, and then one line `wrote FILE` to stdout.
  - `--since/-s` and `--until/-u` take the `systime` forms and are sent as RFC 3339.
  - Exit 2 with a usage message: two of `--coffee`, `--batch`, `--recipe`; an id that is no positive number; a time `systime` cannot read; an extra argument. Exit 1: the daemon's refusal (its error text after `medewictl: `), a transport error, a file that cannot be written.

- [ ] **Step 1: Write the failing tests** in `cmd/medewictl/export_test.go`, against an `httptest` server that records the query and answers `{"format":"medewi-export/1","coffees":[]}`:
  - `TestExportStdout`: exit 0; stdout is the indented document, ends in one newline, and decodes to the same JSON; the query is empty.
  - `TestExportQuery`: `export --batch 3 --since 2026-12-01 --until 2026-12-02 --curve` sends `batch=3`, `curve=1`, and `since`/`until` as RFC 3339 of the local midnights.
  - `TestExportOutput`: `--output` into `t.TempDir()`: the file holds the indented document, stdout is `wrote ` + the path.
  - `TestExportUsage`, as a table, each exit 2 and no request sent: `--coffee 1 --batch 2`; `--recipe 0`; `--since nonsense`; `export extra`.
  - `TestExportRefused`: the server answers 404 `{"error":"recipe: no such recipe"}`: exit 1, stderr `medewictl: recipe: no such recipe`, nothing on stdout.
- [ ] **Step 2: Run them.** Expected: they do not compile.
- [ ] **Step 3: Implement the command** and add the usage line.
- [ ] **Step 4: Run the tests again.** Expected: PASS.
- [ ] **Step 5: Gate and commit:** `feat(medewictl): export`.

### Task 4: Docs

**Files:**
- Modify: `docs/architecture.md` (the export is JSON from `GET /api/export`, no longer "text export" to come; the phase list), `docs/use-cases.md` (UC6: a status paragraph with the loop: `medewictl export`, discuss, `medewictl recipe set` adds the version), `docs/decisions/0010-recipe-data-model.md` (one entry: the document's shape, what a filter keeps, that the curve is not thinned out, that unlinked shots are only counted), `README.md` (the command with one example per filter), `CLAUDE.md` ("What this is": the export exists, the panel is still to come).

- [ ] **Step 1: Write the changes.** The example in the README uses invented names only.
- [ ] **Step 2: Check** that `grep -rn "export" docs/architecture.md CLAUDE.md README.md` shows no "still to come" for the export.
- [ ] **Step 3: Gate and commit:** `docs: the export`.
