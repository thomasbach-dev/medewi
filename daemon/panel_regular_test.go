package daemon

import (
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/store"
)

// panelEnv is a daemon that is not running, with a store the test fills,
// a clock the test moves and the profiles 1 to 3 (TEST A, TEST B, TEST C;
// profile 1 is named "soak", profile 2 "DARK"). The machine's selected
// profile is set with reportSelecting.
type panelEnv struct {
	*exportFixture
	d   *Daemon
	h   http.Handler
	now time.Time
}

func newPanelEnv(t *testing.T) *panelEnv {
	t.Helper()
	d := staleDaemon(t)
	e := &panelEnv{
		exportFixture: &exportFixture{t: t, st: d.Store(), drinks: map[string]int64{}},
		d:             d, now: dec(9, 8, 0),
	}
	d.tn.now = func() time.Time { return e.now }
	storeProfiles(t, e.st)
	for id, name := range map[int64]string{1: "soak", 2: "DARK"} {
		if err := e.st.UpdateProfile(id, name, nil); err != nil {
			t.Fatal(err)
		}
	}
	d.loadReadLabels()
	e.h = NewHandler(d, nil)
	return e
}

// version is a version with the given profile, grind setting and dose.
func panelVersion(profile int64, grind, dose string) store.RecipeVersion {
	v := store.RecipeVersion{TemperatureC: 92, Grind: grind, TargetOutG: 45, Dose: dose, ProfileID: &profile}
	if dose != "" {
		v.DoseVolumeML = f64(62)
	}
	return v
}

// twoRecipes stores a cappuccino of medium roast A (portioned, described,
// the default, profile soak) and an espresso of dark roast B (not
// portioned, no description, profile DARK), and returns their ids.
func (e *panelEnv) twoRecipes() (cappuccino, espresso int64) {
	e.t.Helper()
	ctx := e.t.Context()
	cappuccino = e.recipe(e.batch(e.coffee(store.Coffee{Name: "medium roast A"}), true), "Cappuccino",
		panelVersion(1, "2.4", "Dbl Espresso"), dec(1, 8, 0))
	espresso = e.recipe(e.batch(e.coffee(store.Coffee{Name: "dark roast B"}), false), "Espresso",
		panelVersion(2, "1.9", ""), dec(1, 8, 0))
	if err := e.st.SetRecipeDescription(ctx, cappuccino, "spicy, dark chocolate"); err != nil {
		e.t.Fatal(err)
	}
	if err := e.st.SetDefault(ctx, &cappuccino); err != nil {
		e.t.Fatal(err)
	}
	return cappuccino, espresso
}

func (e *panelEnv) get(path, view string) string {
	e.t.Helper()
	rec := panelGet(e.t, e.h, path, view)
	if rec.Code != 200 {
		e.t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body)
	}
	return rec.Body.String()
}

// next posts form to /panel/next.
func (e *panelEnv) next(form url.Values, view string) string {
	const path = "/panel/next"
	e.t.Helper()
	rec := panelPost(e.t, e.h, path, form, view)
	if rec.Code != 200 {
		e.t.Fatalf("POST %s %v: %d %s", path, form, rec.Code, rec.Body)
	}
	return rec.Body.String()
}

func (e *panelEnv) choice() store.Choice {
	e.t.Helper()
	c, err := e.st.Choice(e.t.Context(), e.now)
	if err != nil {
		e.t.Fatal(err)
	}
	return c
}

func id(n int64) string { return strconv.FormatInt(n, 10) }

