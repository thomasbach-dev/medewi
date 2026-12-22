package main

import (
	"fmt"
	"io"
	"strings"
)

// The command table drives every help page: the bare page, the group
// pages and the per-command --help (newAction).

// What a command touches, as the "Touches:" line says it.
const (
	touchNothing = "nothing"
	touchStore   = "the store"
	touchRead    = "reads the machine"
	touchPower   = "power toggle"
	touchLog     = "the raw traffic log"
	touchRelease = "release: medewid stops talking to the machine until reclaimed"
	touchReclaim = "reclaim: medewid talks to the machine again"
	touchRestore = "restore: the controller resets, the machine is away for about a minute"
)

// cmdSpec is one command of a group.
type cmdSpec struct {
	Name     string   // "" for the group's bare form
	Usage    string   // "batch portion ID --grams-in G --basket TEXT --doses N [--frozen DATE]"
	Summary  string   // one line
	Touches  string   // see the touch constants
	Examples []string // 1-3 full command lines
	Notes    []string // rules for the command page, between the usage line and the options
}

// groupSpec is one group of commands, as the bare page lists it.
type groupSpec struct {
	Name, Section, Hint string
	Workflow            []string // numbered lines for the group page, may be empty
	Output              []string // what --format json emits, for the group page; may be empty
	Cmds                []cmdSpec
}

const (
	secOverview  = "Overview"
	secInventory = "Inventory (set up in this order)"
	secBrewing   = "Brewing"
	secMachine   = "Machine"
)

