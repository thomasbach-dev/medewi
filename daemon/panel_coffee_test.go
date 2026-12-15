package daemon

import (
	"strings"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/brew"
	"github.com/thomasbach-dev/medewi/store"
)

func coffeePath(coffee int64, query string) string {
	return "/panel/coffees/" + id(coffee) + "/shots" + query
}

// coffeeOf is the coffee id of a recipe.
func (e *panelEnv) coffeeOf(recipe int64) int64 {
	e.t.Helper()
	r, err := e.st.Recipe(e.t.Context(), recipe)
	if err != nil {
		e.t.Fatal(err)
	}
	return r.CoffeeID
}

func TestVersionChanges(t *testing.T) {
	t.Parallel()
	base := store.RecipeVersion{Grind: "5.0", TargetOutG: 36, TemperatureC: 91, ProfileID: i64(1), ProfileName: "A", Dose: "X", DoseVolumeML: f64(40)}
	with := func(f func(*store.RecipeVersion)) store.RecipeVersion {
		v := base
		f(&v)
		return v
	}
	for name, c := range map[string]struct {
		cur  store.RecipeVersion
		want string
	}{
		"grind":       {with(func(v *store.RecipeVersion) { v.Grind = "4.5" }), "grinder 5.0 → 4.5"},
		"target":      {with(func(v *store.RecipeVersion) { v.TargetOutG = 38 }), "target out 36 g → 38 g"},
		"temperature": {with(func(v *store.RecipeVersion) { v.TemperatureC = 92 }), "temperature 91 °C → 92 °C"},
		"below 0.05":  {with(func(v *store.RecipeVersion) { v.TemperatureC = 91.04 }), ""},
		"profile":     {with(func(v *store.RecipeVersion) { v.ProfileID, v.ProfileName = i64(2), "B" }), "profile A → B"},
		"profile by label": {
			with(func(v *store.RecipeVersion) { v.ProfileID, v.ProfileName, v.ProfileLabel = i64(2), "", " SOAK 1.0 " }),
			"profile A → SOAK 1.0",
		},
		"profile none": {with(func(v *store.RecipeVersion) { v.ProfileID, v.ProfileName = nil, "" }), "profile A → none"},
		"dose":         {with(func(v *store.RecipeVersion) { v.Dose, v.DoseVolumeML = "Y", nil }), "dose X 40 ml → Y"},
		"dose volume":  {with(func(v *store.RecipeVersion) { v.DoseVolumeML = f64(45) }), "dose X 40 ml → X 45 ml"},
		"dose none":    {with(func(v *store.RecipeVersion) { v.Dose, v.DoseVolumeML = "", nil }), "dose X 40 ml → none"},
		"two": {
			with(func(v *store.RecipeVersion) { v.Grind, v.TargetOutG = "4.5", 38 }),
			"grinder 5.0 → 4.5, target out 36 g → 38 g",
		},
		"none": {base, ""},
	} {
		got := versionChanges(base, c.cur)
		if (c.want == "") != (len(got) == 0) || strings.Join(got, ", ") != c.want {
			t.Errorf("%s: %q, want %q", name, strings.Join(got, ", "), c.want)
		}
	}
}

// coffeeEnv is two recipes of medium roast A (a cappuccino and a flat
// white), the cappuccino with a second version, and four shots of the
// coffee: A (cappuccino v1), B (flat white), C (cappuccino v2, interrupted,
// a note) and D (cappuccino v2, today, ran with the other profile).
type coffeeEnv struct {
	*panelEnv
	coffee, cappuccino, flat int64
	a, b, c, d               int64
}

func newCoffeeEnv(t *testing.T) coffeeEnv {
	t.Helper()
	e := newPanelEnv(t)
	cappuccino, _ := e.twoRecipes()
	x := coffeeEnv{panelEnv: e, cappuccino: cappuccino, coffee: e.coffeeOf(cappuccino)}
	x.flat = e.recipe(e.batch(x.coffee, false), "Flat white", panelVersion(1, "2.6", ""), dec(1, 8, 0))
	x.a = e.shot(cappuccino, dec(7, 9, 0), store.Reported{}, false)
	e.version(cappuccino, panelVersion(1, "2.3", "Dbl Espresso"), dec(8, 8, 0))
	x.b = e.shot(x.flat, dec(8, 10, 0), store.Reported{}, false)
	x.c = e.closed(dec(8, 16, 2), "truncated-lost", store.Reported{})
	if err := e.st.MoveBrew(t.Context(), x.c, &cappuccino); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetBrewWeights(t.Context(), x.c, nil, f64(36)); err != nil {
		t.Fatal(err)
	}
	if err := e.d.SetBrewNote(t.Context(), x.c, "sour"); err != nil {
		t.Fatal(err)
	}
	x.d = e.shot(cappuccino, dec(9, 7, 51), store.Reported{Label: "TEST B", SetpointC: f64(92), ProfileID: i64(2)}, false)
	return x
}

