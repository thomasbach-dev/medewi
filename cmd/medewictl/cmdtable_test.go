package main

import (
	"bytes"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Every --since/--until value in a help example must be one the commands
// accept: a bare span like 7d is not (it needs a sign or "ago").
func TestExampleTimesParse(t *testing.T) {
	re := regexp.MustCompile(`--(since|until)(?:=|\s+)("[^"]*"|'[^']*'|\S+)`)
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.Local)
	var lines []string
	for _, g := range groups {
		for _, c := range g.Cmds {
			lines = append(lines, c.Examples...)
			for _, n := range c.Notes {
				if strings.HasPrefix(n, "    ") { // an example line, not prose
					lines = append(lines, n)
				}
			}
		}
	}
	found := 0
	for _, l := range lines {
		for _, m := range re.FindAllStringSubmatch(l, -1) {
			found++
			v := strings.Trim(m[2], `"'`)
			if _, err := timeOpt(m[1], v, now); err != nil {
				t.Errorf("example %q: %v", l, err)
			}
		}
	}
	if found == 0 {
		t.Error("no --since/--until example found: the pattern is stale")
	}
}

func TestBarePageSections(t *testing.T) {
	var b bytes.Buffer
	writeBare(&b)
	out := b.String()
	last := -1
	for _, h := range []string{"Overview", "Inventory (set up in this order)", "Brewing", "Machine"} {
		i := strings.Index(out, "\n"+h+"\n")
		if i < 0 || i < last {
			t.Fatalf("section %q missing or out of order in:\n%s", h, out)
		}
		last = i
	}
	for _, g := range groups {
		if !strings.Contains(out, "  "+g.Name+" ") || !strings.Contains(out, g.Hint) {
			t.Errorf("bare page lacks %q with its hint %q", g.Name, g.Hint)
		}
	}
	for _, bad := range []string{"--grams-in", "--basket"} {
		if strings.Contains(out, bad) {
			t.Errorf("bare page names the option %s", bad)
		}
	}
	for _, want := range []string{"Run 'medewictl GROUP --help'", "MEDEWID_URL", "Exit codes"} {
		if !strings.Contains(out, want) {
			t.Errorf("bare page footer lacks %q", want)
		}
	}
}

func TestEveryGroupHasPage(t *testing.T) {
	for _, g := range groups {
		var b bytes.Buffer
		if !writeGroup(&b, g.Name) {
			t.Errorf("no page for %s", g.Name)
			continue
		}
		for _, c := range g.Cmds {
			if !strings.Contains(b.String(), c.Usage) {
				t.Errorf("%s page lacks %q", g.Name, c.Usage)
			}
		}
		if !strings.Contains(b.String(), "Run 'medewictl "+g.Name) {
			t.Errorf("%s page lacks the pointer to the options", g.Name)
		}
	}
	if writeGroup(&bytes.Buffer{}, "nonesuch") {
		t.Error("page for an unknown group")
	}
}

func TestTableUsageMatchesCommands(t *testing.T) {
	for _, g := range groups {
		for _, c := range g.Cmds {
			if !strings.HasPrefix(c.Usage, g.Name) {
				t.Errorf("%s %q: usage %q does not start with the group", g.Name, c.Name, c.Usage)
			}
			if c.Summary == "" || c.Touches == "" {
				t.Errorf("%s %q: summary or touches empty", g.Name, c.Name)
			}
			if c.Name != "" && len(c.Examples) == 0 {
				t.Errorf("%s %s: no examples", g.Name, c.Name)
			}
			if got, ok := lookupCmd(g.Name, c.Name); !ok || got.Usage != c.Usage {
				t.Errorf("lookupCmd(%q, %q) = %v, %v", g.Name, c.Name, got.Usage, ok)
			}
		}
	}
}

func TestBatchPageWritesDownTheOrder(t *testing.T) {
	var b bytes.Buffer
	writeGroup(&b, "batch")
	inOrder(t, b.String(), "1. coffee add", "2. batch open", "3. recipe add --batch", "4. batch portion")
}

// The value rules of an apply are on its page, in the old help's words.
func TestSettingsApplyPageHasValueRules(t *testing.T) {
	spec, ok := lookupCmd("settings", "apply")
	if !ok {
		t.Fatal("no settings apply entry")
	}
	var b bytes.Buffer
	writeCmdHead(&b, spec)
	page := strings.ReplaceAll(b.String(), "\n", " ")
	for _, want := range []string{
		"the unit tells them apart",
		"End: STOP", "a switch takes on and off",
		"03m:30s", "or seconds (2.5s)", "a pump power is a phase angle (88 or 88°), not a flow rate",
		"Ramp & Soak target is PID, -, an output (40%) or a setpoint (105.0°)",
		"SUSTAIN (1), on, -",
		"active ones first, sorted by time", "set Duration 0 to switch a flush off",
		"outside the range the menu", "OUT OF RANGE", "It lifts the range check",
		"a retry or rollback sends the stored image as it is",
		"a key given twice: the last wins",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("settings apply page lacks %q", want)
		}
	}
}

func TestFormatJSONDocumented(t *testing.T) {
	for g, want := range map[string]string{
		"batch":    "jq .id",
		"recipe":   `"versions" array`,
		"machine":  `"stale_label"`,
		"brew":     "array of points",
		"settings": "--dry-run is the plan",
	} {
		var b bytes.Buffer
		writeGroup(&b, g)
		if p := b.String(); !strings.Contains(p, "--format json") || !strings.Contains(p, want) {
			t.Errorf("%s page lacks --format json or %q", g, want)
		}
	}
	var b bytes.Buffer
	writeBare(&b)
	if !strings.Contains(b.String(), "--format json") {
		t.Error("bare page does not point at --format json")
	}
}
