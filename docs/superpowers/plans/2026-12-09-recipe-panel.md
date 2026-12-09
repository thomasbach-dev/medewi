# The Recipe Panel Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The panel shows recipes and shots on the phone: a regular's view (pick a drink, see the steps) and a barista's view (last shot, recipes, today's shots, machine), with an "adjust" form that adds a recipe version, and a description on each recipe.

**Architecture:** medewid renders the panel with `html/template`; htmx (one file, pinned by the flake) swaps parts of the page in place and polls them. The panel's handlers live in package `daemon` next to the JSON API and call the same store and daemon functions; the JSON API only gains the description. Pure functions build what a screen shows from store values, so the rules are tested without HTTP.

**Tech Stack:** Go (`html/template`, `embed`, `net/http`), htmx 4.0.2 fetched and pinned by the flake (the plan first said 2.x; changed before the merge), SQLite through the existing `store`. No new Go dependency.

**Spec:** [docs/superpowers/specs/2026-12-09-recipe-panel-design.md](../specs/2026-12-09-recipe-panel-design.md). It builds on [the recipe data model design](../specs/2026-12-06-recipe-data-model-design.md) and [decision 0010](../../decisions/0010-recipe-data-model.md).

## Global Constraints

- The hard rules of `CLAUDE.md` hold. No new machine command, nothing to port 2323, no contact with the real machine. The panel offers no release button.
- The panel has no field that sets a temperature. It shows temperatures.
- Pure Go, no cgo, no new Go dependency. Tests read HTML with `strings` and stable markers (`id="…"`, `data-…`), not with a parser.
- The panel loads nothing from another host. Templates and `panel.css` contain no `http://` and no `https://`.
- Every panel route that changes something is a `POST` under `/panel/`, inside `NewHandler`'s `http.NewCrossOriginProtection()` wrapper.
- A panel `POST` answers 200 with the re-rendered part. A refused input (bad number, finished batch, stale version) shows a message in `<p class="msg" role="alert">` inside that part and changes nothing. Unknown ids answer 404, a malformed request 400.
- Request bodies are read with `http.MaxBytesReader(w, r.Body, maxBodyBytes)` and `r.ParseForm()`.
- Numbers typed on the panel accept a comma or a point as the decimal mark ("45,5" and "45.5").
- Text limits are the API's: `validNote` for a shot's note, `cleanName` for the grind setting, `validText(…, maxText)` for a version's note, `validText(…, maxDescription)` with `maxDescription = 80` for the description. Weight ranges are the API's `minGrams`…`maxGramsOut`; target out is 1 to 200.
- Time comes from `a.d.tn.now()`. "Today" starts at midnight in that time's location.
- The view cookie is `medewi_view`, value `regular` or `barista`, `Path=/`, `Max-Age` one year, `SameSite=Lax`. No cookie, or another value, means `regular`.
- UI texts are English. The regular's screens use these exact texts: "What are you making?", "the usual", "from the freezer", "coffee" (batch not portioned), "grinder", "press on the machine", "not this one", "ready", "heating", "asleep", "Wake up".
- Names in tests and fixtures are invented ("medium roast A", "dark roast B", "soak", "DARK"). No real names, no values from a real machine.
- Before every commit: `nix develop --command gate`. Commit with `git -c commit.gpgsign=false commit`; messages are conventional commits and end with the two trailer lines the session uses. New files are `git add`ed before the gate (the flake sees only tracked files).
- One branch, `feat/recipe-panel`, continuing from `docs/recipe-panel-design` (the design and this plan ride in the same PR).

## Review Focus

1. **Typed input and the 2 s refresh.** A part that holds a focused or changed field is not replaced. Pinned by the `hx-trigger` filter test in Task 3 and by the run by hand in Task 8.
2. **A decimal comma.** A German phone's decimal keypad types "45,5". Pinned by `TestPanelNumber` (Task 3) and used by Tasks 6 and 7.
3. **A form post from another site.** Pinned by `TestPanelRefusesCrossOrigin` (Task 3).
4. **The state moved under the page.** A tap on a recipe whose batch was finished meanwhile, a save on a shot that is a flush, an "adjust" save after another version was added, a double tap on "Save version": a message, no 500, nothing or exactly one thing stored. Pinned in Tasks 4, 6 and 7.
5. **Text from the database in HTML.** A coffee named `<b>x</b>` or a note with a quote must come out escaped. Pinned by `TestPanelEscapes` (Task 5).

## File Structure

