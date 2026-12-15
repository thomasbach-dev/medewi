package daemon

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/apijson"
	"github.com/thomasbach-dev/medewi/brew"
	"github.com/thomasbach-dev/medewi/store"
)

// closed stores a closed brew of kind that started at start: 27.8 s, 40 ml,
// peak 9.1 bar. It is not linked.
func (e *panelEnv) closed(start time.Time, kind brew.Kind, rep store.Reported) int64 {
	e.t.Helper()
	ctx := e.t.Context()
	id, err := e.st.BeginBrew(ctx, start, rep)
	if err != nil {
		e.t.Fatal(err)
	}
	sum := brew.Summary{
		StartedAt: start, EndedAt: start.Add(27800 * time.Millisecond), Kind: kind, Normal: kind,
		Duration: 27800 * time.Millisecond, PeakBar: 9.1, VolumeML: 40,
	}
	if err := e.st.FinishBrew(ctx, id, sum); err != nil {
		e.t.Fatal(err)
	}
	return id
}

// linked is closed, then linked as the daemon links a shot when it closes.
func (e *panelEnv) linked(start time.Time, rep store.Reported) int64 {
	e.t.Helper()
	id := e.closed(start, brew.Shot, rep)
	if _, err := e.st.LinkBrew(e.t.Context(), id, start.Add(30*time.Second)); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *panelEnv) brewOf(id int64) store.Brew {
	e.t.Helper()
	b, err := e.st.Brew(e.t.Context(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return b
}

func shotPath(id int64, rest string) string { return "/panel/shots/" + strconvID(id) + rest }

func strconvID(n int64) string { return id(n) }

func TestRanWith(t *testing.T) {
	t.Parallel()
	says := apijson.Says{ProfileID: i64(1), ProfileName: "soak", ProfileLabel: "SOAK 1.0", TemperatureC: 92}
	rep := apijson.Reported{Label: "TEST B", SetpointC: f64(89), ProfileID: i64(2), ProfileName: "DARK"}
	dev := func(profile, temp string) *apijson.Deviation {
		return &apijson.Deviation{Profile: profile, Temperature: temp, Says: says}
	}
	for name, c := range map[string]struct {
		b    apijson.Brew
		want string
	}{
		"both":        {apijson.Brew{Reported: rep, Deviation: dev("differs", "differs")}, "ran with DARK at 89.0 °C; the recipe says soak at 92.0 °C"},
		"profile":     {apijson.Brew{Reported: rep, Deviation: dev("differs", "same")}, "ran with DARK; the recipe says soak"},
		"temperature": {apijson.Brew{Reported: rep, Deviation: dev("same", "differs")}, "ran at 89.0 °C; the recipe says 92.0 °C"},
		"none":        {apijson.Brew{Reported: rep, Deviation: dev("same", "same")}, ""},
		"unknown":     {apijson.Brew{Reported: rep, Deviation: dev("unknown", "unknown")}, ""},
		"unlinked":    {apijson.Brew{Reported: rep}, ""},
		"by label": {
			apijson.Brew{Reported: apijson.Reported{Label: "TEST B"}, Deviation: &apijson.Deviation{Profile: "differs", Temperature: "unknown", Says: apijson.Says{ProfileID: i64(1), ProfileLabel: "SOAK 1.0"}}},
			"ran with TEST B; the recipe says SOAK 1.0",
		},
	} {
		if got := ranWith(c.b); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestLastShot(t *testing.T) {
	t.Parallel()
	end := dec(9, 7, 0)
	brews := []store.Brew{ // newest first, as the store lists them
		{ID: 5, Kind: string(brew.Shot)}, // open
		{ID: 4, Kind: string(brew.Flush), EndedAt: &end},
		{ID: 3, Kind: string(brew.TruncatedLost), EndedAt: &end},
		{ID: 2, Kind: string(brew.Shot), EndedAt: &end},
	}
	if b := lastShot(brews); b == nil || b.ID != 3 {
		t.Errorf("last shot = %+v, want #3", b)
	}
	if b := lastShot(brews[:2]); b != nil {
		t.Errorf("only an open brew and a flush: %+v", b)
	}
}

func TestPanelShots(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	cappuccino, espresso := e.twoRecipes()
	empty := e.get("/panel/shots", "barista")
	wantHTML(t, empty, `<section id="shots"`, `hx-get="/panel/shots"`, `hx-trigger="every 2s [panelIdle(this)]"`, "No shot yet.")

	dark := store.Reported{Label: "TEST B", SetpointC: f64(92), ProfileID: i64(2)}
	soak := store.Reported{Label: "TEST A", SetpointC: f64(92), ProfileID: i64(1)}
	yesterday := e.linked(dec(8, 16, 2), soak)
	early := e.linked(dec(9, 6, 30), soak)
	e.closed(dec(9, 6, 58), brew.Flush, soak)
	last := e.linked(dec(9, 7, 14), dark)
	e.closed(dec(9, 7, 20), brew.Flush, soak) // a flush after it is not the last shot

	body := e.get("/panel/shots", "barista")
	wantHTML(t, body, `id="shot-`+id(last)+`"`,
		`<div class="name">Cappuccino<span class="coffee">medium roast A</span></div>`,
		"07:14", "default", "27.8 s", "40 ml", "peak 9.1 bar",
		"ran with DARK; the recipe says soak", "Fits:", "Espresso", "dark roast B", "Move it there", "Leave it",
		`hx-post="`+shotPath(last, "/move")+`"`, `name="suggested" value="1"`, `hx-post="`+shotPath(last, "/leave")+`"`,
		`hx-post="`+shotPath(last, "")+`"`, `name="grams_out_g"`, `inputmode="decimal"`, "18.0 g (batch)",
		`name="grams_in_g"`, `name="note"`, "Move to…", "no recipe",
		`name="recipe_id" value="`+id(espresso)+`"`, `name="recipe_id" value="none"`,
		`href="/panel/recipes/`+id(cappuccino)+`/adjust?shot=`+id(last)+`"`, "Adjust the recipe",
		"Earlier today", "06:30", "06:58", "07:20", "flush", `href="`+shotPath(early, "")+`"`)
	lacksHTML(t, body, "A shot is running.", `role="alert"`, "16:02", shotPath(yesterday, ""), `name="temp`, "<html",
		`name="grams_out_g" value="4`)
	if n := countHTML(body, `class="card shot"`); n != 1 {
		t.Errorf("%d shot cards, want 1", n)
	}
	// Newest first in the list, and a flush is no link.
	if a, b := strings.Index(body, "07:20"), strings.Index(body, "06:30"); a > b {
		t.Errorf("earlier today is not newest first: %d, %d", a, b)
	}
	// The card's "previous shot of this coffee" is the second link.
	if n := countHTML(body, `href="/panel/shots/`); n != 2 {
		t.Errorf("%d links to shots, want 2 (flushes cannot be opened, the last shot is the card)", n)
	}
	wantHTML(t, e.get("/", "barista"), `<section id="shots"`, "Adjust the recipe")

	// A shot opened from the list is a page of its own with the same card.
	page := e.get(shotPath(early, ""), "barista")
	wantHTML(t, page, "<!doctype html>", `id="shot-`+id(early)+`"`, "06:30", `href="/"`, `hx-post="`+shotPath(early, "")+`"`)
	lacksHTML(t, page, "ran with", "Fits:")
	if rec := panelGet(t, e.h, shotPath(999, ""), "barista"); rec.Code != 404 {
		t.Errorf("unknown shot: %d, want 404", rec.Code)
	}

	// With only yesterday's shot it is still the last shot, and nothing is
	// listed under today.
	e.now = dec(10, 8, 0)
	tomorrow := e.get("/panel/shots", "barista")
	wantHTML(t, tomorrow, `id="shot-`+id(last)+`"`)
	lacksHTML(t, tomorrow, "Earlier today")
}

func TestPanelShotsOpenBrew(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	cappuccino, espresso := e.twoRecipes()
	last := e.linked(dec(9, 7, 14), store.Reported{})
	open, err := e.st.BeginBrew(t.Context(), dec(9, 7, 50), store.Reported{})
	if err != nil {
		t.Fatal(err)
	}
	e.d.update(func(s *Status) { s.BrewOpen = true })
	running := `data-chart data-brew="` + id(open) + `" data-open="true"`
	gone := []string{"grams out", "Adjust the recipe", "Move to…", "A shot is running.", "07:50"}

	// The default recipe, a closed linked shot before: it is drawn behind,
	// and it is a line of "Earlier today", not the card.
	body := e.get("/panel/shots", "barista")
	wantHTML(t, body, "Shot running", running, `data-behind="`+id(last)+`"`, "data-chart-clock",
		"Cappuccino", "medium roast A", "default", "target", `href="/panel/shots/`+id(last)+`"`, "Earlier today")
	lacksHTML(t, body, append(gone, `id="shot-`)...)

	// A next recipe of another coffee: it is named, nothing is behind.
	if err := e.st.SetNext(t.Context(), &espresso, e.now); err != nil {
		t.Fatal(err)
	}
	body = e.get("/panel/shots", "barista")
	wantHTML(t, body, "Shot running", running, "Espresso", "dark roast B", "next", "target")
	lacksHTML(t, body, append(gone, "data-behind")...)

	// No default and no next: not linked.
	if err := e.st.SetNext(t.Context(), nil, e.now); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetDefault(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	_ = cappuccino
	body = e.get("/panel/shots", "barista")
	wantHTML(t, body, "Shot running", running, "not linked", "data-chart-clock")
	lacksHTML(t, body, append(gone, "data-behind", "target")...)

	// The status says no brew is open: the last shot's card as before.
	e.d.update(func(s *Status) { s.BrewOpen = false })
	body = e.get("/panel/shots", "barista")
	wantHTML(t, body, `id="shot-`+id(last)+`"`)
	lacksHTML(t, body, "Shot running", "data-chart-clock")
}

func TestPanelShotUnlinked(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	cappuccino, espresso := e.twoRecipes()
	if err := e.st.SetDefault(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	shot := e.linked(dec(9, 7, 14), store.Reported{})
	body := e.get("/panel/shots", "barista")
	wantHTML(t, body, "not linked", "Move to…", `name="recipe_id" value="`+id(cappuccino)+`"`)
	lacksHTML(t, body, "Adjust the recipe", "(batch)")

	// Moved to a recipe whose batch is finished: no adjust either.
	r, err := e.st.Recipe(t.Context(), espresso)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.MoveBrew(t.Context(), shot, &espresso); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.FinishBatch(t.Context(), r.BatchID, e.now); err != nil {
		t.Fatal(err)
	}
	body = e.get("/panel/shots", "barista")
	wantHTML(t, body, "Espresso", "dark roast B", "moved")
	lacksHTML(t, body, "Adjust the recipe", `name="recipe_id" value="`+id(espresso)+`"`)
}

func TestPanelShotSave(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	e.twoRecipes()
	shot := e.linked(dec(9, 7, 14), store.Reported{})
	if err := e.st.SetBrewWeights(t.Context(), shot, f64(17.5), nil); err != nil {
		t.Fatal(err)
	}
	own := e.get("/panel/shots", "barista")
	wantHTML(t, own, "17.5 g", `name="grams_in_g" value="17.5"`)
	lacksHTML(t, own, "(batch)")

	body := e.post(shotPath(shot, ""), url.Values{"grams_out_g": {"45,5"}, "grams_in_g": {""}, "note": {"  good "}})
	b := e.brewOf(shot)
	if b.GramsOutG == nil || *b.GramsOutG != 45.5 || b.GramsInG != nil || b.Notes != "good" {
		t.Fatalf("stored out %v, in %v, note %q", b.GramsOutG, b.GramsInG, b.Notes)
	}
	wantHTML(t, body, `id="shot-`+id(shot)+`"`, `name="grams_out_g" value="45.5"`, "18.0 g (batch)", `name="note" value="good"`, "Saved.")
	lacksHTML(t, body, `role="alert"`, "<section")

	for name, form := range map[string]url.Values{
		"grams out not a number": {"grams_out_g": {"abc"}, "note": {"x"}},
		"grams out too large":    {"grams_out_g": {"500"}, "note": {"x"}},
		"grams in too large":     {"grams_out_g": {"40"}, "grams_in_g": {"90"}, "note": {"x"}},
		"note with a line break": {"grams_out_g": {"40"}, "note": {"a\nb"}},
	} {
		body := e.post(shotPath(shot, ""), form)
		wantHTML(t, body, `role="alert"`)
		if !strings.Contains(body, "grams out") && !strings.Contains(body, "grams in") && !strings.Contains(body, "note") {
			t.Errorf("%s: the message names no field: %s", name, body)
		}
		if b := e.brewOf(shot); b.GramsOutG == nil || *b.GramsOutG != 45.5 || b.GramsInG != nil || b.Notes != "good" {
			t.Fatalf("%s: stored out %v, in %v, note %q", name, b.GramsOutG, b.GramsInG, b.Notes)
		}
	}

	flush := e.closed(dec(9, 7, 30), brew.Flush, store.Reported{})
	body = e.post(shotPath(flush, ""), url.Values{"grams_out_g": {"40"}, "note": {"x"}})
	wantHTML(t, body, `role="alert"`, "a flush belongs to no recipe")
	if b := e.brewOf(flush); b.GramsOutG != nil || b.Notes != "" {
		t.Errorf("flush: stored out %v, note %q", b.GramsOutG, b.Notes)
	}
	if rec := panelPost(t, e.h, shotPath(999, ""), url.Values{"note": {"x"}}, "barista"); rec.Code != 404 {
		t.Errorf("unknown shot: %d, want 404", rec.Code)
	}
}

// A change to the last brew in the panel shows in the status, as one
// through the API does.
func TestPanelShotChangesLastBrew(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	_, espresso := e.twoRecipes()
	shot := e.linked(dec(9, 7, 14), store.Reported{Label: "TEST B", SetpointC: f64(92), ProfileID: i64(2)})
	e.d.refreshLastBrew(t.Context())
	last := func() store.Brew {
		t.Helper()
		b := e.d.Status().LastBrew
		if b == nil || b.ID != shot {
			t.Fatalf("last brew = %+v, want #%d", b, shot)
		}
		return *b
	}
	if b := last(); b.SuggestedRecipeID == nil || b.Link != "default" {
		t.Fatalf("before: suggestion %v, link %q", b.SuggestedRecipeID, b.Link)
	}

	e.post(shotPath(shot, ""), url.Values{"grams_out_g": {"44"}, "note": {"sour"}})
	if b := last(); b.GramsOutG == nil || *b.GramsOutG != 44 || b.Notes != "sour" {
		t.Errorf("after save: out %v, note %q", b.GramsOutG, b.Notes)
	}
	e.post(shotPath(shot, "/leave"), url.Values{})
	if b := last(); b.SuggestedRecipeID != nil {
		t.Errorf("after leave: suggestion %v", *b.SuggestedRecipeID)
	}
	e.post(shotPath(shot, "/move"), url.Values{"recipe_id": {id(espresso)}})
	if b := last(); b.RecipeID == nil || *b.RecipeID != espresso || b.Link != "moved" {
		t.Errorf("after move: recipe %v, link %q", b.RecipeID, b.Link)
	}
}

func TestPanelShotMove(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	cappuccino, espresso := e.twoRecipes()
	shot := e.linked(dec(9, 7, 14), store.Reported{Label: "TEST B", SetpointC: f64(92), ProfileID: i64(2)})
	if b := e.brewOf(shot); b.SuggestedRecipeID == nil || *b.SuggestedRecipeID != espresso || b.Link != "default" {
		t.Fatalf("fixture: suggestion %v, link %q", b.SuggestedRecipeID, b.Link)
	}

	body := e.post(shotPath(shot, "/leave"), url.Values{})
	if b := e.brewOf(shot); b.SuggestedRecipeID != nil || *b.RecipeID != cappuccino {
		t.Fatalf("after leave: suggestion %v, recipe %v", b.SuggestedRecipeID, *b.RecipeID)
	}
	wantHTML(t, body, `id="shot-`+id(shot)+`"`, "ran with DARK")
	lacksHTML(t, body, "Fits:", "Move it there")

	body = e.post(shotPath(shot, "/move"), url.Values{"suggested": {"1"}})
	wantHTML(t, body, `role="alert"`, "This shot has no suggestion.")

	body = e.post(shotPath(shot, "/move"), url.Values{"recipe_id": {id(espresso)}})
	if b := e.brewOf(shot); b.RecipeID == nil || *b.RecipeID != espresso || b.Link != "moved" {
		t.Fatalf("after move: recipe %v, link %q", b.RecipeID, b.Link)
	}
	wantHTML(t, body, `<div class="name">Espresso<span class="coffee">dark roast B</span></div>`, "moved")
	lacksHTML(t, body, "ran with")

	body = e.post(shotPath(shot, "/move"), url.Values{"recipe_id": {"none"}})
	if b := e.brewOf(shot); b.RecipeID != nil {
		t.Fatalf("after move to none: recipe %v", *b.RecipeID)
	}
	wantHTML(t, body, "not linked")

	// With a suggestion again: "Move it there" takes it.
	again := e.linked(dec(9, 7, 40), store.Reported{Label: "TEST B", SetpointC: f64(92), ProfileID: i64(2)})
	e.post(shotPath(again, "/move"), url.Values{"suggested": {"1"}})
	if b := e.brewOf(again); b.RecipeID == nil || *b.RecipeID != espresso || b.SuggestedRecipeID != nil {
		t.Errorf("suggested move: recipe %v, suggestion %v", b.RecipeID, b.SuggestedRecipeID)
	}

	flush := e.closed(dec(9, 7, 50), brew.Flush, store.Reported{})
	body = e.post(shotPath(flush, "/move"), url.Values{"recipe_id": {id(espresso)}})
	wantHTML(t, body, `role="alert"`, "a flush belongs to no recipe")
	for form, want := range map[string]int{"recipe_id=999": 404, "recipe_id=x": 400, "": 400} {
		v, _ := url.ParseQuery(form)
		if rec := panelPost(t, e.h, shotPath(shot, "/move"), v, "barista"); rec.Code != want {
			t.Errorf("move %q: %d, want %d", form, rec.Code, want)
		}
	}
}
