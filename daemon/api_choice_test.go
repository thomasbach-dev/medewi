package daemon

import (
	"testing"
	"time"
)

func TestAPIChoice(t *testing.T) {
	t.Parallel()
	e := newBrewEnv(t)
	c := decode[map[string]any](t, apiDo(t, e.h, "GET", "/api/choice", ""))
	if c["default_recipe_id"] != nil || c["next_recipe_id"] != nil || c["next_until"] != nil || len(c) != 3 {
		t.Fatalf("empty choice = %v", c)
	}
	rec := invDo(t, e.h, "PUT", "/api/choice/default", `{"recipe_id":1}`)
	wantCode(t, rec, 200, "")
	if c = decode[map[string]any](t, rec); c["default_recipe_id"] != float64(1) || c["next_recipe_id"] != nil {
		t.Fatalf("default = %v", c)
	}
	*e.now = brewEnvStart.Add(5 * time.Minute)
	rec = invDo(t, e.h, "PUT", "/api/choice/next", `{"recipe_id":2}`)
	wantCode(t, rec, 200, "")
	c = decode[map[string]any](t, rec)
	if c["default_recipe_id"] != float64(1) || c["next_recipe_id"] != float64(2) || c["next_until"] != "2026-12-07T09:35:00Z" {
		t.Fatalf("next = %v", c)
	}
	*e.now = brewEnvStart.Add(35 * time.Minute)
	if c = decode[map[string]any](t, apiDo(t, e.h, "GET", "/api/choice", "")); c["next_recipe_id"] != float64(2) {
		t.Fatalf("next at its end = %v", c)
	}
	*e.now = brewEnvStart.Add(35*time.Minute + time.Second)
	if c = decode[map[string]any](t, apiDo(t, e.h, "GET", "/api/choice", "")); c["next_recipe_id"] != nil || c["next_until"] != nil ||
		c["default_recipe_id"] != float64(1) {
		t.Fatalf("next ran out = %v", c)
	}

	wantCode(t, invDo(t, e.h, "PUT", "/api/choice/next", `{"recipe_id":2}`), 200, "")
	rec = invDo(t, e.h, "PUT", "/api/choice/next", `{"recipe_id":null}`)
	wantCode(t, rec, 200, "")
	if c = decode[map[string]any](t, rec); c["next_recipe_id"] != nil || c["next_until"] != nil {
		t.Fatalf("next cleared = %v", c)
	}
	rec = invDo(t, e.h, "PUT", "/api/choice/default", `{"recipe_id":null}`)
	wantCode(t, rec, 200, "")
	if c = decode[map[string]any](t, rec); c["default_recipe_id"] != nil {
		t.Fatalf("default cleared = %v", c)
	}
}

func TestAPIChoiceChecks(t *testing.T) {
	t.Parallel()
	e := newBrewEnv(t)
	for _, which := range []string{"default", "next"} {
		path := "/api/choice/" + which
		wantCode(t, invDo(t, e.h, "PUT", path, `{}`), 400, "recipe_id")
		wantCode(t, invDo(t, e.h, "PUT", path, `{"recipe_id":0}`), 400, "recipe_id")
		wantCode(t, invDo(t, e.h, "PUT", path, `{"recipe_id":9}`), 404, "recipe_id")
	}
	wantCode(t, apiDo(t, e.h, "POST", "/api/batches/1/finish", ""), 200, "")
	for _, which := range []string{"default", "next"} {
		wantCode(t, invDo(t, e.h, "PUT", "/api/choice/"+which, `{"recipe_id":1}`), 409, "recipe_id: the batch of recipe #1 is finished")
	}
}