- `store/schema.go`, `store/recipe.go`: schema version 4, `Recipe.Description`, `SetRecipeDescription`, `AddRecipeVersionIf`, `ErrStale`.
- `daemon/api_recipe.go`, `daemon/export.go`, `cmd/medewictl/recipe.go`: the description in API, export and CLI.
- `daemon/panel.go`: the embedded files, template set, routes, `render`, form helpers, the view cookie.
- `daemon/panelview.go`: pure builders of what a screen shows (no HTTP, no store writes).
- `daemon/panel_machine.go`, `panel_regular.go`, `panel_recipes.go`, `panel_shots.go`, `panel_adjust.go`: the handlers of one area each.
- `daemon/panel/*.html`: templates. `daemon/panel/static/`: `panel.css`, `panel.js`, and `htmx.min.js`, which the flake fetches and the dev shell puts there (not committed).
- `daemon/panel.html` is deleted in Task 3.
- Tests next to each file: `daemon/panel_test.go`, `panelview_test.go`, `panel_machine_test.go`, and so on.

---

### Task 1: Store: description, and a version only on top of a known one

**Files:**
- Modify: `store/schema.go`, `store/recipe.go`, `store/store.go` (only if `ErrStale` belongs with the other sentinels there)
- Test: `store/schema_test.go`, `store/recipe_test.go`

**Interfaces:**
- Produces:
  - `Recipe.Description string`
  - `func (s *Store) SetRecipeDescription(ctx context.Context, recipeID int64, text string) error` (`ErrNotFound` for an unknown recipe; works on a finished batch too)
  - `var ErrStale = errors.New("store: a newer version exists")`
  - `func (s *Store) AddRecipeVersionIf(ctx context.Context, recipeID int64, baseSeq int, v RecipeVersion, at time.Time) (RecipeVersion, error)`: as `AddRecipeVersion`, but `ErrStale` when the recipe's newest `seq` is not `baseSeq`; the check and the insert are one transaction.

- [ ] **Step 1: Write the failing tests**

  - `TestOpenUpgradesV3` (in `schema_test.go`, built like `TestOpenUpgradesV2`): a database at `user_version` 3 with one recipe opens; `user_version` is 4; the recipe's `Description` is `""`.
  - Extend the existing v1 and v2 upgrade tests' expected version to 4.
  - `TestRecipeDescription`: set `"spicy, dark chocolate"`, read it back through `Recipe` and `Recipes`; set `""` clears; unknown id is `ErrNotFound`; a recipe of a finished batch can be described.
  - `TestAddRecipeVersionIf`: with a recipe at seq 1, `baseSeq` 1 gives seq 2; a second call with `baseSeq` 1 gives `ErrStale` and `RecipeVersions` still has 2; a finished batch gives `ErrConflict`; an unknown recipe `ErrNotFound`.

- [ ] **Step 2: Run them, see them fail**

  Run: `nix develop --command go test -race ./store/ -run 'TestOpenUpgrades|TestRecipeDescription|TestAddRecipeVersionIf'`
  Expected: FAIL (undefined: `SetRecipeDescription`, `AddRecipeVersionIf`, `Description`).

- [ ] **Step 3: Implement**

  - `schemaUserVersion = 4`; `const schemaV4 = "ALTER TABLE recipes ADD COLUMN description TEXT NOT NULL DEFAULT ''"`; `initSchema` accepts version 3 and runs the missing steps in order (0: all four; 1: V2, V3, V4; 2: V3, V4; 3: V4).
  - `Recipe` reads `r.description`.
  - `AddRecipeVersion` keeps its behaviour; both functions share the insert.

- [ ] **Step 4: Run the store tests**

  Run: `nix develop --command go test -race ./store/`
  Expected: PASS.

- [ ] **Step 5: Commit**

  `feat(store): a description on a recipe, and a version only on top of a known one`

---

### Task 2: The description in the API, the export and medewictl

**Files:**
- Modify: `daemon/api_recipe.go`, `daemon/validate.go` (`maxDescription = 80`), `daemon/export.go`, `cmd/medewictl/recipe.go`, `cmd/medewictl/main.go` (usage text)
- Test: `daemon/api_recipe_test.go`, `daemon/export_test.go`, `cmd/medewictl/recipe_test.go`

**Interfaces:**
- Consumes: `Recipe.Description`, `SetRecipeDescription` (Task 1).
- Produces:
  - `recipeJSON.Description string` as `"description"` in every recipe the API returns.
  - `PUT /api/recipes/{id}` with `{"description": "…"}`: 200 with the recipe; the key is required; 400 naming `description` for text over 80 bytes, with a line break or a control character; 404 for an unknown recipe.
  - `exportRecipe.Description string` as `"description"`, after `drink`. The `about` text gains one sentence: a recipe's `description` is the barista's one-line description of the drink and may be empty.
  - `medewictl recipe describe ID TEXT` (`TEXT` `""` clears; exit 2 without both arguments). `recipe list` prints the description as its own indented line under a recipe when it is not empty; `recipe show` prints `description: …`.

