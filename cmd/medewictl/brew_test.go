package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/systime"
)

// TestMain sets a local time zone that is not UTC and has a half hour, before
// any test runs (a change in a test would race with the HTTP goroutines).
func TestMain(m *testing.M) {
	time.Local = time.FixedZone("TEST", 2*3600+1800)
	os.Exit(m.Run())
}

// stamp is a local time of 2026-12-07 as RFC 3339 text.
func stamp(h, m int) string {
	return time.Date(2026, 12, 7, h, m, 0, 0, time.Local).Format(time.RFC3339)
}

const (
	recipeJSONFmt = `{"recipe_id":1,"version_id":2,"version_seq":2,"coffee_name":"medium roast A","drink_name":"cappuccino"}`
	noReported    = `{"label":"","setpoint_c":null,"profile_id":null,"profile_name":""}`
)

// brewJSON is a brew; the rest is spliced in after the fixed fields.
func brewJSON(id int, h, m int, kind, dur, vol, rest string) string {
	return fmt.Sprintf(`{"id":%d,"started_at":"%s","ended_at":"%s","kind":"%s","duration_s":%s,"peak_bar":9,"volume_ml":%s,"notes":""%s}`,
		id, stamp(h, m), stamp(h, m+1), kind, dur, vol, rest)
}

// brewOne is brew id of brewList, as GET /api/brews/ID answers it.
func brewOne(t *testing.T, id int) string {
	t.Helper()
	var all []json.RawMessage
	if err := json.Unmarshal([]byte(brewList(t)), &all); err != nil {
		t.Fatal(err)
	}
	for _, b := range all {
		var h struct{ ID int }
		if err := json.Unmarshal(b, &h); err != nil {
			t.Fatal(err)
		}
		if h.ID == id {
			return string(b)
		}
	}
	t.Fatalf("no brew %d in the list", id)
	return ""
}

func brewList(t *testing.T) string {
	t.Helper()
	b412 := brewJSON(412, 7, 14, "shot", "31.2", "61.2", `,"link":"default","recipe":`+recipeJSONFmt+
		`,"reported":`+noReported+`,"grams_in_g":null,"grams_out_g":null,"deviation":{"profile":"same","temperature":"same","says":`+
		`{"profile_id":1,"profile_name":"soak","profile_label":"TEST A","temperature_c":92,"dose":"Dbl Espresso","dose_volume_ml":62}},"suggestion":null`)
	b413 := brewJSON(413, 16, 2, "shot", "27.8", "40", `,"link":"default","recipe":`+recipeJSONFmt+
		`,"reported":{"label":"TEST B","setpoint_c":89,"profile_id":2,"profile_name":"dark"},"grams_in_g":null,"grams_out_g":null,`+
		`"deviation":{"profile":"differs","temperature":"differs","says":{"profile_name":"soak","profile_label":"TEST A","temperature_c":92}},`+
		`"suggestion":{"recipe_id":3,"coffee_name":"dark roast B","drink_name":"espresso"}`)
	b414 := brewJSON(414, 16, 40, "shot", "29", "44", `,"link":"","recipe":null,"reported":`+noReported+
		`,"grams_in_g":null,"grams_out_g":null,"deviation":null,"suggestion":null`)
	b416 := brewJSON(416, 16, 50, "truncated-crash", "12", "null", `,"link":"","recipe":null,"reported":`+noReported+
		`,"grams_in_g":null,"grams_out_g":null,"deviation":null,"suggestion":null`)
	b415 := brewJSON(415, 16, 55, "flush", "4.1", "30", `,"link":"","recipe":null,"reported":`+noReported+
		`,"grams_in_g":null,"grams_out_g":null,"deviation":null,"suggestion":null`)
	return "[" + b412 + "," + b413 + "," + b414 + "," + b416 + "," + b415 + "]"
}