func TestPickButtons(t *testing.T) {
	t.Parallel()
	left := 9
	recipes := []store.Recipe{
		{ID: 1, DrinkName: "Espresso", CoffeeName: "dark roast B"},
		{ID: 2, DrinkName: "Cappuccino", CoffeeName: "medium roast A", Description: "spicy, dark chocolate", DosesLeft: &left},
		{ID: 3, DrinkName: "Cappuccino", CoffeeName: "light roast C", Description: "soft, milk chocolate"},
		{ID: 4, DrinkName: "Americano", CoffeeName: "light roast C", BatchFinished: true},
		{ID: 5, DrinkName: "Americano", CoffeeName: "dark roast B"},
	}
	got := pickButtons(recipes, store.Choice{DefaultRecipeID: i64(1)})
	want := []pickButton{
		{RecipeID: 1, Drink: "Espresso", Line: "dark roast B", Usual: true},
		{RecipeID: 5, Drink: "Americano", Line: "dark roast B"},
		{RecipeID: 3, Drink: "Cappuccino", Line: "soft, milk chocolate"},
		{RecipeID: 2, Drink: "Cappuccino", Line: "spicy, dark chocolate", DosesLeft: &left},
	}
	if len(got) != len(want) {
		t.Fatalf("buttons = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("button %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	none := pickButtons(recipes, store.Choice{})
	if len(none) != 4 || none[0].RecipeID != 5 || none[0].Usual || none[3].RecipeID != 1 {
		t.Errorf("without a default = %+v", none)
	}
}

func TestStepsFor(t *testing.T) {
	t.Parallel()
	left := 9
	at := dec(9, 8, 0)
	c := store.Choice{NextRecipeID: i64(2), NextSetAt: &at}
	r := store.Recipe{
		ID: 2, DrinkName: "Cappuccino", CoffeeName: "medium roast A", Description: "spicy, dark chocolate", DosesLeft: &left,
		Current: store.RecipeVersion{Grind: "2.4", Dose: "Dbl Espresso", ProfileID: i64(1), ProfileName: "soak"},
	}
	got := stepsFor(r, c, store.Reported{Label: "DARK", ProfileID: i64(2)}, at.Add(50*time.Second))
	want := stepsView{
		RecipeID: 2, Drink: "Cappuccino", Line: "spicy, dark chocolate", Until: at.Add(30 * time.Minute), MinutesLeft: 30,
		Coffee: "medium roast A", CoffeeLabel: "from the freezer", Grind: "2.4", Dose: "Dbl Espresso",
		WarnMachine: "DARK", WarnWants: "soak", Warn: true,
	}
	if got != want {
		t.Errorf("steps = %+v, want %+v", got, want)
	}
	r.DosesLeft, r.Description = nil, ""
	got = stepsFor(r, c, store.Reported{Label: "x", ProfileID: i64(1)}, at.Add(29*time.Minute+10*time.Second))
	if got.CoffeeLabel != "coffee" || got.Line != "medium roast A" || got.MinutesLeft != 1 || got.Warn {
		t.Errorf("not portioned, late = %+v", got)
	}
}

func TestPanelRegularPick(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	empty := e.get("/panel/regular", "")
	wantHTML(t, empty, `<main id="regular"`, `hx-get="/panel/regular"`, `hx-trigger="every 2s [panelIdle(this)]"`, "No coffee is open.")
	lacksHTML(t, empty, "<button", "What are you making?")

	cappuccino, espresso := e.twoRecipes()
	pick := e.get("/panel/regular", "")
	wantHTML(t, pick, "What are you making?", `hx-post="/panel/next"`,
		`name="recipe_id" value="`+id(cappuccino)+`"`, `name="recipe_id" value="`+id(espresso)+`"`,
		"Cappuccino", "spicy, dark chocolate", "the usual", "12 doses left", "Espresso", "dark roast B")
	// The coffee's name is not on a button that has a description, and the
	// espresso's batch is not portioned: one "doses left" only.
	lacksHTML(t, pick, "medium roast A", "soak", "DARK", "grinder", "<html")
	if n := countHTML(pick, "doses left"); n != 1 {
		t.Errorf("%d times doses left, want 1", n)
	}
	if n := countHTML(pick, "the usual"); n != 1 {
		t.Errorf("%d times the usual, want 1", n)
	}
	// The whole page holds the same part.
	wantHTML(t, e.get("/", ""), "What are you making?", "spicy, dark chocolate")
	lacksHTML(t, e.get("/", "barista"), "What are you making?")
}

func TestPanelRegularSteps(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	cappuccino, espresso := e.twoRecipes()

	steps := e.next(url.Values{"recipe_id": {id(cappuccino)}, "from": {"regular"}}, "")
	if c := e.choice(); c.NextRecipeID == nil || *c.NextRecipeID != cappuccino || !c.NextSetAt.Equal(e.now) {
		t.Fatalf("choice = %+v", c)
	}
	wantHTML(t, steps, `<main id="regular"`, "Cappuccino", "spicy, dark chocolate", "next shot", "30 min",
		"from the freezer", "medium roast A", "grinder", "2.4", "press on the machine", "Dbl Espresso",
		"not this one", `name="recipe_id" value=""`)
	// No profile on her screen while nothing is known to differ.
	lacksHTML(t, steps, "soak", "DARK", "TEST", "The machine is set to", "What are you making?", "92")

	reportSelecting(t, e.d, "TEST B")
	wantHTML(t, e.get("/panel/regular", ""), "The machine is set to TEST B. This drink wants soak.")
	reportSelecting(t, e.d, "TEST A")
	lacksHTML(t, e.get("/panel/regular", ""), "The machine is set to", "soak")

	// The espresso: not portioned, no dose, no description.
	steps = e.next(url.Values{"recipe_id": {id(espresso)}, "from": {"regular"}}, "")
	wantHTML(t, steps, "Espresso", "dark roast B", "coffee", "grinder", "1.9")
	lacksHTML(t, steps, "from the freezer", "press on the machine")
}

func TestPanelRegularReturns(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	cappuccino, _ := e.twoRecipes()
	e.next(url.Values{"recipe_id": {id(cappuccino)}, "from": {"regular"}}, "")
	e.now = e.now.Add(29 * time.Minute)
	wantHTML(t, e.get("/panel/regular", ""), "next shot", "1 min")
	e.now = e.now.Add(2 * time.Minute)
	wantHTML(t, e.get("/panel/regular", ""), "What are you making?")

	e.next(url.Values{"recipe_id": {id(cappuccino)}, "from": {"regular"}}, "")
	back := e.next(url.Values{"recipe_id": {""}, "from": {"regular"}}, "barista") // the part follows "from", not the view
	wantHTML(t, back, "What are you making?")
	if c := e.choice(); c.NextRecipeID != nil {
		t.Errorf("next after not this one = %v", *c.NextRecipeID)
	}
}

func TestPanelNextFinishedBatch(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	cappuccino, espresso := e.twoRecipes()
	r, err := e.st.Recipe(t.Context(), espresso)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.FinishBatch(t.Context(), r.BatchID, e.now); err != nil {
		t.Fatal(err)
	}
	body := e.next(url.Values{"recipe_id": {id(espresso)}, "from": {"regular"}}, "")
	wantHTML(t, body, "What are you making?", `role="alert"`, "This coffee is finished.", "Cappuccino")
	if c := e.choice(); c.NextRecipeID != nil {
		t.Errorf("next = %v, want none", *c.NextRecipeID)
	}
	for _, bad := range []string{"999", "x", "-1"} {
		rec := panelPost(t, e.h, "/panel/next", url.Values{"recipe_id": {bad}}, "")
		if want := map[string]int{"999": 404, "x": 400, "-1": 400}[bad]; rec.Code != want {
			t.Errorf("recipe_id %q: %d, want %d", bad, rec.Code, want)
		}
	}
	_ = cappuccino
}
