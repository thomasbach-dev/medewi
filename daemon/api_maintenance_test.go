package daemon

import (
	"strings"
	"testing"
	"time"
)

var maintNow = time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)

func TestAPIMaintenanceLifecycle(t *testing.T) {
	t.Parallel()
	h := batchHandler(t, maintNow)
	rec := apiDo(t, h, "GET", "/api/maintenance", "")
	wantCode(t, rec, 200, "")
	if rec.Body.String() != "[]\n" {
		t.Fatalf("empty list = %q", rec.Body)
	}

	// Without done_at the entry is done now; a zoned time is kept as the same instant.
	rec = invDo(t, h, "POST", "/api/maintenance", `{"kind":"descale","note":" citric acid "}`)
	wantCode(t, rec, 200, "")
	m := decode[map[string]any](t, rec)
	if m["id"] != float64(1) || m["kind"] != "descale" || m["note"] != "citric acid" ||
		m["done_at"] != "2026-12-14T10:00:00Z" || m["created_at"] != "2026-12-14T10:00:00Z" {
		t.Fatalf("entry = %v", m)
	}
	rec = invDo(t, h, "POST", "/api/maintenance", `{"kind":"water-filter","done_at":"2026-12-01T09:30:00+02:00"}`)
	wantCode(t, rec, 200, "")
	if m = decode[map[string]any](t, rec); m["done_at"] != "2026-12-01T07:30:00Z" || m["note"] != "" {
		t.Fatalf("entry = %v", m)
	}
	invDo(t, h, "POST", "/api/maintenance", `{"kind":"descale","done_at":"2026-11-01T08:00:00Z"}`)

	list := decode[[]map[string]any](t, apiDo(t, h, "GET", "/api/maintenance", ""))
	if len(list) != 3 || list[0]["id"] != float64(1) || list[1]["id"] != float64(2) || list[2]["id"] != float64(3) {
		t.Fatalf("list = %v", list)
	}
	list = decode[[]map[string]any](t, apiDo(t, h, "GET", "/api/maintenance?kind=descale&limit=1", ""))
	if len(list) != 1 || list[0]["id"] != float64(1) {
		t.Fatalf("filtered = %v", list)
	}
	list = decode[[]map[string]any](t, apiDo(t, h, "GET", "/api/maintenance?since=2026-11-15T00:00:00Z&until=2026-12-14T10:00:00Z", ""))
	if len(list) != 1 || list[0]["id"] != float64(2) {
		t.Fatalf("window = %v", list)
	}
	wantCode(t, apiDo(t, h, "GET", "/api/maintenance/2", ""), 200, `"water-filter"`)
	wantCode(t, apiDo(t, h, "GET", "/api/maintenance/9", ""), 404, "no such maintenance entry")

	// A correction replaces the whole record; created_at stays.
	rec = invDo(t, h, "PUT", "/api/maintenance/2", `{"kind":"shower-screen","done_at":"2026-12-02T10:00:00Z","note":"cleaned"}`)
	wantCode(t, rec, 200, "")
	m = decode[map[string]any](t, rec)
	if m["kind"] != "shower-screen" || m["done_at"] != "2026-12-02T10:00:00Z" || m["note"] != "cleaned" || m["created_at"] != "2026-12-14T10:00:00Z" {
		t.Fatalf("corrected = %v", m)
	}
	wantCode(t, invDo(t, h, "PUT", "/api/maintenance/9", `{"kind":"descale","done_at":"2026-12-02T10:00:00Z"}`), 404, "")

	rec = invDo(t, h, "DELETE", "/api/maintenance/2", "")
	wantCode(t, rec, 200, "")
	if m = decode[map[string]any](t, rec); m["id"] != float64(2) || m["kind"] != "shower-screen" {
		t.Fatalf("deleted = %v", m)
	}
	wantCode(t, invDo(t, h, "DELETE", "/api/maintenance/2", ""), 404, "")
	if list = decode[[]map[string]any](t, apiDo(t, h, "GET", "/api/maintenance", "")); len(list) != 2 {
		t.Fatalf("after delete = %v", list)
	}
}

func TestAPIMaintenanceRefuses(t *testing.T) {
	t.Parallel()
	h := batchHandler(t, maintNow)
	wantCode(t, invDo(t, h, "POST", "/api/maintenance", `{"kind":"backflush"}`), 400, "backflush-water, backflush-detergent")
	wantCode(t, invDo(t, h, "POST", "/api/maintenance", `{}`), 400, "kind")
	wantCode(t, invDo(t, h, "POST", "/api/maintenance", `{"kind":"descale","done_at":"yesterday"}`), 400, "done_at")
	wantCode(t, invDo(t, h, "POST", "/api/maintenance", `{"kind":"descale","note":"a\nb"}`), 400, "note")
	wantCode(t, invDo(t, h, "POST", "/api/maintenance", `{"kind":"descale","note":"`+strings.Repeat("a", 201)+`"}`), 400, "note")
	wantCode(t, invDo(t, h, "PUT", "/api/maintenance/1", `{"kind":"descale"}`), 400, "done_at")
	wantCode(t, invDo(t, h, "PUT", "/api/maintenance/x", `{}`), 400, "id")
	wantCode(t, apiDo(t, h, "GET", "/api/maintenance?kind=nope", ""), 400, "kind")
	wantCode(t, apiDo(t, h, "GET", "/api/maintenance?since=today", ""), 400, "since")
	wantCode(t, apiDo(t, h, "GET", "/api/maintenance?limit=0", ""), 400, "limit")
	// Nothing was stored, and an entry survives a refused correction.
	wantCode(t, invDo(t, h, "POST", "/api/maintenance", `{"kind":"descale"}`), 200, "")
	wantCode(t, invDo(t, h, "PUT", "/api/maintenance/1", `{"kind":"x","done_at":"2026-12-02T10:00:00Z"}`), 400, "kind")
	if list := decode[[]map[string]any](t, apiDo(t, h, "GET", "/api/maintenance", "")); len(list) != 1 || list[0]["kind"] != "descale" {
		t.Fatalf("list = %v", list)
	}
}

func TestAPIMaintenanceLast(t *testing.T) {
	t.Parallel()
	h := batchHandler(t, maintNow)
	kinds := []string{"backflush-water", "backflush-detergent", "descale", "group-gasket", "shower-screen", "water-filter"}
	check := func(want map[string]float64) {
		t.Helper()
		got := decode[[]map[string]any](t, apiDo(t, h, "GET", "/api/maintenance/last", ""))
		if len(got) != 6 {
			t.Fatalf("last = %v", got)
		}
		for i, g := range got {
			id, has := want[kinds[i]]
			if g["kind"] != kinds[i] || (has && obj(g["last"])["id"] != id) || (!has && g["last"] != nil) {
				t.Errorf("last[%d] = %v, want id %v (%v)", i, g, id, has)
			}
		}
	}
	check(nil)
	invDo(t, h, "POST", "/api/maintenance", `{"kind":"descale","done_at":"2026-11-01T08:00:00Z"}`)
	check(map[string]float64{"descale": 1})
	invDo(t, h, "POST", "/api/maintenance", `{"kind":"descale","done_at":"2026-12-01T08:00:00Z"}`)
	invDo(t, h, "POST", "/api/maintenance", `{"kind":"descale","done_at":"2026-11-20T08:00:00Z"}`)
	invDo(t, h, "POST", "/api/maintenance", `{"kind":"water-filter","done_at":"2026-10-01T08:00:00Z"}`)
	check(map[string]float64{"descale": 2, "water-filter": 4})
}
