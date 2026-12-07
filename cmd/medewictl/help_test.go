package main

import (
	"bytes"
	"regexp"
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
	usage(&buf)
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
