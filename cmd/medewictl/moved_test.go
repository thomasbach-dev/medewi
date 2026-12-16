package main

import (
	"bytes"
	"testing"
)

func TestMovedNames(t *testing.T) {
	for _, tc := range []struct{ old, new string }{
		{"note", "brew note"},
		{"brews", "brew list"},
		{"power", "machine power"},
		{"release", "machine release"},
		{"reclaim", "machine reclaim"},
		{"mark", "machine mark"},
		{"backup", "settings backup"},
		{"apply", "settings apply"},
	} {
		var out, errb bytes.Buffer
		code := run([]string{tc.old, "--whatever"}, &out, &errb)
		want := "medewictl: " + tc.old + " moved to: " + tc.new + "\n"
		if code != 2 || out.Len() != 0 || errb.String() != want {
			t.Errorf("%s: exit %d, stdout %q, stderr %q; want 2 and %q", tc.old, code, out.String(), errb.String(), want)
		}
	}
}

func TestSettingsOptionMovedHint(t *testing.T) {
	var out, errb bytes.Buffer
	code := run([]string{"settings", "--path", "X"}, &out, &errb)
	want := "medewictl: settings moved to: settings show\n"
	if code != 2 || out.Len() != 0 || errb.String() != want {
		t.Errorf("exit %d, stdout %q, stderr %q; want 2 and %q", code, out.String(), errb.String(), want)
	}
}

// Every registered command is in the table, and each of its actions in the
// table answers --help; the reverse waits for the commands later tasks add.
func TestRegisteredInTable(t *testing.T) {
	inTable := map[string]bool{}
	for _, g := range groups {
		inTable[g.Name] = true
	}
	for name := range recordCommands {
		if !inTable[name] {
			t.Errorf("command %q is registered but not in the table", name)
		}
	}
	for _, g := range groups {
		if _, ok := recordCommands[g.Name]; !ok || g.Name == "status" || g.Name == "export" {
			continue
		}
		for _, c := range g.Cmds {
			if c.Name == "" {
				continue
			}
			var out, errb bytes.Buffer
			code := run([]string{g.Name, c.Name, "--help"}, &out, &errb)
			if code != 0 {
				t.Errorf("%s %s --help: exit %d, stderr %q", g.Name, c.Name, code, errb.String())
			}
		}
	}
}
