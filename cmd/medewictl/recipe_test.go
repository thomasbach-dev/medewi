package main

import (
	"strings"
	"testing"
	"time"
)

const (
	recipeOneBody = `{"id":1,"batch_id":3,"drink_id":1,"coffee_name":"medium roast A","drink_name":"cappuccino",` +
		`"grams_in":18,"doses_left":14,"batch_finished":false,"created_at":"2026-12-05T07:02:00Z","ratio":2.5,` +
		`"current":{"id":2,"seq":2,"created_at":"2026-12-07T08:10:00Z","temperature_c":92,"grind":"2.4",` +
		`"target_out_g":45,"dose":"Dbl Espresso","dose_volume_ml":62,"note":"first try",` +
		`"profile_id":1,"profile_name":"TEST A","profile_label":"TEST A"}`
	recipeOne = recipeOneBody + `}`
	recipeTwo = `{"id":2,"batch_id":4,"drink_id":2,"coffee_name":"dark roast B","drink_name":"espresso",` +
		`"grams_in":null,"doses_left":null,"batch_finished":true,"created_at":"2026-12-05T07:02:00Z","ratio":null,` +
		`"current":{"id":3,"seq":1,"created_at":"2026-12-05T07:02:00Z","temperature_c":89,"grind":"1.9",` +
		`"target_out_g":32,"dose":"Espresso","dose_volume_ml":41,"note":""}}`
	recipeOneShow = recipeOneBody + `,"versions":[` +
		`{"id":1,"seq":1,"created_at":"2026-12-05T07:02:00Z","temperature_c":92,"grind":"2.4","target_out_g":45,` +
		`"dose":"Dbl Espresso","dose_volume_ml":62,"note":""},` +
		`{"id":2,"seq":2,"created_at":"2026-12-07T08:10:00Z","temperature_c":93,"grind":"2.2","target_out_g":45,` +
		`"dose":"Dbl Espresso","dose_volume_ml":62,"note":"a bit sour","profile_id":1,"profile_name":"TEST A","profile_label":"TEST A"}]}`
)

const recipeOneLines = "open     #1  medium roast A / cappuccino  (batch #3)   18.0 g in  grind 2.4\n" +
	"             92.0 °C, profile \"TEST A\", 45 g out (1:2.5), Dbl Espresso 62 ml\n" +
	"             doses left: 14\n"

// local is the text of a UTC time as the test machine's zone shows it.
func local(t *testing.T, utc string) string {
	t.Helper()
	ts, err := time.Parse(time.RFC3339, utc)
	if err != nil {
		t.Fatal(err)
	}
	return ts.In(time.Local).Format("2006-01-02 15:04")
}

func TestRecipeAdd(t *testing.T) {
	srv := newInvServer(t, nil)
	srv.reply = recipeOne
	code, out, errs := execAt(t, srv, "recipe", "add", "--batch", "3", "--drink", "1", "--temp", "92",
		"--grind", "2.4", "--out", "45", "--dose", "Dbl Espresso", "--dose-ml", "62", "--profile", "1")
	if code != 0 {
		t.Fatalf("exit %d, %s", code, errs)
	}
	r := srv.seen()[0]
	want := `{"batch_id":3,"drink_id":1,"version":{"temperature_c":92,"grind":"2.4","target_out_g":45,` +
		`"dose":"Dbl Espresso","dose_volume_ml":62,"note":"","profile_id":1}}`
	if r.method != "POST" || r.path != "/api/recipes" || r.body != want {
		t.Errorf("sent %+v, want body %s", r, want)
	}
	if out != recipeOneLines {
		t.Errorf("stdout %q, want %q", out, recipeOneLines)
	}

	n := len(srv.seen())
	code, _, errs = execAt(t, srv, "recipe", "add", "--batch", "3", "--drink", "1", "--temp", "92", "--out", "45", "--profile", "1")
	if code != 2 || !strings.Contains(errs, "--grind") || len(srv.seen()) != n {
		t.Errorf("no --grind: exit %d, stderr %q, requests %d->%d", code, errs, n, len(srv.seen()))
	}
}

func TestRecipeAddNeedsAProfile(t *testing.T) {
	srv := newInvServer(t, nil)
	code, _, errs := execAt(t, srv, "recipe", "add", "--batch", "3", "--drink", "1", "--temp", "92",
		"--grind", "2.4", "--out", "45")
	if code != 2 || !strings.Contains(errs, "--profile") || len(srv.seen()) != 0 {
		t.Errorf("no --profile: exit %d, stderr %q, requests %d", code, errs, len(srv.seen()))
	}
}

