package daemon

import (
	"net/http"
	"testing"
	"time"
)

// recipeHandler is batchHandler with a drink and a portioned batch.
func recipeHandler(t *testing.T) http.Handler {
	t.Helper()
	h := batchHandler(t, time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC))
	wantCode(t, invDo(t, h, "POST", "/api/drinks", `{"name":"Espresso"}`), 200, "")
	wantCode(t, invDo(t, h, "POST", "/api/batches", `{"coffee_id":1,"opened_on":"2026-12-01"}`), 200, "")
	return h
}

func portionFirst(t *testing.T, h http.Handler) {
	t.Helper()
	wantCode(t, invDo(t, h, "POST", "/api/batches/1/portion", `{"grams_in":18,"doses":16,"frozen_on":"2026-12-02"}`), 200, "")
}

const recipeBody = `{"batch_id":1,"drink_id":1,"version":{"temperature_c":92,"grind":"2.4","target_out_g":45,"dose":"Dbl Espresso","dose_volume_ml":62}}`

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
		cur["dose_volume_ml"] != float64(62) || cur["dose"] != "Dbl Espresso" {
		t.Fatalf("recipe = %v", r)
	}
	wantCode(t, invDo(t, h, "POST", "/api/recipes", recipeBody), 409, "recipe 1")

	rec = invDo(t, h, "POST", "/api/recipes/1/versions", `{"temperature_c":93,"grind":"2.2","target_out_g":45,"note":"a bit sour"}`)
	wantCode(t, rec, 200, "")
	if v := decode[map[string]any](t, rec); v["seq"] != float64(2) || v["note"] != "a bit sour" || v["dose_volume_ml"] != nil {
		t.Fatalf("version = %v", v)
	}
	r = decode[map[string]any](t, apiDo(t, h, "GET", "/api/recipes/1", ""))
	vs, _ := r["versions"].([]any)
	if cur, _ = r["current"].(map[string]any); cur["seq"] != float64(2) || len(vs) != 2 ||
		vs[0].(map[string]any)["seq"] != float64(2) || vs[1].(map[string]any)["grind"] != "2.4" {
		t.Fatalf("recipe = %v", r)
	}
	l := decode[[]map[string]any](t, apiDo(t, h, "GET", "/api/recipes", ""))
	if _, has := l[0]["versions"]; len(l) != 1 || has {
		t.Fatalf("list = %v", l)
	}
	wantCode(t, apiDo(t, h, "GET", "/api/recipes/9", ""), 404, "")
	wantCode(t, invDo(t, h, "POST", "/api/recipes/9/versions", `{"temperature_c":93,"grind":"2.2","target_out_g":45}`), 404, "")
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
		{`{"batch_id":1,"drink_id":1,"version":{"grind":"2","target_out_g":40}}`, "temperature_c"},
		{`{"batch_id":1,"drink_id":1,"version":{"temperature_c":92,"grind":"2"}}`, "target_out_g"},
		{`{"batch_id":1,"drink_id":1}`, "version"},
		{`{"drink_id":1,"version":{"temperature_c":92,"grind":"2","target_out_g":40}}`, "batch_id"},
	} {
		wantCode(t, invDo(t, h, "POST", "/api/recipes", c.body), 400, c.field)
	}
	ok := `"version":{"temperature_c":92,"grind":"2","target_out_g":40}`
	wantCode(t, invDo(t, h, "POST", "/api/recipes", `{"batch_id":9,"drink_id":1,`+ok+`}`), 404, "batch_id")
	wantCode(t, invDo(t, h, "POST", "/api/recipes", `{"batch_id":1,"drink_id":9,`+ok+`}`), 404, "drink_id")

	// A batch without grams in: no ratio.
	r := decode[map[string]any](t, invDo(t, h, "POST", "/api/recipes", `{"batch_id":1,"drink_id":1,`+ok+`}`))
	if v, has := r["ratio"]; !has || v != nil || r["grams_in"] != nil {
		t.Fatalf("recipe = %v", r)
	}
	wantCode(t, invDo(t, h, "POST", "/api/recipes/1/versions", `{"temperature_c":92,"grind":"2","target_out_g":0}`), 400, "target_out_g")

	wantCode(t, apiDo(t, h, "POST", "/api/batches/1/finish", ""), 200, "")
	wantCode(t, invDo(t, h, "POST", "/api/recipes/1/versions", `{"temperature_c":92,"grind":"2","target_out_g":40}`), 409, "finished")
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
	r := decode[map[string]any](t, invDo(t, h, "POST", "/api/recipes", `{"batch_id":1,"drink_id":1,"version":{"temperature_c":92,"grind":"2","target_out_g":40,"dose":"  Dbl Espresso ","note":" a bit sour  "}}`))
	if cur, _ := r["current"].(map[string]any); cur["dose"] != "Dbl Espresso" || cur["note"] != "a bit sour" {
		t.Fatalf("untrimmed version = %v", r)
	}
	v := decode[map[string]any](t, invDo(t, h, "POST", "/api/recipes/1/versions", `{"temperature_c":92,"grind":"2","target_out_g":40,"dose":" X ","note":" y "}`))
	if v["dose"] != "X" || v["note"] != "y" {
		t.Fatalf("untrimmed version = %v", v)
	}
}
