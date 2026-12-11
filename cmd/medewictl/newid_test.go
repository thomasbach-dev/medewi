package main

import (
	"regexp"
	"strings"
	"testing"
)

// firstID is how a script takes the new id: the first #N of the first line
// of stdout (docs/cli-conventions.md, "New ids").
var firstID = regexp.MustCompile(`^[^#\n]*#(\d+)`)

func TestNewIDIsFirstOnFirstLine(t *testing.T) {
	for _, c := range []struct {
		name  string
		reply string
		args  []string
		id    string
	}{
		{"roaster add", `{"id":7,"name":"Roaster One","location":"","website":"","notes":""}`, []string{"roaster", "add", "Roaster One"}, "7"},
		{
			"coffee add", `{"id":8,"name":"medium roast A","roaster_id":7,"roaster_name":"Roaster One","roasted_on":null,"first_frozen_on":null,"notes":""}`,
			[]string{"coffee", "add", "medium roast A"},
			"8",
		},
		{"batch open", strings.Replace(batchOpened, `"id":4`, `"id":9`, 1), []string{"batch", "open", "3"}, "9"},
		{"drink add", `{"id":10,"name":"espresso"}`, []string{"drink", "add", "espresso"}, "10"},
		{
			"recipe add", strings.Replace(recipeOne, `"id":1,`, `"id":11,`, 1),
			[]string{"recipe", "add", "--batch", "3", "--drink", "1", "--temp", "92", "--grind", "2.4", "--out", "45", "--profile", "1"},
			"11",
		},
	} {
		srv := newInvServer(t, nil)
		srv.reply = c.reply
		code, out, errs := execAt(t, srv, c.args...)
		if code != 0 {
			t.Errorf("%s: exit %d, %s", c.name, code, errs)
			continue
		}
		first, _, _ := strings.Cut(out, "\n")
		if m := firstID.FindStringSubmatch(first); m == nil || m[1] != c.id {
			t.Errorf("%s: first line %q, want the id %s as its first #N", c.name, first, c.id)
		}
	}
}
