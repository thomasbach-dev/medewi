package main

import "testing"

const recipeOneDescribed = recipeOneBody + `,"description":"spicy, dark chocolate"}`

func TestRecipeDescribe(t *testing.T) {
	srv := newInvServer(t, nil)
	srv.reply = recipeOneDescribed
	code, out, errs := execAt(t, srv, "recipe", "describe", "1", "spicy, dark chocolate")
	if code != 0 || out != "medium roast A / cappuccino: spicy, dark chocolate\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errs)
	}
	reqs := srv.seen()
	if last := reqs[len(reqs)-1]; last.method != "PUT" || last.path != "/api/recipes/1" ||
		last.body != `{"description":"spicy, dark chocolate"}` {
		t.Errorf("request = %+v", last)
	}

	srv.reply = recipeOne
	code, out, errs = execAt(t, srv, "recipe", "describe", "1", "")
	if code != 0 || out != "medium roast A / cappuccino: no description\n" {
		t.Errorf("clear: exit %d, stdout %q, stderr %q", code, out, errs)
	}
	reqs = srv.seen()
	if last := reqs[len(reqs)-1]; last.body != `{"description":""}` {
		t.Errorf("clear request = %+v", last)
	}

	for _, args := range [][]string{{"recipe", "describe"}, {"recipe", "describe", "1"}, {"recipe", "describe", "x", "text"}} {
		if code, _, errs := execAt(t, srv, args...); code != 2 {
			t.Errorf("%v: exit %d, stderr %q; want 2", args, code, errs)
		}
	}
}

func TestRecipeListShowsDescription(t *testing.T) {
	srv := newInvServer(t, map[string]string{
		"/api/recipes":   "[" + recipeOneDescribed + "]",
		"/api/recipes/1": recipeOneBody + `,"description":"spicy, dark chocolate","versions":[]}`,
	})
	want := recipeOneLines + "             description: spicy, dark chocolate\n"
	code, out, errs := execAt(t, srv, "recipe")
	if code != 0 || out != want+noDefaultLine {
		t.Errorf("list: exit %d, stdout %q, stderr %q", code, out, errs)
	}
	code, out, errs = execAt(t, srv, "recipe", "show", "1")
	if code != 0 || out != want {
		t.Errorf("show: exit %d, stdout %q, stderr %q", code, out, errs)
	}
}