// groups is in bare-page order.
var groups = []groupSpec{
	{
		Name: "status", Section: secOverview,
		Output: []string{"--format json: today's fields, plus counts and attention."},
		Hint:   "the first glance: connection, machine, default recipe, counters",
		Cmds: []cmdSpec{{
			Usage: "status [--format json]", Summary: "the first glance: medewid, machine, default recipe, counters, open problems",
			Notes:   []string{"With --format json an unreachable medewid still prints the text line on stdout and exits 1 (a liveness probe)."},
			Touches: touchNothing, Examples: []string{"medewictl status", "medewictl status --format json"},
		}},
	},
	{
		Name: "check", Section: secOverview,
		Hint: "what is not in order, and how to fix it",
		Cmds: []cmdSpec{{
			Usage: "check [--since T] [--format json]", Summary: "print each problem with its candidate fixes; exit 1 when there are problems",
			Notes: []string{
				"Read-only: nothing is written. Exit codes: 0 nothing to fix, 1 problems found (or medewid cannot be asked), 2 usage error.",
				"Shots are counted from --since on; without it the last 14 days. A batch with several problems shows the first that applies.",
				"With --format json it prints medewid's document (since, problems) and still exits 1 when there are problems.",
			},
			Touches: touchNothing, Examples: []string{"medewictl check", "medewictl check --since -30d"},
		}},
		Output: []string{"--format json: {\"since\": T, \"problems\": [{kind, coffee_id, coffee_name, batch_id, recipe_id, shot_ids, more_shots, reason}]}."},
	},
	{
		Name: "export", Section: secOverview,
		Hint: "everything as one JSON document",
		Cmds: []cmdSpec{{
			Usage:   "export [--coffee ID | --batch ID | --recipe ID] [--since T] [--until T] [--curve] [--output FILE]",
			Summary: "coffees, recipes with every version, their shots and profiles as one JSON document, for an agent",
			Touches: touchNothing, Examples: []string{"medewictl export --output all.json", "medewictl export --batch 3 --since -7d --curve"},
		}},
	},
	{
		Name: "completion", Section: secOverview,
		Hint: "tab completion for bash and zsh",
		Cmds: []cmdSpec{{
			Usage: "completion bash|zsh", Summary: "print the completion script for a shell",
			Touches: touchNothing, Examples: []string{"source <(medewictl completion bash)"},
		}},
	},
	{
		Name: "roaster", Section: secInventory,
		Output: jsonGeneral,
		Hint:   "who roasts",
		Cmds: []cmdSpec{
			{
				Name: "list", Usage: "roaster list", Summary: "the roasters", Touches: touchNothing,
				Examples: []string{"medewictl roaster list"},
			},
			{
				Name: "add", Usage: "roaster add NAME [--location CITY] [--website URL] [--notes TEXT]", Summary: "add a roaster; prints the new record, its id is the first #N",
				Touches: touchStore, Examples: []string{"medewictl roaster add 'Example Roasters' --location Berlin"},
			},
			{
				Name: "set", Usage: "roaster set ID [--name NAME] [--location CITY] [--website URL] [--notes TEXT]", Summary: "change the fields given",
				Touches: touchStore, Examples: []string{"medewictl roaster set 1 --website https://example.org"},
			},
		},
	},
	{
		Name: "coffee", Section: secInventory,
		Output: jsonGeneral,
		Hint:   "what you bought",
		Workflow: []string{
			"1. coffee add / coffee list        the coffee exists",
			"2. batch open COFFEE_ID            you opened a package (see 'medewictl batch --help')",
		},
		Cmds: []cmdSpec{
			{
				Name: "list", Usage: "coffee list", Summary: "the coffees", Touches: touchNothing,
				Examples: []string{"medewictl coffee list"},
			},
			{
				Name: "add", Usage: "coffee add NAME [--roaster ID] [--roasted DATE] [--frozen DATE] [--notes TEXT]", Summary: "add a coffee; DATE is 2026-11-24, today, ...",
				Touches: touchStore, Examples: []string{"medewictl coffee add 'House blend' --roaster 1 --roasted 2026-11-24"},
			},
			{
				Name: "set", Usage: "coffee set ID [--name NAME] [--roaster ID|none] [--roasted DATE|none] [--frozen DATE|none] [--notes TEXT]", Summary: "change the fields given",
				Touches: touchStore, Examples: []string{"medewictl coffee set 1 --roaster none"},
			},
		},
	},
	{
		Name: "batch", Section: secInventory,
		Output: append(append([]string{}, jsonGeneral...), "batch finish carries the daemon's \"warnings\" or \"cleared\"."),
		Hint:   "a package you opened: portioning, doses left",
		Workflow: []string{
			"1. coffee add / coffee list        the coffee exists",
			"2. batch open COFFEE_ID            you opened a package",
			"3. recipe add --batch ID ...       a first-guess recipe, on the open batch",
			"   recipe default ID               shots now link to it",
			"   (pull trial shots; weigh the doses on your scale; adjust with",
			"    recipe set ID --grind ...: each change is a new version, and",
			"    every trial shot keeps the version it was pulled with)",
			"4. batch portion ID --grams-in G --basket TEXT --doses N",
			"                                   you counted the doses; trial shots",
			"                                   before this do not use up doses",
		},
		Cmds: []cmdSpec{
			{
				Name: "list", Usage: "batch list [--all]", Summary: "the open batches (--all: with finished ones)", Touches: touchNothing,
				Examples: []string{"medewictl batch list", "medewictl batch list --all"},
			},
			{
				Name: "open", Usage: "batch open COFFEE_ID [--opened DATE]", Summary: "you opened a package of a coffee; prints the new record (its first #N is the batch's id, not the coffee's)", Touches: touchStore,
				Examples: []string{"medewictl batch open 3", "medewictl batch open 3 --opened yesterday"},
			},
			{
				Name: "portion", Usage: "batch portion ID --grams-in G --basket TEXT --doses N [--frozen DATE]", Summary: "record the portioning: dose weight, basket, number of doses", Touches: touchStore,
				Examples: []string{"medewictl batch portion 2 --grams-in 18 --basket 'IMS 18' --doses 12"},
			},
			{
				Name: "set", Usage: "batch set ID [--opened DATE] [--grams-in G] [--basket TEXT] [--doses N] [--frozen DATE]", Summary: "change the fields given", Touches: touchStore,
				Examples: []string{"medewictl batch set 2 --doses 11"},
			},
			{
				Name: "correct", Usage: "batch correct ID --by=N", Summary: "add N (may be negative) to the correction of the doses left", Touches: touchStore,
				Examples: []string{"medewictl batch correct 2 --by=-1"},
			},
			{
				Name: "finish", Usage: "batch finish ID", Summary: "the batch is used up", Touches: touchStore,
				Examples: []string{"medewictl batch finish 2"},
			},
			{
				Name: "reopen", Usage: "batch reopen ID", Summary: "undo finish", Touches: touchStore,
				Examples: []string{"medewictl batch reopen 2"},
			},
		},
	},
	{
		Name: "drink", Section: secBrewing,
		Output: jsonGeneral,
		Hint:   "what you make (cappuccino, ...)",
		Cmds: []cmdSpec{
			{
				Name: "list", Usage: "drink list", Summary: "the drinks", Touches: touchNothing,
				Examples: []string{"medewictl drink list"},
			},
			{
				Name: "add", Usage: "drink add NAME", Summary: "add a drink", Touches: touchStore,
				Examples: []string{"medewictl drink add cappuccino"},
			},
			{
				Name: "rename", Usage: "drink rename ID NAME", Summary: "rename a drink", Touches: touchStore,
				Examples: []string{"medewictl drink rename 1 'flat white'"},
			},
		},
	},
	{
		Name: "profile", Section: secBrewing,
		Output: append(append([]string{}, jsonGeneral...), "profile list is the array of profiles."),
		Hint:   "the pressure profiles you use",
		Workflow: []string{
			"The library holds what the machine held, and what you import; nothing is",
			"written to the machine.",
			"A profile is never changed or deleted: only its name, its \"made from\"",
			"and its archive mark are.",
		},
		Cmds: []cmdSpec{
			{
				Name: "list", Usage: "profile [list] [--all]", Summary: "the profile library (--all: with archived ones)", Touches: touchNothing,
				Examples: []string{"medewictl profile", "medewictl profile list --all"},
			},
			{
				Name: "show", Usage: "profile show ID", Summary: "the points, the lineage, the slots that hold it", Touches: touchNothing,
				Examples: []string{"medewictl profile show 4"},
			},
			{
				Name: "import", Usage: "profile import FILE|- [--label TEXT] [--name TEXT]", Summary: "add a profile to the library from a file of its fields (or profile show --format json); a known one is found again", Touches: touchStore,
				Examples: []string{"medewictl profile show 4 --format json > lever.json", "medewictl profile import lever.json --name 'Lever, from the old machine'"},
			},
			{
				Name: "set", Usage: "profile set ID [--name TEXT] [--made-from ID|none]", Summary: "change the name or the \"made from\" of a profile", Touches: touchStore,
				Examples: []string{"medewictl profile set 4 --name 'Gentle ramp' --made-from 2"},
			},
			{
				Name: "archive", Usage: "profile archive ID", Summary: "hide a profile from the library", Touches: touchStore,
				Examples: []string{"medewictl profile archive 4"},
			},
			{
				Name: "unarchive", Usage: "profile unarchive ID", Summary: "undo archive", Touches: touchStore,
				Examples: []string{"medewictl profile unarchive 4"},
			},
		},
	},
	{
		Name: "recipe", Section: secBrewing,
		Output: append(append([]string{}, jsonGeneral...), "recipe show is the recipe with a \"versions\" array; recipe add|set carry the daemon's", "\"warnings\" or \"cleared\". Not on recipe default|next."),
		Hint:   "a drink from one batch: temperature, grind, output, profile",
		Workflow: []string{
			"A change (recipe set) adds a version; a shot keeps the version it ran with.",
			"The default recipe is the one a new shot links to; the next recipe is",
			"the one the next shot links to, for 30 minutes, and then the default is",
			"back. See 'medewictl batch --help' for dialing in a new batch.",
			"--batch takes an open batch, portioned or not: dialing in is a recipe on",
			"the open batch.",
		},
		Cmds: []cmdSpec{
			{
				Name: "list", Usage: "recipe [list] [--all]", Summary: "the recipes (--all: with those of finished batches)", Touches: touchNothing,
				Examples: []string{"medewictl recipe", "medewictl recipe list --all"},
			},
			{
				Name: "add", Usage: "recipe add --batch ID --drink ID --temp C --grind TEXT --out G --profile ID [--dose NAME] [--dose-ml ML] [--note TEXT]", Summary: "a recipe for a drink from a batch", Touches: touchStore,
				Examples: []string{"medewictl recipe add --batch 2 --drink 1 --temp 93 --grind 14 --out 36 --profile 4"},
			},
			{
				Name: "set", Usage: "recipe set ID [--temp C] [--grind TEXT] [--out G] [--dose NAME] [--dose-ml ML|none] [--profile ID] [--note TEXT]", Summary: "adds a version; without --profile it keeps the current version's profile", Touches: touchStore,
				Examples: []string{"medewictl recipe set 5 --grind 13"},
			},
			{
				Name: "show", Usage: "recipe show ID", Summary: "the versions, newest first", Touches: touchNothing,
				Examples: []string{"medewictl recipe show 5"},
			},
			{
				Name: "default", Usage: "recipe default ID|none", Summary: "the recipe a new shot links to", Touches: touchStore,
				Examples: []string{"medewictl recipe default 5", "medewictl recipe default none"},
			},
			{
				Name: "next", Usage: "recipe next ID|none", Summary: "the recipe of the next shot, for 30 minutes", Touches: touchStore,
				Examples: []string{"medewictl recipe next 6"},
			},
			{
				Name: "describe", Usage: "recipe describe ID TEXT", Summary: "one line on how the drink tastes, for the panel; \"\" clears it", Touches: touchStore,
				Examples: []string{"medewictl recipe describe 5 'chocolate, mild acidity'"},
			},
		},
	},
	{
		Name: "brew", Section: secBrewing,
		Output: append(append([]string{}, jsonGeneral...), "brew points is the array of points (with --every, of buckets). Not on brew note."),
		Hint:   "the shots: list, show, curve, notes, weights, move to a recipe",
		Workflow: []string{
			"A shot links to a recipe once, when it ends: the default or the next one.",
			"To link it afterwards, use brew move. Only shots that started at or after",
			"the batch's portioning use up doses; trial shots before it do not.",
		},
		Cmds: []cmdSpec{
			{
				Name: "list", Usage: "brew list [--all] [--since T] [--until T] [--limit N]", Summary: "the newest brews (default 20) with their recipe; flushes only with --all", Touches: touchNothing,
				Notes:    []string{"Flushes are hidden unless --all; the limit counts the brews shown."},
				Examples: []string{"medewictl brew list", "medewictl brew list --since -1d", "medewictl brew list --all"},
			},
			{
				Name: "show", Usage: "brew show ID", Summary: "one brew, with what it reported and a levalog -s/-u line (UTC) for its raw log", Touches: touchNothing,
				Examples: []string{"medewictl brew show 415"},
			},
			{
				Name: "points", Usage: "brew points ID [--every SPAN]", Summary: "the brew's curve, one row per stored sample (--every 0.5s: one row per bucket)", Touches: touchNothing,
				Examples: []string{"medewictl brew points 415 --every 0.5s"},
			},
			{
				Name: "move", Usage: "brew move ID (--to RECIPE | --suggested | --none)", Summary: "link a brew to another recipe, or to none", Touches: touchStore,
				Notes:    []string{"--suggested: the recipe medewid kept when a linked shot did not fit its recipe but fitted exactly one other open recipe (brew show prints 'fits: ...'); an unlinked shot has none."},
				Examples: []string{"medewictl brew move 415 --to 5", "medewictl brew move 415 --suggested"},
			},
			{
				Name: "weigh", Usage: "brew weigh ID [--in G|none] [--out G|none]", Summary: "the weights of a brew; the one not given is kept", Touches: touchStore,
				Examples: []string{"medewictl brew weigh 415 --in 18 --out 36"},
			},
			{
				Name: "drop-suggestion", Usage: "brew drop-suggestion ID", Summary: "drop the suggested recipe; only brew move changes the link later", Touches: touchStore,
				Examples: []string{"medewictl brew drop-suggestion 415"},
			},
			{
				Name: "note", Usage: "brew note ID TEXT... | brew note --clear ID", Summary: "set the note of a brew (one line, at most 200 bytes), or remove it", Touches: touchStore,
				Examples: []string{"medewictl brew note 415 'channeled'", "medewictl brew note --clear 415"},
			},
		},
	},
	{
		Name: "machine", Section: secMachine,
		Output: append(append([]string{}, jsonGeneral...), "machine read is {\"read\", \"changed\"}; machine show is {\"read\", \"stale\",", "\"stale_label\", \"last_refusal\"}; machine history is the array of reads.", "Not on machine power, mark, release, reclaim."),
		Hint:   "status, power, release, read, mark",
		Cmds: []cmdSpec{
			{
				Name: "status", Usage: "machine status [--format json]", Summary: "the machine now: power, temperature, firmware, display, release and apply state", Touches: touchNothing,
				Notes:    []string{"ready is the boiler settled on the setpoint; machine_ready is the machine's own READY, which comes", "minutes later and is not sent for a profile with its own lower PID 1 setpoint. status shows \"hot and ready\"", "when either is set."},
				Examples: []string{"medewictl machine status"},
			},
			{
				Name: "power", Usage: "machine power active|eco|standby", Summary: "switch the machine's power state", Touches: touchPower,
				Examples: []string{"medewictl machine power eco"},
			},
			{
				Name: "release", Usage: "machine release [--until TIME]", Summary: "free the machine (default +1h; e.g. +1h30min, 15:00)", Touches: touchRelease,
				Examples: []string{"medewictl machine release --until +2h"},
			},
			{
				Name: "reclaim", Usage: "machine reclaim", Summary: "take the machine back now", Touches: touchReclaim,
				Examples: []string{"medewictl machine reclaim"},
			},
			{
				Name: "mark", Usage: "machine mark TEXT...", Summary: "note TEXT in medewid's raw traffic log", Touches: touchLog,
				Examples: []string{"medewictl machine mark 'descaled just now'"},
			},
			{
				Name: "read", Usage: "machine read", Summary: "read the machine's profiles and doses now", Touches: touchRead,
				Examples: []string{"medewictl machine read"},
			},
			{
				Name: "show", Usage: "machine show", Summary: "the last read; STALE when the machine has moved on", Touches: touchNothing,
				Examples: []string{"medewictl machine show"},
			},
			{
				Name: "history", Usage: "machine history [--limit N]", Summary: "one line per read, newest first", Touches: touchNothing,
				Examples: []string{"medewictl machine history --limit 5"},
			},
		},
	},
	{
		Name: "settings", Section: secMachine,
		Output: append(append([]string{}, jsonGeneral...), "settings apply --dry-run is the plan and settings apply --status the apply (null if none).", "In apply, --json FILE is the plan's input, --format json the output.", "Not on settings show, settings backup, apply --confirm|--retry|--rollback|--close."),
		Hint:   "show, back up and change the machine's settings",
		Workflow: []string{
			"A confirm restarts the controller: the machine is away for about a minute and",
			"comes back as after a power-on. It needs the person's own yes, every time.",
			"PATH is a setting's path as levabak show prints it. Take a backup, list it:",
			"    medewictl settings backup --out DIR",
			"    levabak show --path 'PID 1/' DIR     # the settings of one menu, with their paths",
			"To check a plan's paths and values offline, with no image written:",
			"    levabak write --check --newest --set 'PATH=VALUE' DIR   # levabak write --help",
			"VALUE is a number as levabak show prints it; the unit may be left out",
			"(50 or 50min); - means \"not set\" where the setting has that.",
		},
		Cmds: []cmdSpec{
			{
				Name: "show", Usage: "settings show [--path PREFIX]", Summary: "the settings an apply can set, read from the machine now, as the JSON object apply --json takes", Touches: touchRead,
				Examples: []string{"medewictl settings show > settings.json", "medewictl settings show --path 'PID 1/'"},
			},
			{
				Name: "backup", Usage: "settings backup [--out DIR|-] [--note TEXT] [--only mcu|mcm]", Summary: "save MCu and MCm, or with --only one of them; --out defaults to $MEDEWICTL_BACKUP_DIR", Touches: touchRead,
				Examples: []string{"medewictl settings backup --out ~/backups --note before-descale", "medewictl settings backup --only mcm --out ~/backups --note after-step"},
			},
			{
				Name: "apply", Usage: "settings apply (--set 'PATH=VALUE' ... | --json FILE | --confirm ID | --retry ID | --rollback ID | --close | --status) [--dry-run] [--out DIR] [--yes]",
				Summary: "change settings: a plan and its cost, a backup, then a confirm by the plan's id", Touches: touchRestore,
				Notes: []string{
					"--confirm, --retry and --rollback restart the controller: away about a minute,",
					"back as after a power-on (it heats, cold mode is lost); each needs the",
					"person's own yes, every time. --close only when the person says so.",
					"PATH is a setting's path as levabak show prints it.",
					"Some names appear in more than one menu; the unit tells them apart",
					"(minutes, degrees).",
					"VALUE is a number as levabak show prints it; the unit may be left out",
					"(50 or 50min); - means \"not set\" where the setting has that.",
					"Some words stand for their number (End: STOP; see levabak write --help);",
					"a switch takes on and off (Profiles/Execute PI=off), not the MCu's /.",
					"Times take minutes and seconds (03m:30s, 3:30, 00m:02.5s) or seconds (2.5s);",
					"a pump power is a phase angle (88 or 88°), not a flow rate; a",
					"Ramp & Soak target is PID, -, an output (40%) or a setpoint (105.0°).",
					"medewictl settings show writes the menu's forms (00m:02.5s, SUSTAIN, on, -),",
					"and the plan shows old and new values that way (SUSTAIN (1), on, -).",
					"The warm-up flushes and the Ramp & Soak points stay as the menu keeps",
					"them: active ones first, sorted by time; a plan that breaks that order",
					"is refused (set Duration 0 to switch a flush off).",
					"A value that would change the entry to one outside the range the menu",
					"offers is refused, where the layout knows one (levabak layout, column",
					"range); setting the value the machine already holds is no change. With",
					"--allow-out-of-range the plan takes it, marks its line OUT OF RANGE and",
					"warns: how the firmware treats it is not known. It lifts the range check",
					"only, and only for the plan it is given with; a retry or rollback sends",
					"the stored image as it is.",
					"--json FILE (- for stdin) is one JSON object of strings, {\"PATH\": \"VALUE\"};",
					"a key given twice: the last wins; settings show writes one with every setting.",
					"--confirm ID prints the plan first, then asks, or (--yes: the barista said",
					"yes to it) goes on. --retry sends the new settings of an open apply again,",
					"--rollback the old ones, --close closes it without a restore. --status shows",
					"the current or last apply; with --out, it saves its pre-apply backup: the",
					"settings from before the apply, not a new read of the machine. A plan saves",
					"a backup first (--out, default $MEDEWICTL_BACKUP_DIR).",
				},
				Examples: []string{
					"medewictl settings apply --dry-run --set 'PID 1/Eco=79'",
					"medewictl settings apply --out ~/backups --set 'PID 1/Eco=79'",
					"medewictl settings apply --json settings.json",
				},
			},
		},
	},
	{
		Name: "maintenance", Section: secMachine,
		Output: jsonGeneral,
		Hint:   "log of backflushes, descales, part changes",
		Workflow: []string{
			"KIND is backflush-water, backflush-detergent, descale, group-gasket,",
			"shower-screen or water-filter.",
		},
		Cmds: []cmdSpec{
			{
				Name: "last", Usage: "maintenance [last]", Summary: "the last time each kind was done, never if not", Touches: touchNothing,
				Examples: []string{"medewictl maintenance"},
			},
			{
				Name: "list", Usage: "maintenance list [--kind KIND] [--since T] [--until T] [--limit N]", Summary: "the log, newest first (default 20)", Touches: touchNothing,
				Examples: []string{"medewictl maintenance list --kind descale"},
			},
			{
				Name: "add", Usage: "maintenance add KIND [--at TIME] [--note TEXT]", Summary: "enter what was done (--at default: now)", Touches: touchStore,
				Examples: []string{"medewictl maintenance add backflush-water"},
			},
			{
				Name: "set", Usage: "maintenance set ID [--kind KIND] [--at TIME] [--note TEXT]", Summary: "correct an entry", Touches: touchStore,
				Examples: []string{"medewictl maintenance set 7 --at yesterday"},
			},
			{
				Name: "remove", Usage: "maintenance remove ID", Summary: "delete a wrong entry", Touches: touchStore,
				Examples: []string{"medewictl maintenance remove 7"},
			},
		},
	},
}