const brewLines = "#412 07:14  shot  31.2 s  61 ml  medium roast A / cappuccino v2  (default)\n" +
	"#413 16:02  shot  27.8 s  40 ml  medium roast A / cappuccino v2  (default)\n" +
	"     ran with TEST B at 89.0 °C; the recipe says \"soak\" at 92.0 °C\n" +
	"     fits: dark roast B / espresso   →  medewictl brew move 413 --suggested\n" +
	"#414 16:40  shot  29.0 s  44 ml  (not linked)\n" +
	"#416 16:50  truncated-crash  12.0 s  ? ml  (not linked)\n" +
	"#415 16:55  flush  4.1 s  30 ml\n"

func TestBrewsList(t *testing.T) {
	srv := newInvServer(t, map[string]string{"/api/brews": brewList(t)})
	code, out, errs := execAt(t, srv, "brew", "list")
	if code != 0 || out != brewLines || errs != "" {
		t.Errorf("exit %d, stderr %q, stdout:\n%s\nwant:\n%s", code, errs, out, brewLines)
	}
	if r := srv.seen(); r[0].path != "/api/brews?limit=20&exclude=flush" {
		t.Errorf("requested %q", r[0].path)
	}

	code, _, errs = execAt(t, srv, "brew", "list", "--limit", "5", "-s", "2026-12-07 06:00", "--until", "2026-12-07 09:00 UTC")
	if code != 0 {
		t.Fatalf("exit %d, %s", code, errs)
	}
	since := time.Date(2026, 12, 7, 6, 0, 0, 0, time.Local).UTC().Format(time.RFC3339Nano)
	want := "/api/brews?limit=5&exclude=flush&since=" + since + "&until=2026-12-07T09:00:00Z"
	if r := srv.seen(); r[len(r)-1].path != want {
		t.Errorf("requested %q, want %q", r[len(r)-1].path, want)
	}

	if code, _, errs := execAt(t, srv, "brew", "list", "--all"); code != 0 {
		t.Fatalf("--all: exit %d, %s", code, errs)
	}
	if r := srv.seen(); r[len(r)-1].path != "/api/brews?limit=20" {
		t.Errorf("--all requested %q", r[len(r)-1].path)
	}

	n := len(srv.seen())
	for _, args := range [][]string{{"brew", "list", "--since", "never"}, {"brew", "list", "--limit", "0"}, {"brew", "list", "--limit", "501"}, {"brew", "list", "x"}} {
		if code, _, _ := execAt(t, srv, args...); code != 2 || len(srv.seen()) != n {
			t.Errorf("%v: exit %d, requests %d->%d", args, code, n, len(srv.seen()))
		}
	}

	srv.lists["/api/brews"] = "[]"
	if _, out, _ := execAt(t, srv, "brew", "list"); out != "no brews\n" {
		t.Errorf("empty: %q", out)
	}
}

