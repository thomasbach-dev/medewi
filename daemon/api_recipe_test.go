package daemon

import (
	"net/http"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/store"
)

// storeProfiles stores a read of three slots, which makes the profiles 1 to
// 3: TEST A, TEST B and TEST C.
func storeProfiles(t *testing.T, st *store.Store) {
	t.Helper()
	m := backup.Machine{Slots: [4]backup.Slot{
		{Label: "TEST A", Profile: shotAt(6)},
		{Label: "TEST B", Profile: shotAt(7)},
		{Label: "TEST C", Profile: shotAt(8)},
		{Empty: true},
	}}
	if _, _, _, err := st.AddMachineRead(m, "3.2", "medewictl", time.Date(2026, 12, 7, 8, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
}

// recipeHandler is batchHandler with a drink, an open batch and the
// profiles 1 to 3 (see storeProfiles).
func recipeHandler(t *testing.T) http.Handler {
	t.Helper()
	h, _ := recipeEnv(t)
	return h
}

// recipeEnv is recipeHandler with its store.
func recipeEnv(t *testing.T) (http.Handler, *store.Store) {
	t.Helper()
	st := openStore(t)
	storeProfiles(t, st)
	d := New(daemonConfig("127.0.0.1:1", st))
	d.tn.now = func() time.Time { return time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC) }
	h := NewHandler(d, nil)
	wantCode(t, invDo(t, h, "POST", "/api/coffees", `{"name":"medium roast A"}`), 200, "")
	wantCode(t, invDo(t, h, "POST", "/api/drinks", `{"name":"Espresso"}`), 200, "")
	wantCode(t, invDo(t, h, "POST", "/api/batches", `{"coffee_id":1,"opened_on":"2026-12-01"}`), 200, "")
	return h, st
}

func portionFirst(t *testing.T, h http.Handler) {
	t.Helper()
	wantCode(t, invDo(t, h, "POST", "/api/batches/1/portion", `{"grams_in":18,"doses":16,"frozen_on":"2026-12-02"}`), 200, "")
}

const recipeBody = `{"batch_id":1,"drink_id":1,"version":{"temperature_c":92,"grind":"2.4","target_out_g":45,"dose":"Dbl Espresso","dose_volume_ml":62,"profile_id":1}}`

func TestAPIRecipe(t *testing.T) {
	t.Parallel()
	h := recipeHandler(t)
	portionFirst(t, h)
	rec := invDo(t, h, "POST", "/api/recipes", recipeBody)
	wantCode(t, rec, 200, "")
	r := decode[map[string]any](t, rec)
	cur, _ := r["current"].(map[string]any)
	if cur["seq"] != float64(1) || r["ratio"] != 2.5 || r["grams_in"] != float64(18) || r["doses_left"] != float64(16) ||
		r["coffee_name"] != "medium roast A" || r["drink_name"] != "Espresso" || r["batch_finished"] != false ||
		cur["dose_volume_ml"] != float64(62) || cur["dose"] != "Dbl Espresso" ||
		cur["profile_id"] != float64(1) || cur["profile_name"] != "TEST A" || cur["profile_label"] != "TEST A" {
		t.Fatalf("recipe = %v", r)
	}
	wantCode(t, invDo(t, h, "POST", "/api/recipes", recipeBody), 409, "recipe 1")

	rec = invDo(t, h, "POST", "/api/recipes/1/versions", `{"temperature_c":93,"grind":"2.2","target_out_g":45,"note":"a bit sour","profile_id":2}`)
	wantCode(t, rec, 200, "")
	if v := decode[map[string]any](t, rec); v["seq"] != float64(2) || v["note"] != "a bit sour" || v["dose_volume_ml"] != nil ||
		v["profile_id"] != float64(2) || v["profile_name"] != "TEST B" {
		t.Fatalf("version = %v", v)
	}
	r = decode[map[string]any](t, apiDo(t, h, "GET", "/api/recipes/1", ""))
	vs, _ := r["versions"].([]any)
	if cur, _ = r["current"].(map[string]any); cur["seq"] != float64(2) || len(vs) != 2 ||
		vs[0].(map[string]any)["seq"] != float64(2) || vs[1].(map[string]any)["grind"] != "2.4" ||
		vs[0].(map[string]any)["profile_label"] != "TEST B" || vs[1].(map[string]any)["profile_label"] != "TEST A" {
		t.Fatalf("recipe = %v", r)
	}
	l := decode[[]map[string]any](t, apiDo(t, h, "GET", "/api/recipes", ""))
	if _, has := l[0]["versions"]; len(l) != 1 || has {
		t.Fatalf("list = %v", l)
	}
	wantCode(t, apiDo(t, h, "GET", "/api/recipes/9", ""), 404, "")
	wantCode(t, invDo(t, h, "POST", "/api/recipes/9/versions", `{"temperature_c":93,"grind":"2.2","target_out_g":45,"profile_id":1}`), 404, "")
}

func TestAPIRecipeChecks(t *testing.T) {
	t.Parallel()
	h := recipeHandler(t)
	ver := func(temp, grind, out, vol string) string {
		return `{"batch_id":1,"drink_id":1,"version":{` + temp + `,"grind":"` + grind + `",` + out + vol + `}}`
	}
	for _, c := range []struct{ body, field string }{
		{ver(`"temperature_c":79.9`, "2", `"target_out_g":40`, ""), "temperature_c"},
		{ver(`"temperature_c":105.1`, "2", `"target_out_g":40`, ""), "temperature_c"},
		{ver(`"temperature_c":92`, " ", `"target_out_g":40`, ""), "grind"},
		{ver(`"temperature_c":92`, "2", `"target_out_g":0`, ""), "target_out_g"},
		{ver(`"temperature_c":92`, "2", `"target_out_g":201`, ""), "target_out_g"},
		{ver(`"temperature_c":92`, "2", `"target_out_g":40`, `,"dose_volume_ml":1000`), "dose_volume_ml"},
		{ver(`"temperature_c":92`, "2", `"target_out_g":40`, `,"dose":"a\nb"`), "dose"},
		{ver(`"temperature_c":92`, "2", `"target_out_g":40`, `,"note":"a\nb"`), "note"},
		{`{"batch_id":1,"drink_id":1,"version":{"grind":"2","target_out_g":40,"profile_id":1}}`, "temperature_c"},
		{`{"batch_id":1,"drink_id":1,"version":{"temperature_c":92,"grind":"2","profile_id":1}}`, "target_out_g"},
		{`{"batch_id":1,"drink_id":1}`, "version"},
		{`{"drink_id":1,"version":{"temperature_c":92,"grind":"2","target_out_g":40,"profile_id":1}}`, "batch_id"},
	} {
		wantCode(t, invDo(t, h, "POST", "/api/recipes", c.body), 400, c.field)
	}
	ok := `"version":{"temperature_c":92,"grind":"2","target_out_g":40,"profile_id":1}`
	wantCode(t, invDo(t, h, "POST", "/api/recipes", `{"batch_id":9,"drink_id":1,`+ok+`}`), 404, "batch_id")
	wantCode(t, invDo(t, h, "POST", "/api/recipes", `{"batch_id":1,"drink_id":9,`+ok+`}`), 404, "drink_id")

	// A batch without grams in: no ratio.
	r := decode[map[string]any](t, invDo(t, h, "POST", "/api/recipes", `{"batch_id":1,"drink_id":1,`+ok+`}`))
	if v, has := r["ratio"]; !has || v != nil || r["grams_in"] != nil {
		t.Fatalf("recipe = %v", r)
	}
	wantCode(t, invDo(t, h, "POST", "/api/recipes/1/versions", `{"temperature_c":92,"grind":"2","target_out_g":0,"profile_id":1}`), 400, "target_out_g")

	wantCode(t, apiDo(t, h, "POST", "/api/batches/1/finish", ""), 200, "")
	wantCode(t, invDo(t, h, "POST", "/api/recipes/1/versions", `{"temperature_c":92,"grind":"2","target_out_g":40,"profile_id":1}`), 409, "finished")
	if got := apiDo(t, h, "GET", "/api/recipes", ""); got.Body.String() != "[]\n" {
		t.Fatalf("open list = %q", got.Body)
	}
	l := decode[[]map[string]any](t, apiDo(t, h, "GET", "/api/recipes?all=1", ""))
	if len(l) != 1 || l[0]["batch_finished"] != true {
		t.Fatalf("all = %v", l)
	}
	// A new recipe on the finished batch.
	wantCode(t, invDo(t, h, "POST", "/api/drinks", `{"name":"Lungo"}`), 200, "")
	wantCode(t, invDo(t, h, "POST", "/api/recipes", `{"batch_id":1,"drink_id":2,`+ok+`}`), 409, "the batch is finished")
}

func TestAPIRecipeTrimsDoseAndNote(t *testing.T) {
	t.Parallel()
	h := recipeHandler(t)
	r := decode[map[string]any](t, invDo(t, h, "POST", "/api/recipes", `{"batch_id":1,"drink_id":1,"version":{"temperature_c":92,"grind":"2","target_out_g":40,"profile_id":1,"dose":"  Dbl Espresso ","note":" a bit sour  "}}`))
	if cur, _ := r["current"].(map[string]any); cur["dose"] != "Dbl Espresso" || cur["note"] != "a bit sour" {
		t.Fatalf("untrimmed version = %v", r)
	}
	v := decode[map[string]any](t, invDo(t, h, "POST", "/api/recipes/1/versions", `{"temperature_c":92,"grind":"2","target_out_g":40,"profile_id":1,"dose":" X ","note":" y "}`))
	if v["dose"] != "X" || v["note"] != "y" {
		t.Fatalf("untrimmed version = %v", v)
	}
}

func TestAPIRecipeProfileChecks(t *testing.T) {
	t.Parallel()
	h, st := recipeEnv(t)
	arch := profileNow
	if err := st.SetProfileArchived(3, &arch); err != nil {
		t.Fatal(err)
	}
	const rest = `"temperature_c":92,"grind":"2","target_out_g":40`
	first := func(profile string) string {
		return `{"batch_id":1,"drink_id":1,"version":{` + rest + profile + `}}`
	}
	next := func(profile string) string { return `{` + rest + profile + `}` }
	// The first version of a new recipe.
	wantCode(t, invDo(t, h, "POST", "/api/recipes", first("")), 400, "profile_id: required")
	wantCode(t, invDo(t, h, "POST", "/api/recipes", first(`,"profile_id":0`)), 400, "profile_id: required")
	wantCode(t, invDo(t, h, "POST", "/api/recipes", first(`,"profile_id":9`)), 404, "profile_id")
	wantCode(t, invDo(t, h, "POST", "/api/recipes", first(`,"profile_id":3`)), 409, "profile_id: profile #3 is archived")
	wantCode(t, invDo(t, h, "POST", "/api/recipes", first(`,"profile_id":2`)), 200, "")
	// A later version.
	wantCode(t, invDo(t, h, "POST", "/api/recipes/1/versions", next("")), 400, "profile_id: required")
	wantCode(t, invDo(t, h, "POST", "/api/recipes/1/versions", next(`,"profile_id":9`)), 404, "profile_id")
	wantCode(t, invDo(t, h, "POST", "/api/recipes/1/versions", next(`,"profile_id":3`)), 409, "profile_id: profile #3 is archived")
	wantCode(t, invDo(t, h, "POST", "/api/recipes/1/versions", next(`,"profile_id":1`)), 200, "")
	// An unknown recipe is named before the archived profile.
	wantCode(t, invDo(t, h, "POST", "/api/recipes/9/versions", next(`,"profile_id":3`)), 404, "no such recipe")
}

func TestAPIRecipeOldVersionWithoutProfile(t *testing.T) {
	t.Parallel()
	h, st := recipeEnv(t)
	if _, err := st.AddRecipe(t.Context(), 1, 1, store.RecipeVersion{TemperatureC: 92, Grind: "2", TargetOutG: 40}, profileNow); err != nil {
		t.Fatal(err)
	}
	one := decode[map[string]any](t, apiDo(t, h, "GET", "/api/recipes/1", ""))
	list := decode[[]map[string]any](t, apiDo(t, h, "GET", "/api/recipes", ""))
	for _, r := range []map[string]any{one, list[0]} {
		cur, _ := r["current"].(map[string]any)
		if id, has := cur["profile_id"]; !has || id != nil || cur["profile_name"] != "" || cur["profile_label"] != "" {
			t.Fatalf("current = %v", cur)
		}
	}
}

// The recipes say which is the default and which the next.
func TestAPIRecipeMarks(t *testing.T) {
	t.Parallel()
	e := newBrewEnv(t)
	marks := func(r map[string]any) [3]any { return [3]any{r["default"], r["next"], r["next_until"]} }
	l := decode[[]map[string]any](t, apiDo(t, e.h, "GET", "/api/recipes", ""))
	for _, r := range l {
		if m := marks(r); m != [3]any{false, false, nil} {
			t.Fatalf("recipe %v marks = %v", r["id"], m)
		}
	}
	wantCode(t, invDo(t, e.h, "PUT", "/api/choice/default", `{"recipe_id":1}`), 200, "")
	wantCode(t, invDo(t, e.h, "PUT", "/api/choice/next", `{"recipe_id":2}`), 200, "")
	l = decode[[]map[string]any](t, apiDo(t, e.h, "GET", "/api/recipes", ""))
	byID := map[any]map[string]any{l[0]["id"]: l[0], l[1]["id"]: l[1]}
	if m := marks(byID[float64(1)]); m != [3]any{true, false, nil} {
		t.Fatalf("recipe 1 marks = %v", m)
	}
	if m := marks(byID[float64(2)]); m != [3]any{false, true, "2026-12-07T09:30:00Z"} {
		t.Fatalf("recipe 2 marks = %v", m)
	}
	if m := marks(decode[map[string]any](t, apiDo(t, e.h, "GET", "/api/recipes/2", ""))); m != [3]any{false, true, "2026-12-07T09:30:00Z"} {
		t.Fatalf("GET recipe 2 marks = %v", m)
	}
	*e.now = brewEnvStart.Add(31 * time.Minute)
	if m := marks(decode[map[string]any](t, apiDo(t, e.h, "GET", "/api/recipes/2", ""))); m != [3]any{false, false, nil} {
		t.Fatalf("recipe 2 after the next ran out = %v", m)
	}
}

// A version whose profile sets its own PID 1 setpoint more than the
// tolerance away from the version's temperature is stored with a warning.
func TestAPIRecipeTemperatureWarning(t *testing.T) {
	t.Parallel()
	h, st := recipeEnv(t)
	own := shotAt(9)
	own.PID1C = f64(94)
	m := backup.Machine{Slots: [4]backup.Slot{{Label: "TEST D", Profile: own}, {Empty: true}, {Empty: true}, {Empty: true}}}
	if _, _, _, err := st.AddMachineRead(m, "3.2", "medewictl", time.Date(2026, 12, 7, 8, 30, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	rec := invDo(t, h, "POST", "/api/recipes", `{"batch_id":1,"drink_id":1,"version":{"temperature_c":92,"grind":"2","target_out_g":40,"profile_id":4}}`)
	wantCode(t, rec, 200, "")
	r := decode[map[string]any](t, rec)
	if ws, _ := r["warnings"].([]any); len(ws) != 1 || ws[0] != `temperature_c: 92.0 °C, but profile "TEST D" sets 94.0 °C` ||
		obj(r["current"])["profile_id"] != float64(4) {
		t.Fatalf("recipe = %v", r)
	}
	for _, c := range []struct {
		temp    string
		profile int
		want    string // "" for no warning
	}{
		{"94.5", 4, ""}, // exactly the tolerance away
		{"93.5", 4, ""},
		{"94.6", 4, `temperature_c: 94.6 °C, but profile "TEST D" sets 94.0 °C`},
		{"80", 1, ""}, // the profile has no own setpoint
	} {
		rec := invDo(t, h, "POST", "/api/recipes/1/versions",
			`{"temperature_c":`+c.temp+`,"grind":"2","target_out_g":40,"profile_id":`+itoa(int64(c.profile))+`}`)
		wantCode(t, rec, 200, "")
		v := decode[map[string]any](t, rec)
		ws, has := v["warnings"].([]any)
		if v["temperature_c"] == nil || (c.want == "" && has) || (c.want != "" && (len(ws) != 1 || ws[0] != c.want)) {
			t.Fatalf("%s °C, profile %d: version = %v", c.temp, c.profile, v)
		}
	}
}
