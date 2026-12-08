package daemon

import (
	"strings"
	"testing"
)

func TestAPIExport(t *testing.T) {
	t.Parallel()
	e := newBrewEnv(t)
	rec := invDo(t, e.h, "GET", "/api/export?batch=1&curve=1&since=2026-12-01T00:00:00Z", "")
	wantCode(t, rec, 200, "")
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q", ct)
	}
	doc := decode[map[string]any](t, rec)
	f := obj(doc["filter"])
	if doc["format"] != "medewi-export/1" || doc["exported_at"] != "2026-12-07T09:00:00Z" ||
		f["batch_id"] != float64(1) || f["coffee_id"] != nil || f["curves"] != true || f["since"] != "2026-12-01T00:00:00Z" {
		t.Errorf("document head = %v", doc)
	}
	coffees, _ := doc["coffees"].([]any)
	if len(coffees) != 1 || obj(coffees[0])["name"] != "medium roast A" {
		t.Errorf("coffees = %v", doc["coffees"])
	}

	plain := decode[map[string]any](t, invDo(t, e.h, "GET", "/api/export", ""))
	if obj(plain["filter"])["curves"] != false || len(plain["profiles"].([]any)) != 2 {
		t.Errorf("no filter = %v", plain)
	}
}

func TestAPIExportRefusals(t *testing.T) {
	t.Parallel()
	e := newBrewEnv(t)
	for _, c := range []struct {
		query string
		code  int
		part  string
	}{
		{"coffee=1&batch=1", 400, "batch: "},
		{"batch=1&recipe=1", 400, "recipe: "},
		{"recipe=x", 400, "recipe: "},
		{"coffee=0", 400, "coffee: "},
		{"recipe=99", 404, "recipe: no such recipe"},
		{"batch=99", 404, "batch: no such batch"},
		{"coffee=99", 404, "coffee: no such coffee"},
		{"since=2026-12-02T00:00:00Z&until=2026-12-01T00:00:00Z", 400, "since: "},
		{"since=yesterday", 400, "since: "},
		{"curve=maybe", 400, "curve: "},
	} {
		wantCode(t, invDo(t, e.h, "GET", "/api/export?"+c.query, ""), c.code, c.part)
	}
	for _, ok := range []string{"curve=0", "curve=false", "curve=true", "since=2026-12-01T00:00:00Z&until=2026-12-01T00:00:00Z"} {
		wantCode(t, invDo(t, e.h, "GET", "/api/export?"+ok, ""), 200, "")
	}
}