func TestBrewLineDetails(t *testing.T) {
	today := time.Date(2026, 12, 7, 10, 0, 0, 0, time.Local)
	dev := func(prof, temp string) string {
		return `{"profile":"` + prof + `","temperature":"` + temp + `","says":{"profile_name":"soak","profile_label":"TEST A","temperature_c":92}}`
	}
	rep := `{"label":"TEST B","setpoint_c":89,"profile_id":2,"profile_name":"dark"}`
	mk := func(rest string) brewRec {
		var b brewRec
		js := `{"id":9,"started_at":"2026-12-06T21:30:00Z","kind":"shot","duration_s":30,"volume_ml":null,"notes":"sour"` + rest + `}`
		if err := json.Unmarshal([]byte(js), &b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	base := `,"link":"moved","recipe":` + recipeJSONFmt + `,"suggestion":null,"grams_in_g":18.2,"grams_out_g":44,`

	// Another day: the date goes before the time. 21:30Z is 00:00 on the 7th in this zone.
	b := mk(base + `"reported":` + rep + `,"deviation":` + dev("differs", "same"))
	want := "#9 2026-12-07 00:00  shot  30.0 s  ? ml  18.2 g in  44 g out (1:2.4)  medium roast A / cappuccino v2  (moved)  — sour\n" +
		"     ran with TEST B; the recipe says \"soak\"\n"
	if got := b.lines(today.AddDate(0, 0, 1)); got != want {
		t.Errorf("another day:\n%s\nwant:\n%s", got, want)
	}
	b = mk(base + `"reported":` + rep + `,"deviation":` + dev("same", "differs"))
	if got := b.ranWith(); got != "ran at 89.0 °C; the recipe says 92.0 °C" {
		t.Errorf("temperature only: %q", got)
	}
	// The same label on both sides: the profile ids tell them apart.
	sameLabel := func(says string) brewRec {
		return mk(base + `"reported":{"label":"TEST A","setpoint_c":89,"profile_id":3,"profile_name":"TEST A"},` +
			`"deviation":{"profile":"differs","temperature":"same","says":` + says + `}`)
	}
	b = sameLabel(`{"profile_id":1,"profile_name":"TEST A","profile_label":"TEST A","temperature_c":92}`)
	if got := b.ranWith(); got != `ran with TEST A (profile #3); the recipe says "TEST A" (profile #1)` {
		t.Errorf("same label: %q", got)
	}
	b = sameLabel(`{"profile_id":null,"profile_name":"TEST A","profile_label":"TEST A","temperature_c":92}`)
	if got := b.ranWith(); got != `ran with TEST A (profile #3); the recipe says "TEST A"` {
		t.Errorf("same label, recipe id unknown: %q", got)
	}
	b = mk(base + `"reported":{"label":"TEST A","setpoint_c":89,"profile_id":null,"profile_name":""},` +
		`"deviation":{"profile":"differs","temperature":"differs","says":{"profile_id":1,"profile_name":"TEST A","profile_label":"TEST A","temperature_c":92}}`)
	if got := b.ranWith(); got != `ran with TEST A at 89.0 °C; the recipe says "TEST A" (profile #1) at 92.0 °C` {
		t.Errorf("same label, reported id unknown: %q", got)
	}
	b = mk(base + `"reported":` + rep + `,"deviation":` + dev("unknown", "unknown"))
	if got := b.ranWith(); got != "" {
		t.Errorf("unknown fields: %q", got)
	}
	b = mk(`,"link":"","recipe":null,"reported":` + rep + `,"deviation":null,"suggestion":null,"grams_in_g":null,"grams_out_g":44`)
	if got := b.weights(); got != "44 g out" {
		t.Errorf("only out: %q", got)
	}
	if got := b.reportedLine(); got != `reported: TEST B at 89.0 °C (profile #2 "dark")` {
		t.Errorf("reported: %q", got)
	}
	b = mk(`,"link":"","recipe":null,"reported":` + noReported + `,"deviation":null,"suggestion":null,"grams_in_g":18,"grams_out_g":null`)
	if got, rl := b.weights(), b.reportedLine(); got != "18.0 g in" || rl != "reported: nothing" {
		t.Errorf("only in %q, reported %q", got, rl)
	}
}

func TestBrewShow(t *testing.T) {
	srv := newInvServer(t, map[string]string{"/api/brews/413": brewOne(t, 413)})
	srv.getCodes = map[string]int{"/api/brews/999": http.StatusNotFound}
	srv.lists["/api/brews/999"] = `{"ok":false,"error":"no such brew"}`
	code, out, errs := execAt(t, srv, "brew", "show", "413")
	want := "#413 16:02  shot  27.8 s  40 ml  medium roast A / cappuccino v2  (default)\n" +
		"     ran with TEST B at 89.0 °C; the recipe says \"soak\" at 92.0 °C\n" +
		"     fits: dark roast B / espresso   →  medewictl brew move 413 --suggested\n" +
		"     reported: TEST B at 89.0 °C (profile #2 \"dark\")\n" +
		"     curve: medewictl brew points 413\n" +
		"     raw log: levalog events -s '2026-12-07 13:32:00 UTC' -u '2026-12-07 13:33:00 UTC'\n"
	if code != 0 || out != want {
		t.Errorf("exit %d, %s, stdout:\n%s", code, errs, out)
	}
	if r := srv.seen(); len(r) != 1 || r[0].method != "GET" || r[0].path != "/api/brews/413" {
		t.Errorf("requested %+v", r)
	}
	code, _, errs = execAt(t, srv, "brew", "show", "999")
	if code != 1 || errs != "medewictl: no brew 999\n" {
		t.Errorf("unknown: exit %d, %q", code, errs)
	}
	if code, _, _ := execAt(t, srv, "brew", "show", "x"); code != 2 {
		t.Errorf("bad id: exit %d", code)
	}
}

// brew show gives the version's dose and dose volume on a line of their own.
func TestBrewShowDose(t *testing.T) {
	one := func(dev string) string {
		return brewJSON(414, 16, 40, "shot", "29", "44", `,"link":"default","recipe":`+recipeJSONFmt+
			`,"reported":`+noReported+`,"grams_in_g":null,"grams_out_g":null,"deviation":`+dev+`,"suggestion":null`)
	}
	says := func(dose, vol string) string {
		return `{"profile":"unknown","temperature":"unknown","says":{"profile_id":1,"profile_name":"soak","profile_label":"TEST A",` +
			`"temperature_c":92,"dose":"` + dose + `","dose_volume_ml":` + vol + `}}`
	}
	const first = "#414 16:40  shot  29.0 s  44 ml  medium roast A / cappuccino v2  (default)\n"
	const rep = "     reported: nothing\n     curve: medewictl brew points 414\n"
	const rawLog = "     raw log: levalog events -s '2026-12-07 14:10:00 UTC' -u '2026-12-07 14:11:00 UTC'\n"
	for _, c := range []struct{ dev, want string }{
		{says("Dbl Espresso", "62"), "     dose: Dbl Espresso 62 ml\n"},
		{says("Dbl Espresso", "null"), "     dose: Dbl Espresso\n"},
		{says("", "62.5"), "     dose: 62.5 ml\n"},
		{says("", "null"), ""},
		{"null", ""},
	} {
		srv := newInvServer(t, map[string]string{"/api/brews/414": one(c.dev)})
		code, out, errs := execAt(t, srv, "brew", "show", "414")
		if want := first + c.want + rep + rawLog; code != 0 || out != want {
			t.Errorf("%s: exit %d, %s, stdout:\n%s\nwant:\n%s", c.dev, code, errs, out, want)
		}
	}
}

// The ratio uses the brew's grams in, else the batch's; none without grams out.
func TestBrewRatioFromBatchGramsIn(t *testing.T) {
	recipe := func(batch string) string {
		return `{"recipe_id":1,"version_id":2,"version_seq":2,"coffee_name":"medium roast A","drink_name":"cappuccino","batch_grams_in_g":` + batch + `}`
	}
	one := func(in, out, batch string) string {
		return brewJSON(414, 16, 40, "shot", "29", "44", `,"link":"default","recipe":`+recipe(batch)+
			`,"reported":`+noReported+`,"grams_in_g":`+in+`,"grams_out_g":`+out+`,"deviation":null,"suggestion":null`)
	}
	const tail = "  medium roast A / cappuccino v2  (default)\n"
	for _, c := range []struct{ in, out, batch, want string }{
		{"null", "44", "18.5", "44 g out (1:2.4)"},
		{"20", "44", "18.5", "20.0 g in  44 g out (1:2.2)"},
		{"null", "null", "18.5", ""},
		{"null", "44", "null", "44 g out"},
	} {
		srv := newInvServer(t, map[string]string{"/api/brews/414": one(c.in, c.out, c.batch)})
		code, out, errs := execAt(t, srv, "brew", "show", "414")
		want := "#414 16:40  shot  29.0 s  44 ml  " + c.want + tail
		if c.want == "" {
			want = "#414 16:40  shot  29.0 s  44 ml" + tail
		}
		if code != 0 || !strings.HasPrefix(out, want) {
			t.Errorf("%+v: exit %d, %q, %s", c, code, out, errs)
		}
	}
}

func TestBrewMove(t *testing.T) {
	srv := newInvServer(t, nil)
	srv.reply = brewJSON(414, 16, 40, "shot", "29", "44", `,"link":"moved","recipe":`+recipeJSONFmt+
		`,"reported":`+noReported+`,"grams_in_g":null,"grams_out_g":null,"deviation":null,"suggestion":null`)
	for _, c := range []struct {
		args []string
		body string
	}{
		{[]string{"--to", "1"}, `{"recipe_id":1}`},
		{[]string{"--suggested"}, `{"suggested":true}`},
		{[]string{"--none"}, `{"recipe_id":null}`},
	} {
		code, out, errs := execAt(t, srv, append([]string{"brew", "move", "414"}, c.args...)...)
		if code != 0 || out != "#414 16:40  shot  29.0 s  44 ml  medium roast A / cappuccino v2  (moved)\n" {
			t.Errorf("%v: exit %d, %q, %s", c.args, code, out, errs)
		}
		if r := srv.seen(); r[len(r)-1].method != "POST" || r[len(r)-1].path != "/api/brews/414/move" || r[len(r)-1].body != c.body {
			t.Errorf("%v sent %+v, want body %s", c.args, r[len(r)-1], c.body)
		}
	}
	n := len(srv.seen())
	for _, args := range [][]string{
		{"brew", "move", "414"},
		{"brew", "move", "414", "--to", "1", "--none"},
		{"brew", "move", "414", "--suggested", "--none"},
		{"brew", "move", "414", "--to", "0"},
	} {
		if code, _, _ := execAt(t, srv, args...); code != 2 || len(srv.seen()) != n {
			t.Errorf("%v: exit %d, requests %d->%d", args, code, n, len(srv.seen()))
		}
	}
	srv.code = 409
	srv.reply = `{"error":"a flush belongs to no recipe"}`
	code, _, errs := execAt(t, srv, "brew", "move", "415", "--to", "1")
	if code != 1 || errs != "medewictl: a flush belongs to no recipe\n" {
		t.Errorf("conflict: exit %d, %q", code, errs)
	}
}

func TestBrewWeigh(t *testing.T) {
	cur := brewJSON(414, 16, 40, "shot", "29", "44", `,"link":"moved","recipe":`+recipeJSONFmt+
		`,"reported":`+noReported+`,"grams_in_g":18,"grams_out_g":40,"deviation":null,"suggestion":null`)
	srv := newInvServer(t, map[string]string{"/api/brews/414": cur})
	srv.getCodes = map[string]int{"/api/brews/999": http.StatusNotFound}
	srv.lists["/api/brews/999"] = `{"ok":false,"error":"no such brew"}`
	srv.reply = brewJSON(414, 16, 40, "shot", "29", "44", `,"link":"moved","recipe":`+recipeJSONFmt+
		`,"reported":`+noReported+`,"grams_in_g":18.2,"grams_out_g":44,"deviation":null,"suggestion":null`)

	code, out, errs := execAt(t, srv, "brew", "weigh", "414", "--in", "18.2", "--out", "44")
	if code != 0 || out != "#414 16:40  shot  29.0 s  44 ml  18.2 g in  44 g out (1:2.4)  medium roast A / cappuccino v2  (moved)\n" {
		t.Errorf("exit %d, %q, %s", code, out, errs)
	}
	r := srv.seen()
	if len(r) != 1 || r[0].method != "PUT" || r[0].path != "/api/brews/414/weights" || r[0].body != `{"grams_in_g":18.2,"grams_out_g":44}` {
		t.Errorf("both flags sent %+v", r)
	}

	// The one not given is carried over from the brew.
	if code, _, errs = execAt(t, srv, "brew", "weigh", "414", "--out", "42"); code != 0 {
		t.Fatalf("exit %d, %s", code, errs)
	}
	if r := srv.seen(); r[len(r)-2].method != "GET" || r[len(r)-2].path != "/api/brews/414" || r[len(r)-1].body != `{"grams_in_g":18,"grams_out_g":42}` {
		t.Errorf("carry-over sent %+v", r[len(r)-2:])
	}
	if code, _, errs = execAt(t, srv, "brew", "weigh", "414", "--in", "none"); code != 0 {
		t.Fatalf("exit %d, %s", code, errs)
	}
	if r := srv.seen(); r[len(r)-1].body != `{"grams_in_g":null,"grams_out_g":40}` {
		t.Errorf("--in none sent %s", r[len(r)-1].body)
	}
	if code, _, errs = execAt(t, srv, "brew", "weigh", "414", "--in", "none", "--out", "none"); code != 0 {
		t.Fatalf("exit %d, %s", code, errs)
	}
	if r := srv.seen(); r[len(r)-1].body != `{"grams_in_g":null,"grams_out_g":null}` {
		t.Errorf("both none sent %s", r[len(r)-1].body)
	}

	n := len(srv.seen())
	for _, args := range [][]string{
		{"brew", "weigh", "414"},
		{"brew", "weigh", "414", "--in", "lots"},
		{"brew", "weigh", "414", "--in", "NaN"},
		{"brew", "weigh", "414", "--out", "Inf"},
		{"brew", "weigh", "414", "--out", "-inf"},
	} {
		if code, _, _ := execAt(t, srv, args...); code != 2 || len(srv.seen()) != n {
			t.Errorf("%v: exit %d, requests %d->%d", args, code, n, len(srv.seen()))
		}
	}
	if code, _, errs := execAt(t, srv, "brew", "weigh", "999", "--in", "18"); code != 1 || errs != "medewictl: no brew 999\n" {
		t.Errorf("unknown brew: exit %d, %q", code, errs)
	}
}

func TestBrewDropSuggestion(t *testing.T) {
	srv := newInvServer(t, nil)
	srv.reply = brewJSON(415, 16, 55, "flush", "4.1", "30", `,"link":"","recipe":null,"reported":`+noReported+
		`,"grams_in_g":null,"grams_out_g":null,"deviation":null,"suggestion":null`)
	code, out, errs := execAt(t, srv, "brew", "drop-suggestion", "415")
	if code != 0 || out != "#415 16:55  flush  4.1 s  30 ml\n" {
		t.Errorf("exit %d, %q, %s", code, out, errs)
	}
	if r := srv.seen(); len(r) != 1 || r[0].method != "DELETE" || r[0].path != "/api/brews/415/suggestion" || r[0].body != "" {
		t.Errorf("sent %+v", r)
	}
}

func TestRecipeDefaultAndNext(t *testing.T) {
	srv := newInvServer(t, map[string]string{"/api/recipes/1": recipeOne})
	srv.reply = `{"default_recipe_id":1,"next_recipe_id":null,"next_until":null}`
	code, out, errs := execAt(t, srv, "recipe", "default", "1")
	if code != 0 || out != "default: medium roast A / cappuccino\n" {
		t.Errorf("default: exit %d, %q, %s", code, out, errs)
	}
	if r := srv.seen(); r[0].method != "PUT" || r[0].path != "/api/choice/default" || r[0].body != `{"recipe_id":1}` {
		t.Errorf("default sent %+v", r[0])
	}

	srv.reply = `{"default_recipe_id":null,"next_recipe_id":null,"next_until":null}`
	if code, out, _ = execAt(t, srv, "recipe", "default", "none"); code != 0 || out != "default: none\n" {
		t.Errorf("default none: exit %d, %q", code, out)
	}
	if r := srv.seen(); r[len(r)-1].body != `{"recipe_id":null}` {
		t.Errorf("none sent %+v", r[len(r)-1])
	}

	srv.reply = `{"default_recipe_id":null,"next_recipe_id":1,"next_until":"` + stamp(10, 30) + `"}`
	code, out, errs = execAt(t, srv, "recipe", "next", "1")
	if code != 0 || out != "next: medium roast A / cappuccino (until 10:30)\n" {
		t.Errorf("next: exit %d, %q, %s", code, out, errs)
	}
	if r := srv.seen(); r[len(r)-2].path != "/api/choice/next" {
		t.Errorf("next sent %+v", r[len(r)-2])
	}

	n := len(srv.seen())
	for _, args := range [][]string{{"recipe", "next", "soon"}, {"recipe", "default"}, {"recipe", "default", "0"}} {
		if code, _, _ := execAt(t, srv, args...); code != 2 || len(srv.seen()) != n {
			t.Errorf("%v: exit %d", args, code)
		}
	}
	srv.code = 404
	srv.reply = `{"error":"recipe_id: no such recipe"}`
	if code, _, errs := execAt(t, srv, "recipe", "default", "9"); code != 1 || errs != "medewictl: recipe_id: no such recipe\n" {
		t.Errorf("unknown: exit %d, %q", code, errs)
	}
}

func TestRecipeListMarksAndOrder(t *testing.T) {
	mark := func(r, rest string) string { return strings.Replace(r, `"current":`, rest+`"current":`, 1) }
	three := strings.Replace(recipeOne, `"id":1,`, `"id":3,`, 1)
	srv := newInvServer(t, map[string]string{"/api/recipes": "[" + three + "," + recipeTwo + "," +
		mark(recipeOne, `"default":true,"next":true,"next_until":"`+stamp(10, 30)+`",`) + "]"})
	code, out, errs := execAt(t, srv, "recipe", "--all")
	pad := strings.Repeat(" ", markWidth)
	want := "default  #1  medium roast A / cappuccino  (batch #3)   18.0 g in  grind 2.4  next until 10:30\n" +
		pad + "    92.0 °C, profile #1 \"TEST A\", 45 g out (1:2.5), Dbl Espresso 62 ml\n" +
		pad + "    doses left: 14\n" +
		"open     #3  medium roast A / cappuccino  (batch #3)   18.0 g in  grind 2.4\n" +
		pad + "    92.0 °C, profile #1 \"TEST A\", 45 g out (1:2.5), Dbl Espresso 62 ml\n" +
		pad + "    doses left: 14\n" +
		"finished #2  dark roast B / espresso  (batch #4, finished)   grind 1.9\n" +
		pad + "    89.0 °C, 32 g out, Espresso 41 ml\n" +
		pad + "    doses left: not portioned\n"
	if code != 0 || out != want {
		t.Errorf("exit %d, %s, stdout:\n%s\nwant:\n%s", code, errs, out, want)
	}

	// The next recipe goes before the open ones, after the default.
	nx := mark(recipeTwo, `"next":true,"next_until":"`+stamp(9, 5)+`",`)
	srv = newInvServer(t, map[string]string{"/api/recipes": "[" + three + "," + nx + "]"})
	_, out, _ = execAt(t, srv, "recipe")
	if !strings.HasPrefix(out, "next     #2  dark roast B / espresso  (batch #4, finished)   grind 1.9  until 09:05\n") {
		t.Errorf("next first:\n%s", out)
	}
}

func TestRecipeWarningsGoToStderr(t *testing.T) {
	srv := newInvServer(t, map[string]string{"/api/recipes/1": recipeOneShow})
	srv.reply = strings.TrimSuffix(recipeOne, "}") + `,"warnings":["temperature_c: 92.0 °C, but profile \"x\" sets 80.0 °C"]}`
	code, out, errs := execAt(t, srv, "recipe", "add", "--batch", "3", "--drink", "1", "--temp", "92",
		"--grind", "2.4", "--out", "45", "--profile", "1")
	if code != 0 || !strings.HasPrefix(out, "open     #1  ") || errs != "medewictl: warning: temperature_c: 92.0 °C, but profile \"x\" sets 80.0 °C\n" {
		t.Errorf("add: exit %d, stdout %q, stderr %q", code, out, errs)
	}

	srv.reply = `{"id":3,"seq":3,"created_at":"2026-12-07T09:00:00Z","temperature_c":92,"grind":"2.2","target_out_g":45,` +
		`"dose":"","dose_volume_ml":null,"note":"","warnings":["first","second"]}`
	code, out, errs = execAt(t, srv, "recipe", "set", "1", "--grind", "2.2")
	if code != 0 || !strings.Contains(out, "v3") || errs != "medewictl: warning: first\nmedewictl: warning: second\n" {
		t.Errorf("set: exit %d, stdout %q, stderr %q", code, out, errs)
	}
}

func TestBatchFinishSaysWhatItCleared(t *testing.T) {
	srv := newInvServer(t, nil)
	line := "#2  dark roast B  opened 2026-10-02  18.0 g in  finished " + localDay(t, "2026-11-30T12:00:00Z") + "\n"
	for _, c := range []struct{ cleared, extra string }{
		{`{"default":false,"next":false}`, ""},
		{`{"default":true,"next":false}`, "the default recipe is cleared; shots link to nothing until you set one\n"},
		{`{"default":false,"next":true}`, "the next recipe is cleared\n"},
		{`{"default":true,"next":true}`, "the default recipe is cleared; shots link to nothing until you set one\nthe next recipe is cleared\n"},
	} {
		srv.reply = strings.TrimSuffix(batchFinished, "}") + `,"cleared":` + c.cleared + `}`
		code, out, errs := execAt(t, srv, "batch", "finish", "2")
		if code != 0 || out != line+c.extra {
			t.Errorf("%s: exit %d, %q, %s", c.cleared, code, out, errs)
		}
	}
}

// --until is exclusive (docs/cli-conventions.md), as the daemon's until
// is, and the help says so.
func TestUntilHelpSaysExclusive(t *testing.T) {
	srv := newInvServer(t, nil)
	for cmd, want := range map[string]string{
		"brew list": "only brews that started before this time (exclusive)",
		"export":    "only shots that started before this time (exclusive)",
	} {
		code, out, errs := execAt(t, srv, append(strings.Fields(cmd), "--help")...)
		if code != 0 || !strings.Contains(out+errs, want) {
			t.Errorf("%s: exit %d, help:\n%s%s", cmd, code, out, errs)
		}
	}
}

// The raw-log line selects the brew's window in levalog, whatever the zone
// there: the start rounds down and the end up to whole seconds, in UTC.
func TestBrewShowRawLogWindow(t *testing.T) {
	one := func(ended string) string {
		return `{"id":415,"started_at":"2026-12-07T08:02:00.6Z","ended_at":` + ended + `,"kind":"shot","duration_s":29.6,` +
			`"peak_bar":9,"volume_ml":40,"notes":"","link":"","recipe":null,"reported":` + noReported +
			`,"grams_in_g":null,"grams_out_g":null,"deviation":null,"suggestion":null}`
	}
	line := func(ended string) string {
		srv := newInvServer(t, map[string]string{"/api/brews/415": one(ended)})
		code, out, errs := execAt(t, srv, "brew", "show", "415")
		if code != 0 {
			t.Fatalf("exit %d, %s", code, errs)
		}
		for _, l := range strings.Split(out, "\n") {
			if rest, ok := strings.CutPrefix(l, "     raw log: levalog events "); ok {
				return rest
			}
		}
		t.Fatalf("no raw log line in\n%s", out)
		return ""
	}
	got := line(`"2026-12-07T08:02:30.2Z"`)
	if want := "-s '2026-12-07 08:02:00 UTC' -u '2026-12-07 08:02:31 UTC'"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	// systime reads both values, in any zone, as the instants that bracket the brew.
	started := time.Date(2026, 12, 7, 8, 2, 0, 600e6, time.UTC)
	ended := time.Date(2026, 12, 7, 8, 2, 30, 200e6, time.UTC)
	for _, loc := range []*time.Location{time.UTC, time.FixedZone("x", 5*3600+1800)} {
		parts := strings.Split(got, "'")
		since, err1 := systime.ParseTimestamp(parts[1], time.Now(), loc)
		until, err2 := systime.ParseTimestamp(parts[3], time.Now(), loc)
		if err1 != nil || err2 != nil {
			t.Fatalf("parse: %v, %v", err1, err2)
		}
		if since.After(started) || started.Sub(since) >= time.Second || until.Before(ended) || until.Sub(ended) >= time.Second {
			t.Errorf("window %v..%v does not bracket %v..%v", since, until, started, ended)
		}
	}
	// A brew without an end (still running) has only the start.
	if got := line("null"); got != "-s '2026-12-07 08:02:00 UTC'" {
		t.Errorf("open brew: %q", got)
	}
}
