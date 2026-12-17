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
		for _, args := range [][]string{{tc.old}, {tc.old, "--whatever"}} {
			var out, errb bytes.Buffer
			code := run(args, &out, &errb)
			want := "medewictl: " + tc.old + " moved to: " + tc.new + "\n"
			if code != 2 || out.Len() != 0 || errb.String() != want {
				t.Errorf("%q: exit %d, stdout %q, stderr %q; want 2 and %q", args, code, out.String(), errb.String(), want)
			}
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
// table answers --help; and every group in the table is dispatchable.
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
		if _, ok := recordCommands[g.Name]; !ok {
			t.Errorf("group %q is in the table but not dispatchable", g.Name)
			continue
		}
		for _, c := range g.Cmds {
			// A bare form (status, check, export) has no action name.
			args := []string{g.Name, "--help"}
			if c.Name != "" {
				args = []string{g.Name, c.Name, "--help"}
			}
			var out, errb bytes.Buffer
			if code := run(args, &out, &errb); code != 0 {
				t.Errorf("%v: exit %d, stderr %q", args, code, errb.String())
			}
		}
	}
}
