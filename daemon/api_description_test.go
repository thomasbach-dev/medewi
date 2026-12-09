package daemon

import (
	"strings"
	"testing"

	"github.com/thomasbach-dev/medewi/store"
)

func TestAPIRecipeDescription(t *testing.T) {
	t.Parallel()
	h := recipeHandler(t)
	wantCode(t, invDo(t, h, "POST", "/api/recipes", recipeBody), 200, "")

	rec := invDo(t, h, "PUT", "/api/recipes/1", `{"description":"  spicy, dark chocolate "}`)
	wantCode(t, rec, 200, "")
	if r := decode[map[string]any](t, rec); r["description"] != "spicy, dark chocolate" || r["id"] != float64(1) {
		t.Fatalf("put = %v", r)
	}
	if r := decode[map[string]any](t, apiDo(t, h, "GET", "/api/recipes/1", "")); r["description"] != "spicy, dark chocolate" {
		t.Errorf("get = %v", r)
	}
	if l := decode[[]map[string]any](t, apiDo(t, h, "GET", "/api/recipes", "")); len(l) != 1 || l[0]["description"] != "spicy, dark chocolate" {
		t.Errorf("list = %v", l)
	}

	wantCode(t, invDo(t, h, "PUT", "/api/recipes/1", `{"description":"`+strings.Repeat("x", 81)+`"}`), 400, "description")
	wantCode(t, invDo(t, h, "PUT", "/api/recipes/1", `{"description":"two\nlines"}`), 400, "description")
	wantCode(t, invDo(t, h, "PUT", "/api/recipes/1", `{}`), 400, "description")
	wantCode(t, invDo(t, h, "PUT", "/api/recipes/9", `{"description":"x"}`), 404, "")
	if r := decode[map[string]any](t, apiDo(t, h, "GET", "/api/recipes/1", "")); r["description"] != "spicy, dark chocolate" {
		t.Errorf("after refusals = %v", r)
	}

	wantCode(t, invDo(t, h, "PUT", "/api/recipes/1", `{"description":""}`), 200, "")
	if r := decode[map[string]any](t, apiDo(t, h, "GET", "/api/recipes/1", "")); r["description"] != "" {
		t.Errorf("cleared = %v", r)
	}
}

func TestExportRecipeDescription(t *testing.T) {
	t.Parallel()
	x := newExportFixture(t)
	b := x.batch(x.coffee(store.Coffee{Name: "medium roast A"}), true)
	described := x.recipe(b, "cappuccino", simple(), dec(1, 8, 0))
	x.recipe(b, "espresso", simple(), dec(1, 8, 0))
	if err := x.st.SetRecipeDescription(t.Context(), described, "spicy, dark chocolate"); err != nil {
		t.Fatal(err)
	}
	doc := x.export(exportFilter{})
	rs := doc.Coffees[0].Batches[0].Recipes
	if len(rs) != 2 || rs[0].Description != "spicy, dark chocolate" || rs[1].Description != "" {
		t.Fatalf("recipes = %+v", rs)
	}
	if doc.Format != "medewi-export/1" || !strings.Contains(doc.About, "description") {
		t.Errorf("format %q, about %q", doc.Format, doc.About)
	}
	if js := marshalled(t, rs[1]); !strings.Contains(js, `"drink":"espresso","description":""`) {
		t.Errorf("json = %s", js)
	}
}
