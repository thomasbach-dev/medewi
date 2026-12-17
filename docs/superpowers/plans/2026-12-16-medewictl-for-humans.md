# medewictl for humans Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Regroup `medewictl`, generate its help (bare, group, command pages) and shell completion from one command table, and add a short overview `status` and a `check` command fed by two new daemon endpoints.

**Architecture:** `cmd/medewictl/cmdtable.go` holds the table (sections, groups, commands, workflow text, examples, touches). Bare page, group pages, per-command pages, the "moved" hints and completion scripts are rendered from it. Existing command functions stay; their registration moves under group dispatchers. The daemon gets `GET /api/overview` and `GET /api/check` (rules run next to the store); the CLI formats them.

**Tech Stack:** Go (pure, no cgo), spf13/pflag, net/http mux in `daemon/`, SQLite store in `store/`, `nix develop --command gate`.

**Spec:** [2026-12-16-medewictl-for-humans-design.md](../specs/2026-12-16-medewictl-for-humans-design.md)

## Global Constraints

- pflag and the existing command code stay; no cobra.
- `docs/cli-conventions.md`: `--long` options, exit codes 0/1/2, env vars as defaults, messages prefixed `medewictl: `.
- Old names are removed, not aliased: exit 2 with `medewictl: note moved to: brew note`.
- `status --format json` = today's `/api/status` fields unchanged plus `counts`, `default_recipe`, `last_shot`, `attention`. `machine status --format json` = today's `status` output exactly.
- medewid unreachable: `status` prints `medewid     not reachable: ERR` and exits 1.
- `check`: scope is open batches, coffees with no batch ever, and shots of the last 14 days (`--since` changes it); exit 0 clean, 1 with problems, 2 usage.
- `brew list` hides flushes unless `--all`. Flushes stay in the database and metrics (issue #181 revisits that).
- Help text says what a command touches: nothing / the store / reads the machine / power toggle / restore (controller resets, about a minute away). `settings apply` help keeps the hard-rule wording (a confirm needs the person's yes).
- CLAUDE.md hard rules unchanged. TDD, conventional commits ending with `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>`, commit with `git -c commit.gpgsign=false commit`, one branch/PR, rebased and merge-free.
- Run the fast gate before every commit (`nix develop --command gate`); `git add` new files first. Full gate (`nix flake check -L`) before the push.
- No machine settings values from the real machine in tests, docs or issues.

## Review Focus

- Fresh database: `status` and `check` print zeros, no nil dereference, `check` exits 0.
- A coffee whose batches are all finished is not flagged; unlinked shots older than 14 days are not counted; a trial shot before the portioning is not flagged by rule 3 within 14 days and does not use up doses.
- `brew list --limit 5` with flushes hidden still returns five shots when more exist (filter on the server, before the limit).
- Old forms: `medewictl settings --path X`, `medewictl note 1 x`, `medewictl brews` exit 2 with the moved hint; `medewictl settings apply --confirm ID` behaves as `apply --confirm ID` did, including the question before a restore.
- `status` and `check` never disagree on the problem count; `status` with the daemon down exits 1 with one line.

---

### Task 1: The command table and generated help

**Files:**
- Create: `cmd/medewictl/cmdtable.go`, `cmd/medewictl/cmdtable_test.go`
- Modify: `cmd/medewictl/main.go` (`usage`, `runEnv`), `cmd/medewictl/help_test.go`, `cmd/medewictl/inventory.go` (`newAction`, `recordMain`)

**Interfaces:**
- Produces:
  ```go
  type cmdSpec struct {
      Name     string   // "" for the group's bare form
      Usage    string   // "batch portion ID --grams-in G --basket TEXT --doses N [--frozen DATE]"
      Summary  string   // one line
      Touches  string   // "nothing" | "the store" | "reads the machine" | "power toggle" | "restore: the controller resets, the machine is away for about a minute"
      Examples []string // 1-3 full command lines
  }
  type groupSpec struct {
      Name, Section, Hint string
      Workflow []string // numbered lines for the group page, may be empty
      Cmds     []cmdSpec
  }
  var groups []groupSpec                       // in bare-page order; Section is "Overview", "Inventory (set up in this order)", "Brewing" or "Machine"
  func writeBare(w io.Writer)                  // the bare page
  func writeGroup(w io.Writer, name string) bool
  func lookupCmd(group, name string) (cmdSpec, bool)
  ```
- Consumes: nothing from earlier tasks.

- [ ] **Step 1: Write failing tests** in `cmdtable_test.go`: `TestBarePageSections` (output contains the four section headings in order and each group name with its hint, and no option names such as `--grams-in`); `TestEveryGroupHasPage` (for each entry of `groups`, `writeGroup` returns true and the page contains every `Cmds[i].Usage`); `TestTableUsageMatchesCommands` (every `Cmds[i].Usage` begins with `Name`'s group name and every entry has Summary and Touches non-empty; Examples non-empty except for bare-form entries).
- [ ] **Step 2: Run** `nix develop --command go test -race ./cmd/medewictl/ -run 'TestBare|TestEveryGroup|TestTableUsage' -v`. Expected: FAIL, undefined `groups`.
- [ ] **Step 3: Implement the table** in `cmdtable.go` with the layout of the spec's "Command layout" (four sections, the groups in its order: status, check, export; roaster, coffee, batch; drink, profile, recipe, brew; machine, settings, maintenance), one `cmdSpec` per existing subcommand using the usage lines and wording from today's `usage()` text in `main.go`, plus the new commands (`status`, `check`, `brew list`, `brew note`, `machine status|power|release|reclaim|mark`, `settings show|backup|apply`, `completion`). Group `Workflow` text: `batch` and `coffee` carry the spec's workflow (steps 1-4, with the dialing-in recipe in step 3), `brew` explains `brew move` and that only shots started at or after the portioning use up doses, `recipe` explains default/next, `settings` states that a confirm restarts the controller and needs the person's yes.
- [ ] **Step 4: Render** `writeBare` (title line, section headings, `  name  hint` rows aligned, footer with exit codes 0/1/2 and the env vars, "Run 'medewictl GROUP --help'") and `writeGroup` (title, Workflow, Commands one line each, Examples, "Run 'medewictl GROUP CMD --help' for the options").
- [ ] **Step 5: Wire** `usage(w)` to `writeBare`; make `recordMain` print `writeGroup` for no action and for `-h/--help`; make `newAction`'s usage func print `Summary`, `Usage`, flag defaults, `Touches:` and `Examples:` from `lookupCmd(kind, action)`, falling back to the old output when the table lacks the entry. Update `help_test.go`: `TestHelpExamplesNameRealSettings` reads the `settings apply` page, `TestHelpNamesProfileCommands` reads the group pages (use new names such as `brew list`).
- [ ] **Step 6: Run** `nix develop --command go test -race ./cmd/medewictl/`. Expected: PASS.
- [ ] **Step 7: Commit** `git add cmd/medewictl && git -c commit.gpgsign=false commit -m "feat(medewictl): command table and generated help pages"` with the trailer.

### Task 2: Regroup commands and moved-name hints

**Files:**
- Modify: `cmd/medewictl/control.go`, `brew.go`, `machine.go`, `settings.go`, `apply.go`, `inventory.go` (the `recordCommands` registrations), `main.go` (`runEnv`), the tests that call the old names (`main_test.go`, `brew_test.go`, `apply_test.go`, `settings_test.go`, others found by `grep -n '"note"\|"brews"\|"power"\|"release"\|"reclaim"\|"mark"\|"backup"\|"apply"\|"settings"\|"status"' cmd/medewictl/*_test.go`)
- Test: `cmd/medewictl/moved_test.go`

**Interfaces:**
- Produces: `var moved = map[string]string{...}` old first word to new text; `func movedHint(args []string) (string, bool)`. Registered groups: `brew` (adds `list`, `note`), `machine` (adds `status`, `power`, `release`, `reclaim`, `mark`), `settings` (`show`, `backup`, `apply`; `apply` keeps its mode flags and one help page).
- Consumes: Task 1's `groups` (a registered command must exist in the table and the reverse).

- [ ] **Step 1: Write failing tests** `TestMovedNames`: for each of `note`, `brews`, `power`, `release`, `reclaim`, `mark`, `backup`, `apply` the old call exits 2 and stderr is `medewictl: NAME moved to: NEW\n` (`brews` → `brew list`, `note` → `brew note`, `power|release|reclaim|mark` → `machine NAME`, `backup` → `settings backup`, `apply` → `settings apply`); `medewictl settings --path X` exits 2 with `settings moved to: settings show`; `TestRegisteredEqualsTable` (every group in `groups` is dispatchable and every top-level name in the dispatcher is in `groups`).
- [ ] **Step 2: Run** them; Expected: FAIL.
- [ ] **Step 3: Implement**: register the new names; remove the old top-level registrations; in `runEnv`, before "unknown subcommand", check `moved`. `settings` group dispatcher: a first argument starting with `-` (other than `-h/--help`) is the moved hint.
- [ ] **Step 4: Update the existing tests** to the new names and run `nix develop --command go test -race ./cmd/medewictl/`. Expected: PASS (behaviour of each command unchanged; only its path).
- [ ] **Step 5: Commit** `refactor(medewictl): regroup commands, moved-name hints`.

### Task 3: `brew list` hides flushes

**Files:**
- Modify: `daemon/api_brew.go` (`a.brews`: accept `exclude=flush`), `cmd/medewictl/brew.go` (`brewsList` becomes `brew list`, `--all`), tests `daemon/api_brew_test.go` (or the file holding the brews API tests), `cmd/medewictl/brew_test.go`

**Interfaces:**
- Produces: `GET /api/brews?exclude=flush` (applied before `limit`); `brew list [--all]`, which sends `exclude=flush` unless `--all`.

- [ ] **Step 1: Write failing tests**: daemon: with 3 shots and 4 flushes stored, `GET /api/brews?exclude=flush&limit=3` returns the 3 shots; without `exclude` it returns today's mix. CLI: `brew list` request carries `exclude=flush`, `brew list --all` does not.
- [ ] **Step 2: Run, expect FAIL; implement; run, expect PASS** (`nix develop --command go test -race ./daemon/ ./cmd/medewictl/ -run Brew`).
- [ ] **Step 3: Commit** `feat: brew list hides flushes unless --all`.

### Task 4: Trial shots and dose counting

**Files:**
- Test: `store/recipe_test.go` (or `store/link_test.go`)

- [ ] **Step 1: Write the test** `TestTrialShotsBeforePortioningDoNotUseDoses`: add a batch (`AddBatch`), add a recipe on it before `PortionBatch`, link a closed shot started before the portioning (use the file's helpers), portion, and assert doses left equals the frozen doses and the shot's link is the recipe. If the rule differs from the spec (docs say only shots started at or after the portioning count), fix the page text in Task 1's `batch` workflow instead of the code, and tell the person.
- [ ] **Step 2: Run** `nix develop --command go test -race ./store/ -run Trial -v`. Expected: PASS or a finding to report.
- [ ] **Step 3: Commit** `test(store): trial shots before the portioning`.

### Task 5: `GET /api/overview`

**Files:**
- Create: `daemon/api_overview.go`, `daemon/api_overview_test.go`
- Modify: `apijson/apijson.go`, `daemon/api.go` (route), `store/` (counting queries in a new `store/overview.go`)

**Interfaces:**
- Produces:
  ```go
  // apijson
  type Overview struct {
      Counts        Counts     `json:"counts"`
      DefaultRecipe *OverviewRecipe `json:"default_recipe"` // nil: none set
      LastShot      *time.Time `json:"last_shot"`
      Attention     int        `json:"attention"`           // len(Check.Problems)
  }
  type Counts struct{ Shots, Coffees, OpenBatches int } // json: shots, coffees, open_batches
  type OverviewRecipe struct{ ID int64; CoffeeName, DrinkName string } // json: id, coffee_name, drink_name
  // store
  func (s *Store) Counts(ctx context.Context) (shots, coffees, openBatches int, last *time.Time, err error)
  ```
- Consumes: `Store.Choice` for the default recipe; Task 6's problem list for `Attention` (stub it with 0 until Task 6, then wire).

- [ ] **Step 1: Write failing tests**: empty store gives zero counts, nil default, nil last shot (Review Focus); with seeded data the counts match (flushes and open brews are not shots; finished batches are not open).
- [ ] **Step 2: Run, expect FAIL; implement; run, expect PASS.**
- [ ] **Step 3: Commit** `feat(daemon): GET /api/overview`.

### Task 6: `GET /api/check`

**Files:**
- Create: `daemon/api_check.go`, `daemon/api_check_test.go`, `store/check.go`
- Modify: `apijson/apijson.go`, `daemon/api.go` (route), `daemon/api_overview.go` (Attention = len(problems))

**Interfaces:**
- Produces:
  ```go
  type Problem struct {
      Kind       string   `json:"kind"`        // coffee-no-batch | batch-no-doses | batch-unportioned | batch-no-recipe | shots-unlinked | spec-not-ok | apply-open | read-stale
      CoffeeID   *int64   `json:"coffee_id,omitempty"`
      CoffeeName string   `json:"coffee_name,omitempty"`
      BatchID    *int64   `json:"batch_id,omitempty"`
      RecipeID   *int64   `json:"recipe_id,omitempty"`   // the batch's only recipe, if exactly one
      ShotIDs    []int64  `json:"shot_ids,omitempty"`    // newest first, at most 5
      MoreShots  int      `json:"more_shots,omitempty"`
      Reason     string   `json:"reason"`
  }
  type Check struct{ Since time.Time `json:"since"`; Problems []Problem `json:"problems"` }
  // GET /api/check?since=<RFC3339>, default now-14d
  func (s *Store) CheckInventory(ctx context.Context, since, now time.Time) ([]Problem, error)
  ```
- Rules, per the spec: (1) coffee with no batch ever; (2) open portioned batch with doses left <= 0, `ShotIDs` = closed non-flush shots since `since` that started before `PortionedAt` and have no recipe link; (3) open unportioned batch older than 14 days; (4) open batch with no recipe; (5) closed non-flush unlinked shots since `since` not named under (2). One Problem per batch or coffee; no shot appears twice. Rules 6-8 come from `d.Status()` (`SpecOK`, `Apply`, `ReadStale`).

- [ ] **Step 1: Write failing tests**, one per rule plus: clean store gives an empty list; a coffee with only finished batches is not flagged; an unlinked shot older than `since` is not listed; a shot named under rule 2 is not repeated under rule 5; more than five shots give `ShotIDs` of five and `MoreShots` the rest.
- [ ] **Step 2: Run, expect FAIL; implement; run, expect PASS.**
- [ ] **Step 3: Wire `Attention`** in the overview and test that `Overview.Attention == len(Check.Problems)` on a store with two problems.
- [ ] **Step 4: Commit** `feat(daemon): GET /api/check and the problem count in the overview`.

### Task 7: `status` and `machine status`

**Files:**
- Modify: `cmd/medewictl/control.go` (`statusMain` becomes `machine status`, today's formatter kept), create `cmd/medewictl/overview.go` (+ `overview_test.go`), update `format_test.go`/`main_test.go` for the moved formatter

**Interfaces:**
- Produces: `func statusMain(cfg *config, args []string, e env) int` (new overview); `func machineStatusMain(...)` (today's). `func machineLine(s apijson.Status, now time.Time) string`: `hot and ready` (when `MachineReady`), `heating 71/91 °C`, `eco`, `standby`, `released until 15:00`, `not connected`.
- Consumes: `apijson.Overview`, `/api/status`.

- [ ] **Step 1: Write failing tests** for the six-line output of the spec's sketch (medewid, machine, recipe, brews, inventory, attention lines; `recipe   none set`; the attention line only when `attention > 0`), `--format json` as a superset (every key of today's fixture `statusJSON` present and equal, plus `counts`, `default_recipe`, `last_shot`, `attention`), unreachable daemon (server closed): stdout `medewid     not reachable: ...`, exit 1, and `machine status` output byte-identical to today's `statusJSON` fixture output.
- [ ] **Step 2: Run, expect FAIL; implement** (two requests: `/api/status`, `/api/overview`; `ready` vs `machine_ready`: read what `Ready` adds in `daemon/state.go` or `watch/` and use the flag that means "can pull a shot"; document the difference in the `machine status` help); **run, expect PASS.**
- [ ] **Step 3: Commit** `feat(medewictl): overview status, machine status`.

### Task 8: `check`

**Files:**
- Create: `cmd/medewictl/check.go`, `cmd/medewictl/check_test.go`

**Interfaces:**
- Produces: `func checkMain(cfg *config, args []string, e env) int` with `--since T` (systime forms), `--format json`; `func renderProblem(p apijson.Problem) []string` (heading line plus indented fix lines).
- Consumes: `GET /api/check?since=`, Task 6 types.

- [ ] **Step 1: Write failing tests** per kind with exact output, e.g. for `batch-no-doses` with `ShotIDs=[212]` and `RecipeID=7`: `batch #2 (Avenir): 0 doses left` then `  - shots ran before it was portioned? brew move 212 --to 7`, `  - dose count off?                    batch correct 2 --by=N`, `  - bag is empty?                      batch finish 2`; without a recipe id the `--to` argument reads `RECIPE`; `coffee-no-batch` suggests `batch open ID`; clean result prints `nothing to check: all in order` and exits 0; problems exit 1; a daemon error exits 1.
- [ ] **Step 2: Run, expect FAIL; implement; run, expect PASS.**
- [ ] **Step 3: Commit** `feat(medewictl): check`.

### Task 9: Shell completion, installed by the Nix package and the module

**Files:**
- Create: `cmd/medewictl/completion.go`, `cmd/medewictl/completion_test.go`
- Modify: `cmd/medewictl/cmdtable.go` (add `completion` to the Overview section), `flake.nix` (the `medewictl` package), `nix/module.nix` (`environment.systemPackages`), `nix/vm-test.nix` (assert the files)

**Interfaces:**
- Produces: `medewictl completion bash|zsh` prints a script; the zsh script starts with `#compdef medewictl` so it works as the file `_medewictl` in `share/zsh/site-functions`; `func completionWords(args []string) []string` returns the candidates for the words typed so far (empty `args`: group names; `[group]`: its subcommand names plus `--help`; global options before the group), used by a hidden `medewictl __complete WORDS...` that the scripts call.
- Consumes: `groups`.

- [ ] **Step 1: Write failing Go tests**: `completionWords(nil)` equals all group names; `completionWords([]string{"batch",""})` contains `open`, `portion`, `finish`; unknown group gives none; `completion zsh` output starts with `#compdef medewictl` and contains `__complete`; `completion bash` contains `complete -F`; `completion fish` exits 2.
- [ ] **Step 2: Run, expect FAIL; implement; run, expect PASS** (`nix develop --command go test -race ./cmd/medewictl/ -run Completion`).
- [ ] **Step 3: Install in the package.** In `flake.nix` change `medewictl = build "medewictl";` to `build "medewictl"` with `.overrideAttrs` adding `nativeBuildInputs = [ pkgs.installShellFiles ]` and a `postInstall` that runs `installShellCompletion --cmd medewictl --bash <($out/bin/medewictl completion bash) --zsh <($out/bin/medewictl completion zsh)` (if the build is cross-compiled, guard with `stdenv.buildPlatform.canExecute stdenv.hostPlatform`). NixOS links `share/bash-completion` and `share/zsh/site-functions` of every system package when `programs.bash.completion` / `programs.zsh.enable` are on (the defaults for bash); the package therefore needs no further wiring wherever it is installed (module, the person's own NixOS config, home-manager).
- [ ] **Step 4: Install on the brewhost.** In `nix/module.nix` add `self.packages.${pkgs.stdenv.hostPlatform.system}.medewictl` to `environment.systemPackages` with a comment (the client for the daemon on the same host; completion comes with the package). This is the plan's call: check first that nothing in `docs/deployment.md` says medewictl is deliberately not on the host, and if it does, skip this step and tell the person.
- [ ] **Step 5: Assert in the VM test** (`nix/vm-test.nix`): after boot, `brewhost.succeed("test -s /run/current-system/sw/share/bash-completion/completions/medewictl")` and the same for `share/zsh/site-functions/_medewictl`; if the zsh path is not linked by default on the test node, set `programs.zsh.enable = true` in the node.
- [ ] **Step 6: Full check of the Nix side**: `nix build .#checks.x86_64-linux.test -L` or the VM check's attribute name (see `flake.nix`'s `checks`); Expected: PASS. By hand in `zsh` and `bash`: `source <(medewictl completion zsh)` (zsh: after `autoload -U compinit && compinit`), then `medewictl ba<TAB>`, `medewictl batch <TAB>`.
- [ ] **Step 7: Commit** `feat(medewictl): bash and zsh completion, installed by the package`.

### Task 10: Docs

**Files:**
- Create: `docs/inventory-workflow.md`
- Modify: `README.md` (command block, completion), `docs/cli-conventions.md` (help standard), `docs/architecture.md` (the two endpoints), `docs/use-cases.md` (UC10), `CLAUDE.md` (command names in "What this is" and "Hard rules": `medewictl apply` becomes `medewictl settings apply`), `docs/runbooks/*.md`, `docs/deployment.md`, `docs/procedure.md` (any old name)

- [ ] **Step 1: Find old names**: `grep -rnE 'medewictl (brews|note|power|mark|release|reclaim|backup|apply|settings)\b' --include='*.md' --include='*.nix' --include='*.go' .` and fix each (`apply` hits in hard rules and runbooks change to `settings apply`).
- [ ] **Step 2: Write `docs/inventory-workflow.md`**: new coffee; open a package; dial in with a first recipe and `recipe default`; portion; first recipe version; shots; "a shot ran before the batch existed" (`brew move`, `batch correct`); what `check` reports and what to do. The README block shrinks to the common commands and a pointer to `medewictl --help` and this guide.
- [ ] **Step 3: Add the help standard** to `docs/cli-conventions.md` (bare / group / command pages, the Touches line, moved-name hints, completion) and note that levabak, levalog, levarestore, levacap follow later (#122 stays open for them).
- [ ] **Step 4: Run the gate** `nix develop --command gate`. Expected: PASS.
- [ ] **Step 5: Commit** `docs: medewictl groups, inventory workflow, help standard`.

### Task 11: Usability run and full gate

- [ ] **Step 1: Fresh-agent run** per the memory note "agent usability runs": dispatch fresh agents (one Haiku) with only the built `medewictl` and the scenario "I bought a new coffee, opened it, I'm dialing in, a shot ran before I added it": they log every command and each point where the help misled. Fix friction in the table text, rerun until a run needs no correction. Collect remaining CLI gaps for issues.
- [ ] **Step 2: Full gate** `nix flake check -L`; fix what fails.
- [ ] **Step 3: Rebase on main, no merge commits**, push only with the person's ssh-agent (ask the person to `ssh-add` if it fails), open one PR whose body names the moved commands and ends with the Claude Code line.