// jsonGeneral is what every group page with --format json says first.
var jsonGeneral = []string{
	"--format json, after the action, on every command that prints a record or a list:",
	"one JSON document on stdout, in two-space indent, with the daemon's own field",
	"names; an object for one record, an array for a list ([] when empty); text stays",
	"the default. A failed command prints no document, only its error on stderr.",
	"Every record has an \"id\": ID=$(medewictl batch open 3 --format json | jq .id)",
}

// footer is the shared paragraph on the bare page.
const footer = `Exit codes: 0 success, 1 failure (or: check found problems), 2 usage error.
Options before the command: --url U, --cert F, --key F, --ca F, --insecure.
Defaults come from $MEDEWID_URL (e.g. https://brewhost:8443),
$MEDEWICTL_CERT, $MEDEWICTL_KEY and $MEDEWICTL_CA; unset cert,
key and ca fall back to client.crt, client.key and ca.crt in
$XDG_CONFIG_HOME/medewi (~/.config/medewi).
--insecure talks plain HTTP to a medewid started with --insecure-http
(e.g. --url http://127.0.0.1:8080); it never skips certificate checks.

--format json (after the action) gives one JSON document on most commands; the
group pages say which and in what shape.

Run 'medewictl GROUP --help' for a group's commands.`

// writeBare prints the bare page: the groups under their sections.
func writeBare(w io.Writer) {
	_, _ = fmt.Fprintln(w, "medewictl: espresso machine recipes, shots and settings")
	width := 0
	for _, g := range groups {
		width = max(width, len(g.Name))
	}
	section := ""
	for _, g := range groups {
		if g.Section != section {
			section = g.Section
			_, _ = fmt.Fprintf(w, "\n%s\n", section)
		}
		_, _ = fmt.Fprintf(w, "  %-*s  %s\n", width, g.Name, g.Hint)
	}
	_, _ = fmt.Fprintf(w, "\n%s\n", footer)
}

