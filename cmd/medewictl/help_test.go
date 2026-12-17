package main

import (
	"bytes"
	"regexp"
	"strings"
	"testing"

	"github.com/thomasbach-dev/medewi/backup"
)

// Every --set example in the help names a setting that the 3.2 layout
// knows, so that a copied example gives a plan and not a refusal.
func TestHelpExamplesNameRealSettings(t *testing.T) {
	l, ok := backup.LayoutFor("3.2")
	if !ok {
		t.Fatal("no layout for 3.2")
	}
	known := map[string]bool{}
	for _, e := range append(append([]backup.Entry{}, l.Entries...), l.State.Entries...) {
		if e.MCuPath != "" {
			known[e.MCuPath] = true
		}
	}
	var buf bytes.Buffer
	writeGroup(&buf, "settings")
	found := regexp.MustCompile(`--set '([^'=]+)=[^']*'`).FindAllStringSubmatch(buf.String(), -1)
	examples := 0
	for _, m := range found {
		if m[1] == "PATH" {
			continue
		}
		examples++
		if !known[m[1]] {
			t.Errorf("the help's example sets %q, which the 3.2 layout does not know", m[1])
		}
	}
	if examples == 0 {
		t.Fatal("the help has no --set example")
	}
}

// The group pages name every command of the profile library, machine
// reads, recipes and brews.
func TestHelpNamesProfileCommands(t *testing.T) {
	var buf bytes.Buffer
	for _, g := range []string{"machine", "profile", "recipe", "brew"} {
		writeGroup(&buf, g)
	}
	for _, want := range []string{
		"machine read", "machine show", "machine history [--limit N]",
		"profile [list] [--all]", "profile show ID", "profile set ID [--name TEXT] [--made-from ID|none]",
		"profile archive ID", "profile unarchive ID", "--profile ID",
		"recipe default ID|none", "recipe next ID|none", "recipe describe ID TEXT",
		"brew list [--all] [--since T] [--until T] [--limit N]", "brew show ID", "brew points ID [--every SPAN]",
		"brew move ID (--to RECIPE | --suggested | --none)",
		"brew weigh ID [--in G|none] [--out G|none]", "brew drop-suggestion ID",
	} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("the help lacks %q", want)
		}
	}
}

// The apply help carries the hard rule: a restart needs the person's own
// yes every time.
func TestApplyHelpStatesTheRestartRule(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{"settings", "apply", "--help"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d, %q", code, errb.String())
	}
	text := strings.Join(strings.Fields(out.String()+errb.String()), " ")
	for _, want := range []string{
		"--confirm, --retry and --rollback restart the controller: away about a minute, back as after a power-on (it heats, cold mode is lost); each needs the person's own yes, every time. --close only when the person says so.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("apply help lacks %q:\n%s", want, text)
		}
	}
}

func TestReclaimTouchesItsOwnWording(t *testing.T) {
	c, ok := lookupCmd("machine", "reclaim")
	if !ok || c.Touches == lookupTouches("release") {
		t.Errorf("reclaim touches %q", c.Touches)
	}
}

func lookupTouches(name string) string {
	c, _ := lookupCmd("machine", name)
	return c.Touches
}