- [ ] **Step 1: Write the failing tests**

  - `TestAPIRecipeDescription`: PUT sets it, `GET /api/recipes/{id}` and `GET /api/recipes` show it; an 81-byte text is 400 with `description` in the error; a missing key is 400; unknown id is 404.
  - `TestExportRecipeDescription`: the fixture recipe described as `"spicy, dark chocolate"` exports that value; an undescribed one exports `""`; `format` is still `"medewi-export/1"`; `about` contains `description`.
  - `TestRecipeDescribe` (medewictl, against the test server the other recipe tests use): the request is `PUT /api/recipes/3` with the text; output names the recipe; missing argument exits 2. `TestRecipeListShowsDescription`.

- [ ] **Step 2: Run them, see them fail**

  Run: `nix develop --command go test -race ./daemon/ ./cmd/medewictl/ -run 'Description|Describe'`
  Expected: FAIL.

- [ ] **Step 3: Implement** as the Interfaces block says. The description is trimmed before it is checked and stored.

- [ ] **Step 4: Run**

  Run: `nix develop --command go test -race ./daemon/ ./cmd/medewictl/`
  Expected: PASS.

- [ ] **Step 5: Commit**

  `feat: a recipe's description in the API, the export and medewictl`

---

### Task 3: The panel's base, the two views, the machine section

This task replaces `daemon/panel.html` with templates and htmx and carries over everything today's panel does, as the barista view's machine section. After it, `/` shows an empty regular view and a barista view with only the machine section.

**Files:**
- Create: `daemon/panel.go`, `daemon/panelview.go`, `daemon/panel_machine.go`, `daemon/panel/layout.html`, `daemon/panel/regular.html`, `daemon/panel/barista.html`, `daemon/panel/machine.html`, `daemon/panel/top.html`, `daemon/panel/static/panel.css`, `daemon/panel/static/panel.js`
- Delete: `daemon/panel.html`
- Modify: `daemon/api.go` (drop the embed and the `GET /{$}` handler; call `a.panelRoutes(mux)`), `daemon/machineread.go` (the accessor below), `flake.nix`, `.gitignore`, `CLAUDE.md` (Step 1)
- Test: `daemon/panel_test.go`, `daemon/panelview_test.go`, `daemon/panel_machine_test.go`; rewrite `TestAPIMiscRoutes` (its panel half), `TestPanelHasReclaim` (`daemon/api_test.go`) and `TestPanelShowsApply` (`daemon/api_apply_test.go`) against the new machine section.