// writeGroup prints the page of one group; false if there is none.
func writeGroup(w io.Writer, name string) bool {
	for _, g := range groups {
		if g.Name != name {
			continue
		}
		_, _ = fmt.Fprintf(w, "medewictl %s: %s\n", g.Name, g.Hint)
		if len(g.Workflow) > 0 {
			_, _ = fmt.Fprintln(w, "\nWorkflow")
			for _, l := range g.Workflow {
				_, _ = fmt.Fprintf(w, "  %s\n", l)
			}
		}
		_, _ = fmt.Fprintln(w, "\nCommands")
		for _, c := range g.Cmds {
			_, _ = fmt.Fprintf(w, "  %s\n", c.Usage)
			_, _ = fmt.Fprintf(w, "      %s\n", c.Summary)
		}
		if len(g.Output) > 0 {
			_, _ = fmt.Fprintln(w, "\nOutput")
			for _, l := range g.Output {
				_, _ = fmt.Fprintf(w, "  %s\n", l)
			}
		}
		_, _ = fmt.Fprintln(w, "\nExamples")
		for _, c := range g.Cmds {
			for _, ex := range c.Examples {
				_, _ = fmt.Fprintf(w, "  %s\n", ex)
			}
		}
		_, _ = fmt.Fprintf(w, "\nRun 'medewictl %s CMD --help' for the options.\n", g.Name)
		return true
	}
	return false
}

// lookupCmd finds a command by its group and name ("" for a bare form).
func lookupCmd(group, name string) (cmdSpec, bool) {
	for _, g := range groups {
		if g.Name != group {
			continue
		}
		for _, c := range g.Cmds {
			if c.Name == name {
				return c, true
			}
		}
	}
	return cmdSpec{}, false
}

// writeCmdHead prints a command page above its option list: summary and
// usage line.
func writeCmdHead(w io.Writer, c cmdSpec) {
	_, _ = fmt.Fprintf(w, "%s\n\nusage: medewictl %s\n", c.Summary, c.Usage)
	if len(c.Notes) > 0 {
		_, _ = fmt.Fprintf(w, "\n%s\n", strings.Join(c.Notes, "\n"))
	}
}

// writeCmdTail prints a command page below its option list: touches and
// examples.
func writeCmdTail(w io.Writer, c cmdSpec) {
	_, _ = fmt.Fprintf(w, "\nTouches: %s\n", c.Touches)
	if len(c.Examples) > 0 {
		_, _ = fmt.Fprintf(w, "\nExamples:\n  %s\n", strings.Join(c.Examples, "\n  "))
	}
}