func TestPanelCoffeeShots(t *testing.T) {
	t.Parallel()
	x := newCoffeeEnv(t)
	page := x.get(coffeePath(x.coffee, ""), "barista")
	wantHTML(t, page, "<!doctype html>", "medium roast A · 4 shots", `href="/"`, "‹ back",
		// A line's head is one line, as in the design: day, drink, version.
		"Today 07:51 · Cappuccino · v2</div>", "Tue 8 Dec 16:02 · Cappuccino · v2 · interrupted</div>",
		"Mon 7 Dec 09:00 · Cappuccino · v1</div>", "Flat white · v1</div>",
		"grinder 2.3 · 18.0 g in → 36 g out · 27.8 s · peak 9.1 bar",
		"grinder 2.3 · 18.0 g in · 30.0 s", "“sour”",
		"ran with DARK; the recipe says soak",
		`href="`+shotPath(x.d, "")+`"`, `href="`+shotPath(x.a, "")+`"`)
	lacksHTML(t, page, "50 more", "Pick the shot")
	order := []int64{x.d, x.c, x.b, x.a}
	last := -1
	for _, id := range order {
		i := strings.Index(page, `href="`+shotPath(id, "")+`"`)
		if i < 0 || i < last {
			t.Fatalf("shot %d at %d after %d: not newest first", id, i, last)
		}
		last = i
	}
	if n := countHTML(page, "interrupted"); n != 1 {
		t.Errorf("%d times interrupted, want 1", n)
	}
	// The change line stands above the newer shot of the recipe; the flat
	// white between them does not hide it, and names the drink.
	const change = `<p class="meta change">Cappuccino, version 2: grinder 2.4 → 2.3</p>`
	wantHTML(t, page, change)
	if n := countHTML(page, "class=\"meta change\""); n != 1 {
		t.Errorf("%d change lines, want 1", n)
	}
	if i, c, b := strings.Index(page, change), strings.Index(page, shotPath(x.c, "")), strings.Index(page, shotPath(x.b, "")); i > c || i < strings.Index(page, shotPath(x.d, "")) || c > b {
		t.Errorf("change line at %d, shot C at %d, B at %d", i, c, b)
	}

	if rec := panelGet(t, x.h, coffeePath(999, ""), "barista"); rec.Code != 404 {
		t.Errorf("unknown coffee: %d, want 404", rec.Code)
	}
	if rec := panelGet(t, x.h, "/panel/coffees/x/shots", "barista"); rec.Code != 400 {
		t.Errorf("bad id: %d, want 400", rec.Code)
	}
}

func TestPanelCoffeeShotsSingleRecipe(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	_, espresso := e.twoRecipes()
	e.shot(espresso, dec(7, 9, 0), store.Reported{}, false)
	e.version(espresso, panelVersion(2, "1.8", ""), dec(8, 8, 0))
	e.shot(espresso, dec(9, 7, 0), store.Reported{}, false)
	page := e.get(coffeePath(e.coffeeOf(espresso), ""), "barista")
	wantHTML(t, page, "dark roast B · 2 shots", `<p class="meta change">version 2: grinder 1.9 → 1.8</p>`)
}

func TestPanelCoffeeShotsPages(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	_, espresso := e.twoRecipes()
	var shots []int64
	for i := range 51 {
		shots = append(shots, e.shot(espresso, dec(2, 8, 0).Add(time.Duration(i)*time.Minute), store.Reported{}, false))
	}
	coffee := e.coffeeOf(espresso)
	first := e.get(coffeePath(coffee, ""), "barista")
	wantHTML(t, first, "dark roast B · 51 shots", `href="`+coffeePath(coffee, "?offset=50")+`"`, "50 more", shotPath(shots[50], ""))
	if n := countHTML(first, `href="/panel/shots/`); n != 50 {
		t.Errorf("%d shots on the first page, want 50", n)
	}
	lacksHTML(t, first, `href="`+shotPath(shots[0], "")+`"`)
	second := e.get(coffeePath(coffee, "?offset=50"), "barista")
	wantHTML(t, second, `href="`+shotPath(shots[0], "")+`"`)
	lacksHTML(t, second, "50 more")
	if n := countHTML(second, `href="/panel/shots/`); n != 1 {
		t.Errorf("%d shots on the second page, want 1", n)
	}
	// The picking survives the paging.
	wantHTML(t, e.get(coffeePath(coffee, "?pick="+id(shots[3])), "barista"), "?offset=50&amp;pick="+id(shots[3]))
}