**Interfaces:**
- Produces:
  - `func (a *api) panelRoutes(mux *http.ServeMux)`
  - `func (a *api) render(w http.ResponseWriter, name string, data any)`: executes the named template into a buffer first, then writes `text/html; charset=utf-8`; a template error is a 500 and a log line.
  - `func panelView(r *http.Request) string` (`"regular"` or `"barista"`).
  - `func formNumber(s string) (v float64, given bool, err error)`: trims; `""` is not given; a comma counts as a point; anything else that is not a finite number is an error.
  - `func formID(s string) (int64, bool)`: a positive id.
  - `type topLine struct { State string; TempC *float64; Away string; CanWake bool }` and `func regularTop(s Status) topLine`. `State` is `"ready"`, `"heating"`, `"asleep"` or `"away"`. Rules, first match wins: not connected → away "The machine is not connected."; `ReleasedUntil` set → away "The machine is in use by another program."; an apply running or open → away "The machine's settings are being changed."; power eco, standby or cold → asleep, `CanWake` true; `MachineReady` → ready; else heating. `TempC` is the status temperature.
  - `func (d *Daemon) SelectedReported() store.Reported`: what the report stream says now: `d.reported(selected label, status setpoint)`.
  - `func profileWarning(rep store.Reported, v store.RecipeVersion) (machine, wants string, warn bool)`: `warn` when `store.Compare(rep, v).Profile == store.Differs`; `machine` is `rep.Label`, `wants` is the version's profile name, or its label when the name is empty.
  - Routes: `GET /{$}` (page by cookie), `POST /panel/view` (form `view`; sets the cookie; 303 to `/`), `GET /panel/static/{file}` (the three static files with their content types; anything else 404), `GET /panel/top` (the top line of the current view), `GET /panel/machine`, `POST /panel/power` (form `state`: `active`, `eco`, `standby`), `POST /panel/reclaim`, `POST /panel/mark` (form `text`; empty means "mark", as today). The three POSTs answer with the machine part; `POST /panel/power` answers with the top line instead when the form has `from=top` (the regular's "Wake up").
  - Template names later tasks add to: `"regular"` has an element `<main id="regular" hx-get="/panel/regular" …>` and `"barista"` has `<section id="shots">`, `<section id="recipes">`, `<section id="machine">`, in that order; Tasks 4 to 6 fill them.
  - The polling attribute, used by every polled part that can hold a field: `hx-trigger="every 2s [panelIdle(this)]"`. `panel.js` defines `panelIdle(el)`: false while `el` contains the focused text field or an element with class `dirty`; it sets `dirty` on a field's `input` event. Parts without fields use `hx-trigger="every 2s"`.

- [ ] **Step 1: Pin htmx in the flake**

  nixpkgs has no package of htmx itself (only language servers and bindings), so the flake fetches the file and pins it by hash. `htmx.min.js` is not committed.

  - `flake.nix`: `htmx = pkgs.fetchurl { url = …; hash = …; }` for htmx 4.0.2's `htmx.min.js` from the project's GitHub release, with a comment naming the version and the licence. This is the only place an outside address stands.
  - `goSrc` becomes the fileset source (now with `./daemon/panel` in place of `./daemon/panel.html`) plus that file at `daemon/panel/static/htmx.min.js`, as one derivation. Every package and every check builds from it, so none needs its own copy step.
  - The dev shell's `shellHook` installs the same store file to `daemon/panel/static/htmx.min.js` under the repository's root (found with `git rev-parse --show-toplevel`; it does nothing outside a checkout), as a regular file, mode 644, overwriting an older one. `go:embed` refuses a symbolic link, so it is a copy.
  - `.gitignore`: `/daemon/panel/static/htmx.min.js`.
  - `CLAUDE.md`, "Commands": one sentence that the file comes from the dev shell, and that a `go build` outside `nix develop` in a fresh checkout fails on the missing file.

  Run: `nix develop --command ls -l daemon/panel/static/htmx.min.js`
  Expected: a regular file of some ten thousand bytes.

- [ ] **Step 2: Write the failing tests**

  - `TestPanelNumber`: `"45,5"` and `"45.5"` give 45.5; `" 18 "` gives 18; `""` is not given; `"abc"`, `"1,2,3"`, `"NaN"`, `"Inf"` are errors.
  - `TestRegularTop`: one case per rule above, plus the order (released and asleep → away; asleep and `MachineReady` cannot both hold, but eco with a stale `MachineReady` → asleep).
  - `TestProfileWarning`: ids differ → warn with both names; ids equal → none; no reported id, labels differ → warn; label empty → none; version without profile → none.
  - `TestSelectedReported`: after idle lines that name a selected profile and a stored read that has it in one slot, the id is that slot's profile; without a read the id is nil and the label is set.
  - `TestPanelViews`: `GET /` without a cookie contains `id="regular"` and not `id="machine"`; with `Cookie: medewi_view=barista` it contains `id="machine"`, `id="shots"`, `id="recipes"`; `POST /panel/view` with `view=barista` answers 303 to `/` with `Set-Cookie` holding `medewi_view=barista`, `Max-Age=31536000`, `SameSite=Lax`; `view=x` is 400. Each page links the other view.
  - `TestPanelStatic`: `/panel/static/htmx.min.js` is 200 with a JavaScript content type and a body that contains `htmx` (the hash is pinned in the flake, not in a test); `panel.css` and `panel.js` are served with their content types; `/panel/static/nope` is 404.
  - `TestPanelNoOutsideResource`: no embedded template and not `panel.css` or `panel.js` contains `http://` or `https://`.
  - `TestPanelRefusesCrossOrigin`: `POST /panel/mark` with header `Sec-Fetch-Site: cross-site` is 403 and no mark was written; the same with `same-origin` is 200.
  - `TestPanelMachine` (barista cookie, on the sim): the part shows the mode, the temperature and setpoint, `connected`; buttons posting `state=active`, `state=eco`, `state=standby` to `/panel/power`; the mark form; `hx-trigger="every 2s [panelIdle(this)]"`. `POST /panel/power` with `state=eco` switches the sim to eco as `TestAPIPower` shows it; `state=cold` is 400. `POST /panel/mark` with text writes the mark as the API test shows it.
  - `TestPanelHasReclaim` (rewritten): while released, the machine part has a form posting to `/panel/reclaim` and the text "Machine released until"; no element posts to a release route.
  - `TestPanelShowsApply` (rewritten): the machine part shows the open and the running apply with id and message, as the old test required.
  - `TestPanelRegularWake` (on a sim in eco): `GET /panel/top` in the regular view shows "asleep" and a "Wake up" button posting `state=active` and `from=top`; the POST answers with the top line.

- [ ] **Step 3: Run them, see them fail**

  Run: `nix develop --command go test -race ./daemon/ -run 'TestPanel|TestRegularTop|TestProfileWarning|TestSelectedReported'`
  Expected: FAIL (undefined functions, 404 on the routes).

- [ ] **Step 4: Implement**

  - `//go:embed panel` as an `embed.FS`; one `template.Template` parsed once at start (`template.Must`), so a broken template fails every test.
  - `layout.html` holds the head (viewport, `panel.css`, `htmx.min.js`, `panel.js` from `/panel/static/`), the top line (`hx-get="/panel/top" hx-trigger="every 2s"`), the body block and the link to the other view (a small form posting to `/panel/view`).
  - The machine part carries everything `panel.html` showed: mode, the "hot" (`Ready`) and READY (`MachineReady`) marks, temperature and setpoint, the connection line with "brewing", the apply banner, "Reclaim", the LCD rows, Wake, Eco, Standby, the mark field, and a message line for a failed action.
  - `panel.css`: a phone-width column, tap targets of at least 44 px, the two-line heading (drink and coffee at the same size) that Tasks 5 and 6 use.

- [ ] **Step 5: Run**

  Run: `nix develop --command go test -race ./daemon/`
  Expected: PASS, including the rewritten tests.

- [ ] **Step 6: Commit**

  `feat(panel): templates and htmx as the panel's base, with a regular and a barista view`

---

### Task 4: The regular's view

**Files:**
- Create: `daemon/panel_regular.go`, `daemon/panel/pick.html`, `daemon/panel/steps.html`
- Modify: `daemon/panelview.go`, `daemon/panel/regular.html`
- Test: `daemon/panelview_test.go`, `daemon/panel_regular_test.go`

**Interfaces:**
- Consumes: `panelRoutes`, `render`, `formID`, `profileWarning`, `SelectedReported`, `Recipe.Description`.
- Produces:
  - `type pickButton struct { RecipeID int64; Drink, Line string; Usual bool; DosesLeft *int }`
  - `func pickButtons(recipes []store.Recipe, c store.Choice) []pickButton`: open recipes only; the default first, the rest by drink name, then coffee name, then id; `Line` is the description, or the coffee's name when the description is empty.
  - `type stepsView struct { RecipeID int64; Drink, Line string; Until time.Time; MinutesLeft int; Coffee, CoffeeLabel, Grind, Dose string; WarnMachine, WarnWants string; Warn bool }`
  - `func stepsFor(r store.Recipe, c store.Choice, rep store.Reported, now time.Time) stepsView`: `CoffeeLabel` is "from the freezer" when `r.DosesLeft != nil`, else "coffee"; `MinutesLeft` is rounded up.
  - Routes: `GET /panel/regular` (the pick screen, or the steps screen while `Choice(now).NextRecipeID` is set), `POST /panel/next` (form `recipe_id`: an id sets the next recipe at `now`; empty clears it; form `from`: `regular` answers with the regular part, `recipes` with the recipes part of Task 5).

- [ ] **Step 1: Write the failing tests**

  - `TestPickButtons`: the default comes first and is the usual; two cappuccinos from two coffees keep both, each with its description; a recipe without a description shows the coffee's name; a recipe of a finished batch is left out; no default: no button is the usual and the order is by drink name.
  - `TestStepsFor`: a portioned batch gives "from the freezer"; an unportioned one "coffee"; 29 min 10 s left is 30; the warning fields follow `profileWarning`.
  - `TestPanelRegularPick`: without a next recipe, `GET /panel/regular` shows "What are you making?", one button per open recipe posting its id to `/panel/next`, "the usual" on the default, "9 doses left"; with no open recipe it shows "No coffee is open." and no button. The coffee's name does not appear on a button that has a description.
  - `TestPanelRegularSteps`: `POST /panel/next` with an id stores the next recipe (`Choice` shows it) and answers with the steps: the drink, the description, the coffee's name under "from the freezer", the grind setting under "grinder", the dose under "press on the machine", "next shot", a "not this one" form posting an empty `recipe_id`. A version without a dose has no "press on the machine" step. With a selected profile that differs, the text "The machine is set to DARK. This drink wants soak."; with the same profile, or none known, no warning. The profile's name appears nowhere else on the screen.
  - `TestPanelRegularReturns`: with the test clock 31 minutes after the tap, `GET /panel/regular` shows the pick screen again; after a `POST /panel/next` with an empty id too.
  - `TestPanelNextFinishedBatch`: a tap on a recipe whose batch was finished since answers 200 with the pick screen and a message "This coffee is finished."; nothing is stored. An unknown id is 404.

- [ ] **Step 2: Run them, see them fail**

  Run: `nix develop --command go test -race ./daemon/ -run 'TestPickButtons|TestStepsFor|TestPanelRegular|TestPanelNext'`
  Expected: FAIL.

- [ ] **Step 3: Implement.** `<main id="regular">` polls `/panel/regular` with `hx-trigger="every 2s"` (it holds no field) and swaps itself.

- [ ] **Step 4: Run**

  Run: `nix develop --command go test -race ./daemon/`
  Expected: PASS.

- [ ] **Step 5: Commit**

  `feat(panel): the regular's view: pick a drink, see the steps`

---

### Task 5: The barista's recipes

**Files:**
- Create: `daemon/panel_recipes.go`, `daemon/panel/recipes.html`
- Modify: `daemon/panelview.go`, `daemon/panel/barista.html`
- Test: `daemon/panelview_test.go`, `daemon/panel_recipes_test.go`

**Interfaces:**
- Consumes: Tasks 1, 3, 4 (`POST /panel/next` with `from=recipes`).
- Produces:
  - `type recipeCard struct { store.Recipe; Default, Next bool; NextMinutes int; Ratio string; WarnMachine, WarnWants string; Warn bool }`
  - `func recipeCards(recipes []store.Recipe, c store.Choice, rep store.Reported, now time.Time) []recipeCard`: open recipes, the default first, then coffee name, drink name, id; the warning only on the default's card and the next recipe's card; `Ratio` as `1:2.5`, `""` without grams in.
  - Routes: `GET /panel/recipes`, `POST /panel/default` (form `recipe_id`), `POST /panel/recipes/{id}/description` (form `description`). Each POST answers with the recipes part.

- [ ] **Step 1: Write the failing tests**

  - `TestRecipeCards`: order, marks, minutes left, ratio, and the warning on exactly the default's and the next recipe's card.
  - `TestPanelRecipes`: a card shows the drink and the coffee in the two-line heading (both inside the element with class `name`), grams in, doses left, "version 4", the grind setting, target out with the ratio, the dose with its volume, the profile's name and the temperature as text; no `<input` whose name contains `temp`. The default's card has no "Make default"; the others have forms posting to `/panel/default` and `/panel/next` (with `from=recipes`) and a link to the adjust form of Task 7 (`/panel/recipes/{id}/adjust`). The next recipe's card shows "next" with its minutes and a "clear" form. The part polls with the `panelIdle` filter.
  - `TestPanelMakeDefault`: the POST stores the default and the answer marks that card; a recipe of a finished batch answers with the message "This coffee is finished." and stores nothing.
  - `TestPanelDescription`: the POST stores the trimmed text and the card shows it; 81 bytes answer with a message and store nothing; an empty text clears.
  - `TestPanelEscapes`: a coffee named `<b>x</b>`, a description `"a" & b` and a grind setting `<1>` appear escaped in the recipes part, the pick screen and the steps screen; the raw `<b>x</b>` is in none of them.

- [ ] **Step 2: Run them, see them fail**

  Run: `nix develop --command go test -race ./daemon/ -run 'TestRecipeCards|TestPanelRecipes|TestPanelMakeDefault|TestPanelDescription|TestPanelEscapes'`
  Expected: FAIL.

- [ ] **Step 3: Implement.** The description's "edit" reveals a one-line field inside the card (a `<details>` element needs no script).

- [ ] **Step 4: Run**

  Run: `nix develop --command go test -race ./daemon/`
  Expected: PASS.

- [ ] **Step 5: Commit**

  `feat(panel): the barista's recipes: default, next and the description`

---

### Task 6: The barista's shots

**Files:**
- Create: `daemon/panel_shots.go`, `daemon/panel/shots.html`, `daemon/panel/shot.html`, `daemon/panel/move.html`
- Modify: `daemon/panelview.go`, `daemon/panel/barista.html`
- Test: `daemon/panelview_test.go`, `daemon/panel_shots_test.go`

**Interfaces:**
- Consumes: `brewView` and `brewJSON` (`daemon/api_brew.go`) as the data of a shot, `formNumber`, `formID`, `Daemon.SetBrewNote`, `Store.SetBrewWeights`, `Store.MoveBrew`, `Store.DropSuggestion`, `Store.BrewsBetween`, `Store.Brews`.
- Produces:
  - `func ranWith(b brewJSON) string`: the deviation as a sentence, `""` without one. The three forms: `ran with DARK at 89.0 °C; the recipe says soak at 92.0 °C`, `ran with DARK; the recipe says soak`, `ran at 89.0 °C; the recipe says 92.0 °C`. The machine's side is the reported profile's name, or the reported label without one; the recipe's side is its profile's name, or label.
  - `func lastShot(brews []store.Brew) *store.Brew`: the newest closed brew whose kind is not `brew.Flush`.
  - `type shotCard struct { brewJSON; Deviation string; CanAdjust bool; BatchGramsIn *float64; Msg string }`; `CanAdjust` is true when the shot is linked and its recipe's batch is not finished.
  - Routes: `GET /panel/shots` (a line "A shot is running." while `Status().BrewOpen`; the last shot's card; "Earlier today"), `GET /panel/shots/{id}` (one shot's card, for a tap in the list), `POST /panel/shots/{id}` (form `grams_out_g`, `grams_in_g`, `note`), `GET /panel/shots/{id}/move` (the list of open recipes and "no recipe"), `POST /panel/shots/{id}/move` (form `recipe_id`: an id, or `none`; or `suggested=1`), `POST /panel/shots/{id}/leave` (drops the suggestion). Each POST answers with that shot's card.

- [ ] **Step 1: Write the failing tests**

  - `TestRanWith`: the three forms and `""`, with and without profile names.
  - `TestLastShot`: skips a newer flush and an open brew; takes a truncated shot; nil for only flushes.
  - `TestPanelShots` (store built in code, as the export tests do): the last shot's card shows drink and coffee in the two-line heading, the time, "default", duration, volume and peak; the deviation sentence; the suggestion with forms posting `suggested=1` to `…/move` and to `…/leave`; a grams out field with `inputmode="decimal"` and no value; grams in as "18.0 g (batch)"; the note field; "Move to…"; "Adjust the recipe" linking to `/panel/recipes/{id}/adjust?shot={id}`. Under "Earlier today": the other brews since midnight of the test clock, newest first, a shot as a link to its card, a flush as plain text; a brew from yesterday is not listed (but can be the last shot). The part polls with the `panelIdle` filter.
  - `TestPanelShotsOpenBrew` (on the sim, pump running): "A shot is running." and the card is the last closed shot's.
  - `TestPanelShotUnlinked`: "not linked", "Move to…", no "Adjust the recipe"; the same for a shot moved to a recipe of a finished batch.
  - `TestPanelShotSave`: `grams_out_g=45,5`, `grams_in_g=` (empty), `note=good` stores 45.5, clears grams in and stores the note; the card shows them. `grams_out_g=abc` and `grams_out_g=500` answer with a message naming grams out and store nothing, not the note either. A flush id answers with the message "a flush belongs to no recipe".
  - `TestPanelShotMove`: the chooser lists the open recipes and "no recipe"; a move to a recipe, to `none`, and with `suggested=1` do what `TestAPIBrewMove` shows for the API; `suggested=1` without a suggestion answers with a message; `…/leave` clears the suggestion and the card no longer shows it.

- [ ] **Step 2: Run them, see them fail**

  Run: `nix develop --command go test -race ./daemon/ -run 'TestRanWith|TestLastShot|TestPanelShot'`
  Expected: FAIL.

- [ ] **Step 3: Implement.** The save checks all three fields before it stores any. "change" for grams in is a `<details>` with the field. The last shot is looked for in `Brews(ctx, maxBrewLimit)`.

- [ ] **Step 4: Run**

  Run: `nix develop --command go test -race ./daemon/`
  Expected: PASS.

- [ ] **Step 5: Commit**

  `feat(panel): the barista's shots: link, suggestion, weights and note`

---

### Task 7: The "adjust" form

**Files:**
- Create: `daemon/panel_adjust.go`, `daemon/panel/adjust.html`
- Modify: `daemon/panelview.go`
- Test: `daemon/panelview_test.go`, `daemon/panel_adjust_test.go`

**Interfaces:**
- Consumes: `AddRecipeVersionIf`, `ErrStale` (Task 1), `cleanName`, `validText`, `formNumber`.
- Produces:
  - `type adjustView struct { Recipe store.Recipe; BaseSeq int; Grind, TargetOut, Note string; Changes []string; CanSave bool; Msg string; ShotID int64 }`
  - `func adjustChanges(cur store.RecipeVersion, grind string, targetOut float64) []string`: `grinder 2.4 → 2.3` and `target out 45 g → 43 g`, in that order; empty when neither differs (the grind setting compared after trimming, the target at 0.05 g).
  - Routes: `GET /panel/recipes/{id}/adjust` (optional `shot`), `POST /panel/recipes/{id}/adjust/preview` (form `grind`, `target_out_g`, `note`, `base_seq`; answers with the form's summary and buttons), `POST /panel/recipes/{id}/adjust` (the same form; on success answers with the barista page's recipes part and a message "Saved version 5."; on a refusal with the form and its message).

- [ ] **Step 1: Write the failing tests**

  - `TestAdjustChanges`: one change, both, none; `" 2.4 "` against `"2.4"` is none; 45 against 45.04 is none.
  - `TestPanelAdjustForm`: the form shows "Adjust: Cappuccino", the coffee, "saves as version 5", the grind setting and target out of the current version as values and as "was …", an empty note field, a hidden `base_seq`, and under "Stays as it is" the profile, the temperature and the dose as text. No `<input` whose name contains `temp`, `profile` or `dose`. "Save" is disabled. A recipe of a finished batch answers with the message "This coffee is finished." and no form; an unknown recipe is 404.
  - `TestPanelAdjustPreview`: with `grind=2.3` the answer has "Version 5: grinder 2.4 → 2.3." and "A version cannot be changed or deleted later.", and "Save" is enabled; with unchanged values "Save" is disabled.
  - `TestPanelAdjustSave`: `grind=2.3`, `target_out_g=43,5`, `note=less bitter`, `base_seq=4` adds version 5 with those values and with the temperature, profile, dose and dose volume of version 4; the answer says "Saved version 5.".
  - `TestPanelAdjustRefusals`, each storing nothing: nothing changed ("Nothing changed."); an empty grind setting; `target_out_g=0`, `=abc`, `=300`; a note over the limit; a stale `base_seq` ("The recipe was changed meanwhile. Open the form again."); the same valid form posted twice gives exactly one new version and the second answer is the stale message; a batch finished meanwhile.

- [ ] **Step 2: Run them, see them fail**

  Run: `nix develop --command go test -race ./daemon/ -run 'TestAdjustChanges|TestPanelAdjust'`
  Expected: FAIL.

- [ ] **Step 3: Implement.** The fields post to the preview route with `hx-trigger="input changed delay:300ms"`; the preview replaces only the summary and the buttons, never the fields. The new version is the current one with `Grind`, `TargetOutG` and `Note` replaced.

- [ ] **Step 4: Run**

  Run: `nix develop --command go test -race ./daemon/`
  Expected: PASS.

- [ ] **Step 5: Commit**

  `feat(panel): adjust a recipe from the phone as a new version`

---

### Task 8: Documents, and a run against the simulator

**Files:**
- Modify: `docs/architecture.md`, `docs/use-cases.md` (status of UC1, UC2, UC3), `docs/decisions/0010-recipe-data-model.md` (item 10: slice 5), `docs/deployment.md` (schema version 3 to 4, by itself at start), `README.md`, `CLAUDE.md` ("What this is": the panel; the flake's embedded files), `docs/cli-conventions.md` only if `recipe describe` needs a mention.

- [ ] **Step 1: Write the documents**

  Decision 0010, item 10, states: the two views and the cookie; the regular's steps and the profile warning; that "ready" is the machine's own READY for now, with its gap after a restart of medewid; the barista's page; the "adjust" form and its two fields; that no temperature is set on the panel (#132) and nothing is sent to the machine (#133); the description and schema version 4; htmx and the reason for it; what comes after (tags, the inventory on the panel).

- [ ] **Step 2: Run the panel against the simulator**

  Start `levasim` with the `shot-genlever` fixtures and `medewid` against it with a fresh database in the scratch directory (no real machine, `MEDEWI_MACHINE_ADDR` pointing at the simulator). Create a roaster-less coffee, two batches, two recipes and a default with `medewictl`. In a browser at a phone's width check, in both views:

  - the pick screen, a tap, the steps, "not this one";
  - the top line's three states (send the simulator to eco with the panel's own buttons);
  - a shot that runs and closes while a number is typed into grams out: the typed number stays, and after the save the card is the new shot's;
  - a move, a suggestion taken and left, the description edited, "Make default";
  - the "adjust" form: the summary follows the typing, the save adds a version, a second tab with the old form is refused.

  Expected: each works as the design says. What does not is fixed test-first in the task that owns it. Write what was checked into the PR description.

- [ ] **Step 3: The full gate**

  Run: `nix flake check -L`
  Expected: every check passes.

- [ ] **Step 4: Commit**

  `docs: the recipe panel`