func TestRecipeSetProfile(t *testing.T) {
	srv := newInvServer(t, map[string]string{"/api/recipes/1": recipeOneShow})
	srv.reply = `{"id":3,"seq":3,"created_at":"2026-12-07T09:00:00Z","temperature_c":92,"grind":"2.4","target_out_g":45,` +
		`"dose":"Dbl Espresso","dose_volume_ml":62,"note":"","profile_id":2,"profile_name":"soak, 2 s shorter","profile_label":"TEST B"}`
	code, out, errs := execAt(t, srv, "recipe", "set", "1", "--profile", "2")
	if code != 0 {
		t.Fatalf("exit %d, %s", code, errs)
	}
	if _, m := srv.lastWrite(t); m["profile_id"] != float64(2) || m["grind"] != "2.4" {
		t.Errorf("body %v", m)
	}
	if !strings.Contains(out, `92.0 °C, profile "soak, 2 s shorter", grind 2.4`) {
		t.Errorf("stdout %q", out)
	}

	// Without the flag, the current version's profile is carried over.
	if code, _, errs = execAt(t, srv, "recipe", "set", "1", "--temp", "93"); code != 0 {
		t.Fatalf("exit %d, %s", code, errs)
	}
	if _, m := srv.lastWrite(t); m["profile_id"] != float64(1) {
		t.Errorf("carried body %v", m)
	}

	// A current version without a profile needs the flag.
	bare := strings.Replace(recipeOneShow, `"note":"first try","profile_id":1,"profile_name":"TEST A","profile_label":"TEST A"}`,
		`"note":"first try","profile_id":null,"profile_name":"","profile_label":""}`, 1)
	srv = newInvServer(t, map[string]string{"/api/recipes/1": bare})
	code, _, errs = execAt(t, srv, "recipe", "set", "1", "--temp", "93")
	if code != 2 || errs != "medewictl: the recipe's current version has no profile; give --profile\n" || len(srv.seen()) != 1 {
		t.Errorf("no profile: exit %d, stderr %q, requests %d", code, errs, len(srv.seen()))
	}
}

func TestRecipeSetAddsAVersion(t *testing.T) {
	srv := newInvServer(t, map[string]string{"/api/recipes/1": recipeOneShow})
	srv.reply = `{"id":3,"seq":3,"created_at":"2026-12-07T09:00:00Z","temperature_c":92,"grind":"2.2","target_out_g":45,` +
		`"dose":"Dbl Espresso","dose_volume_ml":62,"note":"a bit sour"}`
	code, _, errs := execAt(t, srv, "recipe", "set", "1", "--grind", "2.2", "--note", "a bit sour")
	if code != 0 {
		t.Fatalf("exit %d, %s", code, errs)
	}
	reqs := srv.seen()
	if len(reqs) != 2 || reqs[0].method != "GET" || reqs[0].path != "/api/recipes/1" ||
		reqs[1].method != "POST" || reqs[1].path != "/api/recipes/1/versions" {
		t.Fatalf("requests %+v", reqs)
	}
	want := `{"temperature_c":92,"grind":"2.2","target_out_g":45,"dose":"Dbl Espresso","dose_volume_ml":62,"note":"a bit sour","profile_id":1}`
	if reqs[1].body != want {
		t.Errorf("body %s, want %s", reqs[1].body, want)
	}

	if code, _, errs = execAt(t, srv, "recipe", "set", "1", "--temp", "93"); code != 0 {
		t.Fatalf("exit %d, %s", code, errs)
	}
	_, m := srv.lastWrite(t)
	if m["temperature_c"] != float64(93) || m["note"] != "" || m["grind"] != "2.4" {
		t.Errorf("body %v", m)
	}

	if code, _, errs = execAt(t, srv, "recipe", "set", "1", "--dose-ml", "none"); code != 0 {
		t.Fatalf("exit %d, %s", code, errs)
	}
	if r, m := srv.lastWrite(t); m["dose_volume_ml"] != nil || !strings.Contains(r.body, `"dose_volume_ml":null`) {
		t.Errorf("body %s", r.body)
	}

	n := len(srv.seen())
	code, _, errs = execAt(t, srv, "recipe", "set", "1", "--note", "x")
	if code != 2 || !strings.Contains(errs, "recipe set changes nothing") || len(srv.seen()) != n {
		t.Errorf("only --note: exit %d, stderr %q, requests %d->%d", code, errs, n, len(srv.seen()))
	}
}

func TestRecipeListAndShow(t *testing.T) {
	srv := newInvServer(t, map[string]string{
		"/api/recipes":   "[" + recipeOne + "," + recipeTwo + "]",
		"/api/recipes/1": recipeOneShow,
	})
	want := recipeOneLines +
		"finished #2  dark roast B / espresso  (batch #4, finished)   grind 1.9\n" +
		"             89.0 °C, 32 g out, Espresso 41 ml\n" +
		"             doses left: not portioned\n"
	for _, args := range [][]string{{"recipe"}, {"recipe", "list"}, {"recipe", "--all"}} {
		code, out, errs := execAt(t, srv, args...)
		if code != 0 || out != want {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", args, code, out, errs)
		}
	}
	if last := srv.seen(); last[len(last)-1].path != "/api/recipes?all=1" {
		t.Errorf("--all requested %q", last[len(last)-1].path)
	}

	code, out, errs := execAt(t, srv, "recipe", "show", "1")
	if code != 0 {
		t.Fatalf("show: exit %d, %s", code, errs)
	}
	wantShow := recipeOneLines +
		"    v2  " + local(t, "2026-12-07T08:10:00Z") + "  93.0 °C, profile \"TEST A\", grind 2.2, 45 g out, Dbl Espresso 62 ml  — a bit sour\n" +
		"    v1  " + local(t, "2026-12-05T07:02:00Z") + "  92.0 °C, grind 2.4, 45 g out, Dbl Espresso 62 ml\n"
	if out != wantShow {
		t.Errorf("show stdout %q, want %q", out, wantShow)
	}

	empty := newInvServer(t, map[string]string{"/api/recipes": "[]"})
	if code, out, _ := execAt(t, empty, "recipe"); code != 0 || out != "no recipes\n" {
		t.Errorf("empty: exit %d, stdout %q", code, out)
	}
}
