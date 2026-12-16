package daemon

import (
	"context"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/brew"
	"github.com/thomasbach-dev/medewi/store"
)

func TestAPIOverviewEmpty(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	d := New(daemonConfig("127.0.0.1:1", st))
	h := NewHandler(d, nil)
	m := decode[map[string]any](t, apiDo(t, h, "GET", "/api/overview", ""))
	c, _ := m["counts"].(map[string]any)
	if c["shots"] != float64(0) || c["coffees"] != float64(0) || c["open_batches"] != float64(0) {
		t.Errorf("counts = %v", c)
	}
	if v, ok := m["default_recipe"]; !ok || v != nil {
		t.Errorf("default_recipe = %v (present %v), want null", v, ok)
	}
	if v, ok := m["last_shot"]; !ok || v != nil {
		t.Errorf("last_shot = %v (present %v), want null", v, ok)
	}
	if m["attention"] != float64(0) {
		t.Errorf("attention = %v", m["attention"])
	}
}

func TestAPIOverview(t *testing.T) {
	t.Parallel()
	e := newBrewEnv(t)
	wantCode(t, invDo(t, e.h, "POST", "/api/coffees", `{"name":"other"}`), 200, "")
	wantCode(t, invDo(t, e.h, "POST", "/api/batches", `{"coffee_id":2,"opened_on":"2026-12-02"}`), 200, "")
	wantCode(t, apiDo(t, e.h, "POST", "/api/batches/2/finish", ""), 200, "")
	wantCode(t, invDo(t, e.h, "PUT", "/api/choice/default", `{"recipe_id":2}`), 200, "")

	e.brew(t, brewEnvStart, brew.Shot, store.Reported{})
	last := brewEnvStart.Add(10 * time.Minute)
	e.brew(t, last, brew.Shot, store.Reported{})
	e.brew(t, last.Add(time.Hour), brew.Flush, store.Reported{}) // not a shot
	if _, err := e.st.BeginBrew(context.Background(), last.Add(2*time.Hour), store.Reported{}); err != nil {
		t.Fatal(err) // open: not a shot
	}

	m := decode[map[string]any](t, apiDo(t, e.h, "GET", "/api/overview", ""))
	c, _ := m["counts"].(map[string]any)
	if c["shots"] != float64(2) || c["coffees"] != float64(2) || c["open_batches"] != float64(1) {
		t.Errorf("counts = %v", c)
	}
	if m["last_shot"] != last.Format(time.RFC3339Nano) {
		t.Errorf("last_shot = %v, want %v", m["last_shot"], last)
	}
	r, _ := m["default_recipe"].(map[string]any)
	if r["id"] != float64(2) || r["coffee_name"] != "medium roast A" || r["drink_name"] != "Lungo" {
		t.Errorf("default_recipe = %v", r)
	}
}
