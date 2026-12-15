package daemon

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/store"
)

// post posts form to path as the barista and returns the body of the 200 answer.
func (e *panelEnv) post(path string, form url.Values) string {
	const view = "barista"
	e.t.Helper()
	rec := panelPost(e.t, e.h, path, form, view)
	if rec.Code != 200 {
		e.t.Fatalf("POST %s %v: %d %s", path, form, rec.Code, rec.Body)
	}
	return rec.Body.String()
}

func TestRecipeCards(t *testing.T) {
	t.Parallel()
	at := dec(9, 8, 0)
	in := 18.0
	wants := func(profile int64, name string) store.RecipeVersion {
		return store.RecipeVersion{TargetOutG: 45, ProfileID: &profile, ProfileName: name}
	}
	recipes := []store.Recipe{
		{ID: 1, DrinkName: "Espresso", CoffeeName: "dark roast B", Current: wants(1, "soak")},
		{ID: 2, DrinkName: "Cappuccino", CoffeeName: "medium roast A", GramsIn: &in, Current: wants(1, "soak")},
		{ID: 3, DrinkName: "Americano", CoffeeName: "light roast C", Current: wants(1, "soak")},
		{ID: 4, DrinkName: "Americano", CoffeeName: "dark roast B", BatchFinished: true, Current: wants(1, "soak")},
		{ID: 5, DrinkName: "Americano", CoffeeName: "dark roast B", Current: wants(1, "soak")},
	}
	c := store.Choice{DefaultRecipeID: i64(2), NextRecipeID: i64(3), NextSetAt: &at}
	got := recipeCards(recipes, c, store.Reported{Label: "DARK", ProfileID: i64(2)}, at.Add(2*time.Minute))
	var ids []int64
	for _, card := range got {
		ids = append(ids, card.ID)
	}
	if len(ids) != 4 || ids[0] != 2 || ids[1] != 5 || ids[2] != 1 || ids[3] != 3 {
		t.Fatalf("order = %v, want 2 5 1 3", ids)
	}
	def, plain, next := got[0], got[1], got[3]
	if !def.Default || def.Next || def.Ratio != "1:2.5" || !def.Warn || def.WarnMachine != "DARK" || def.WarnWants != "soak" {
		t.Errorf("default = %+v", def)
	}
	if plain.Default || plain.Next || plain.Ratio != "" || plain.Warn {
		t.Errorf("plain = %+v", plain)
	}
	if !next.Next || next.NextMinutes != 28 || !next.Warn {
		t.Errorf("next = %+v", next)
	}
}

func TestPanelRecipes(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	cappuccino, espresso := e.twoRecipes()
	if err := e.st.SetNext(t.Context(), &espresso, e.now); err != nil {
		t.Fatal(err)
	}
	body := e.get("/panel/recipes", "barista")
	wantHTML(t, body, `<section id="recipes"`, `hx-get="/panel/recipes"`, `hx-trigger="every 2s [panelIdle(this)]"`,
		`<div class="name">Cappuccino<span class="coffee">medium roast A</span></div>`,
		`<div class="name">Espresso<span class="coffee">dark roast B</span></div>`,
		"18.0 g in", "12 doses left", "version 1", "2.4", "45 g", "1:2.5", "Dbl Espresso", "62 ml", "soak", "92.0 °C",
		"spicy, dark chocolate", `hx-post="/panel/recipes/`+id(cappuccino)+`/description"`, `name="description"`,
		`hx-post="/panel/default"`, `hx-post="/panel/next"`, `name="from" value="recipes"`,
		`href="/panel/recipes/`+id(cappuccino)+`/adjust"`, `href="/panel/recipes/`+id(espresso)+`/adjust"`,
		"next · 30 min", "clear", `href="/panel/coffees/`+id(e.coffeeOf(cappuccino))+`/shots"`, "shots of this coffee")
	lacksHTML(t, body, "<html", `name="temperature`, `name="temp`, `role="alert"`)
	if n := countHTML(body, "Make default"); n != 1 {
		t.Errorf("%d times Make default, want 1 (not on the default)", n)
	}
	if n := countHTML(body, ">Next shot<"); n != 1 {
		t.Errorf("%d times Next shot, want 1 (not on the next recipe)", n)
	}
	if c, x := strings.Index(body, "Cappuccino"), strings.Index(body, "Espresso"); c < 0 || c > x {
		t.Errorf("the default does not come first: %d, %d", c, x)
	}
	// The warning stands on the default's and the next recipe's card.
	reportSelecting(t, e.d, "TEST C")
	warned := e.get("/panel/recipes", "barista")
	wantHTML(t, warned, "The machine is set to TEST C. This recipe wants soak.",
		"The machine is set to TEST C. This recipe wants DARK.")
	// The whole page holds the part.
	wantHTML(t, e.get("/", "barista"), `<section id="recipes"`, "spicy, dark chocolate")

	// "Next shot" from a card answers with the recipes, not the regular's part.
	next := e.post("/panel/next", url.Values{"recipe_id": {id(cappuccino)}, "from": {"recipes"}})
	wantHTML(t, next, `<section id="recipes"`)
	lacksHTML(t, next, `id="regular"`)
	if c := e.choice(); c.NextRecipeID == nil || *c.NextRecipeID != cappuccino {
		t.Errorf("next = %v", c.NextRecipeID)
	}
	cleared := e.post("/panel/next", url.Values{"recipe_id": {""}, "from": {"recipes"}})
	lacksHTML(t, cleared, "next · ")
}