// The change line above the oldest shot of a page looks past the page.
func TestPanelCoffeeShotsChangeAtPageEnd(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	_, espresso := e.twoRecipes()
	oldest := e.shot(espresso, dec(1, 8, 0), store.Reported{}, false)
	e.version(espresso, panelVersion(2, "1.8", ""), dec(1, 9, 0))
	var shots []int64
	for i := range 50 {
		shots = append(shots, e.shot(espresso, dec(2, 8, 0).Add(time.Duration(i)*time.Minute), store.Reported{}, false))
	}
	coffee := e.coffeeOf(espresso)
	first := e.get(coffeePath(coffee, ""), "barista")
	const change = `<p class="meta change">version 2: grinder 1.9 → 1.8</p>`
	wantHTML(t, first, change)
	lacksHTML(t, first, `href="`+shotPath(oldest, "")+`"`)
	if i, j := strings.Index(first, change), strings.Index(first, `href="`+shotPath(shots[0], "")+`"`); i < 0 || i > j {
		t.Errorf("change line at %d, the page's oldest shot at %d", i, j)
	}
	lacksHTML(t, e.get(coffeePath(coffee, "?offset=50"), "barista"), "change")
}

func TestPanelCoffeeShotsPick(t *testing.T) {
	t.Parallel()
	x := newCoffeeEnv(t)
	page := x.get(coffeePath(x.coffee, "?pick="+id(x.d)), "barista")
	wantHTML(t, page, "Pick the shot to draw behind",
		`href="`+shotPath(x.d, "?with="+id(x.c))+`"`, `href="`+shotPath(x.d, "?with="+id(x.a))+`"`)
	wantHTML(t, page, `href="`+shotPath(x.d, "?with="+id(x.b))+`"`)
	lacksHTML(t, page, "?with="+id(x.d)+`"`, `href="`+shotPath(x.c, "")+`"`, "medium roast A · 4 shots")
	wantHTML(t, page, `href="`+shotPath(x.d, "")+`">‹ back`)
}

func TestPanelOlder(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	e.twoRecipes()
	loose := e.closed(dec(7, 9, 0), brew.Shot, store.Reported{})
	yesterday := e.linked(dec(8, 16, 2), store.Reported{})
	e.closed(dec(8, 16, 30), brew.Flush, store.Reported{})
	page := e.get("/panel/shots/older", "barista")
	wantHTML(t, page, "<!doctype html>", `href="/">‹ back`, "<h2>Tue 8 Dec</h2>", "<h2>Mon 7 Dec</h2>",
		"16:30 · flush · 27.8 s", `href="`+shotPath(yesterday, "")+`"`, "Cappuccino, medium roast A",
		"not linked", `href="`+shotPath(loose, "")+`"`)
	lacksHTML(t, page, "50 more", "No shot yet.")
	if a, b := strings.Index(page, "Tue 8 Dec"), strings.Index(page, "Mon 7 Dec"); a > b {
		t.Errorf("days out of order: %d, %d", a, b)
	}
	if n := countHTML(page, "<h2>"); n != 2 {
		t.Errorf("%d day headings, want 2", n)
	}
	if n := countHTML(page, `href="/panel/shots/`); n != 2 {
		t.Errorf("%d links to shots, want 2 (the flush is none)", n)
	}
	// "older" is not a shot's id.
	if rec := panelGet(t, e.h, "/panel/shots/older", "barista"); rec.Code != 200 {
		t.Errorf("older: %d, want 200", rec.Code)
	}
	if rec := panelGet(t, e.h, "/panel/shots/x", "barista"); rec.Code != 400 {
		t.Errorf("bad shot id: %d, want 400", rec.Code)
	}
	wantHTML(t, e.get("/", "barista"), `<a href="/panel/shots/older">older</a>`)
	wantHTML(t, e.get("/panel/shots", "barista"), `<a href="/panel/shots/older">older</a>`)
	e.d.update(func(s *Status) { s.BrewOpen = true })
	if _, err := e.st.BeginBrew(t.Context(), dec(9, 7, 50), store.Reported{}); err != nil {
		t.Fatal(err)
	}
	wantHTML(t, e.get("/panel/shots", "barista"), "Shot running", `<a href="/panel/shots/older">older</a>`)
}

func TestPanelOlderPages(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	var first int64
	for i := range 51 {
		id := e.closed(dec(2, 8, 0).Add(time.Duration(i)*time.Minute), brew.Shot, store.Reported{})
		if i == 0 {
			first = id
		}
	}
	p1 := e.get("/panel/shots/older", "barista")
	wantHTML(t, p1, `href="/panel/shots/older?offset=50"`, "50 more")
	lacksHTML(t, p1, `href="`+shotPath(first, "")+`"`)
	p2 := e.get("/panel/shots/older?offset=50", "barista")
	wantHTML(t, p2, `href="`+shotPath(first, "")+`"`)
	lacksHTML(t, p2, "50 more")
}