func TestPanelMakeDefault(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	cappuccino, espresso := e.twoRecipes()
	body := e.post("/panel/default", url.Values{"recipe_id": {id(espresso)}})
	if c := e.choice(); c.DefaultRecipeID == nil || *c.DefaultRecipeID != espresso {
		t.Fatalf("default = %v", c.DefaultRecipeID)
	}
	wantHTML(t, body, `<section id="recipes"`)
	if x, c := strings.Index(body, "Espresso"), strings.Index(body, "Cappuccino"); x < 0 || x > c {
		t.Errorf("the new default does not come first: %d, %d", x, c)
	}

	r, err := e.st.Recipe(t.Context(), cappuccino)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.FinishBatch(t.Context(), r.BatchID, e.now); err != nil {
		t.Fatal(err)
	}
	body = e.post("/panel/default", url.Values{"recipe_id": {id(cappuccino)}})
	wantHTML(t, body, `role="alert"`, "This coffee is finished.")
	if c := e.choice(); c.DefaultRecipeID == nil || *c.DefaultRecipeID != espresso {
		t.Errorf("default after a refusal = %v", c.DefaultRecipeID)
	}
	for bad, want := range map[string]int{"999": 404, "": 400, "x": 400} {
		if rec := panelPost(t, e.h, "/panel/default", url.Values{"recipe_id": {bad}}, "barista"); rec.Code != want {
			t.Errorf("recipe_id %q: %d, want %d", bad, rec.Code, want)
		}
	}
}

func TestPanelDescription(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	_, espresso := e.twoRecipes()
	path := "/panel/recipes/" + id(espresso) + "/description"
	described := func() string {
		r, err := e.st.Recipe(t.Context(), espresso)
		if err != nil {
			t.Fatal(err)
		}
		return r.Description
	}
	body := e.post(path, url.Values{"description": {"  soft, milk chocolate "}})
	if described() != "soft, milk chocolate" {
		t.Fatalf("stored %q", described())
	}
	wantHTML(t, body, `<section id="recipes"`, "soft, milk chocolate")

	for _, bad := range []string{strings.Repeat("x", 81), "two\nlines"} {
		body = e.post(path, url.Values{"description": {bad}})
		wantHTML(t, body, `role="alert"`, "at most 80")
		if described() != "soft, milk chocolate" {
			t.Fatalf("a refused description was stored: %q", described())
		}
	}
	e.post(path, url.Values{"description": {""}})
	if described() != "" {
		t.Errorf("not cleared: %q", described())
	}
	if rec := panelPost(t, e.h, "/panel/recipes/999/description", url.Values{"description": {"x"}}, "barista"); rec.Code != 404 {
		t.Errorf("unknown recipe: %d, want 404", rec.Code)
	}
}

// Text from the database comes out escaped on every screen.
func TestPanelEscapes(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	plain := e.recipe(e.batch(e.coffee(store.Coffee{Name: "<b>x</b>"}), true), "Espresso", panelVersion(1, "<1>", "<i>d</i>"), dec(1, 8, 0))
	described := e.recipe(e.batch(e.coffee(store.Coffee{Name: "<u>y</u>"}), true), "Cappuccino", panelVersion(1, "2", ""), dec(1, 8, 0))
	if err := e.st.SetRecipeDescription(t.Context(), described, `"a" & <s>`); err != nil {
		t.Fatal(err)
	}
	recipes := e.get("/panel/recipes", "barista")
	pick := e.get("/panel/regular", "")
	steps := e.next(url.Values{"recipe_id": {id(plain)}, "from": {"regular"}}, "")
	for name, body := range map[string]string{"recipes": recipes, "pick": pick, "steps": steps} {
		lacksHTML(t, body, "<b>x</b>", "<u>y</u>", "<1>", "<i>d</i>", "<s>")
		if !strings.Contains(body, "&lt;b&gt;x&lt;/b&gt;") {
			t.Errorf("%s lacks the escaped coffee name", name)
		}
	}
	wantHTML(t, recipes, "&lt;1&gt;", "&lt;i&gt;d&lt;/i&gt;", "&#34;a&#34; &amp; &lt;s&gt;")
	wantHTML(t, pick, "&#34;a&#34; &amp; &lt;s&gt;")
	wantHTML(t, steps, "&lt;1&gt;", "&lt;i&gt;d&lt;/i&gt;")
}
