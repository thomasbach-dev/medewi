package daemon

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// invDo sends a request with a JSON content type, whatever the method.
func invDo(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	return apiDoHeaders(t, h, method, path, body, map[string]string{"Content-Type": "application/json"})
}

// inventoryHandler is a handler on a daemon that has a store and no machine.
func inventoryHandler(t *testing.T) http.Handler {
	t.Helper()
	return NewHandler(New(daemonConfig("127.0.0.1:1", openStore(t))), nil)
}

func wantCode(t *testing.T, rec *httptest.ResponseRecorder, code int, errPart string) {
	t.Helper()
	if rec.Code != code {
		t.Fatalf("code = %d, want %d; body %s", rec.Code, code, rec.Body)
	}
	if errPart != "" && !strings.Contains(rec.Body.String(), errPart) {
		t.Fatalf("body %s lacks %q", rec.Body, errPart)
	}
}

func TestAPIRoasters(t *testing.T) {
	t.Parallel()
	h := inventoryHandler(t)
	rec := apiDo(t, h, "GET", "/api/roasters", "")
	wantCode(t, rec, 200, "")
	if rec.Body.String() != "[]\n" {
		t.Fatalf("empty list = %q", rec.Body)
	}
	rec = invDo(t, h, "POST", "/api/roasters", `{"name":" Roaster One ","location":"Sampletown","website":"https://roaster.example"}`)
	wantCode(t, rec, 200, "")
	r := decode[map[string]any](t, rec)
	if r["id"] != float64(1) || r["name"] != "Roaster One" || r["location"] != "Sampletown" {
		t.Fatalf("record = %v", r)
	}
	rec = invDo(t, h, "POST", "/api/roasters", `{"name":"roaster one"}`)
	wantCode(t, rec, 409, "Roaster One")
	wantCode(t, invDo(t, h, "POST", "/api/roasters", `{"name":""}`), 400, "name")
	wantCode(t, invDo(t, h, "POST", "/api/roasters", `{"name":"x","notes":"a\nb"}`), 400, "notes")
	wantCode(t, invDo(t, h, "POST", "/api/roasters", `{"name":"x","website":"`+strings.Repeat("a", 201)+`"}`), 400, "website")
	rec = invDo(t, h, "PUT", "/api/roasters/1", `{"name":"Roaster Uno"}`)
	wantCode(t, rec, 200, "")
	r = decode[map[string]any](t, rec)
	if r["name"] != "Roaster Uno" || r["location"] != "" {
		t.Fatalf("after PUT = %v", r)
	}
	wantCode(t, invDo(t, h, "PUT", "/api/roasters/9", `{"name":"x"}`), 404, "")
	wantCode(t, invDo(t, h, "PUT", "/api/roasters/x", `{"name":"x"}`), 400, "")
	wantCode(t, invDo(t, h, "PUT", "/api/roasters/0", `{"name":"x"}`), 400, "")
	rec = apiDoHeaders(t, h, "POST", "/api/roasters", `{"name":"x"}`, map[string]string{"Content-Type": "text/plain"})
	wantCode(t, rec, 415, "")
	list := decode[[]map[string]any](t, apiDo(t, h, "GET", "/api/roasters", ""))
	if len(list) != 1 || list[0]["name"] != "Roaster Uno" {
		t.Fatalf("list = %v", list)
	}
}

func TestAPICoffees(t *testing.T) {
	t.Parallel()
	h := inventoryHandler(t)
	wantCode(t, invDo(t, h, "POST", "/api/roasters", `{"name":"Roaster One"}`), 200, "")
	rec := invDo(t, h, "POST", "/api/coffees", `{"name":"medium roast A","roaster_id":1,"roasted_on":"2026-11-03","first_frozen_on":"2026-11-24"}`)
	wantCode(t, rec, 200, "")
	c := decode[map[string]any](t, rec)
	if c["roaster_name"] != "Roaster One" || c["age_at_freezing_days"] != float64(21) || c["id"] != float64(1) {
		t.Fatalf("coffee = %v", c)
	}
	wantCode(t, invDo(t, h, "POST", "/api/coffees", `{"name":"b","roasted_on":"2026-02-30"}`), 400, "roasted_on")
	wantCode(t, invDo(t, h, "POST", "/api/coffees", `{"name":"b","first_frozen_on":"nope"}`), 400, "first_frozen_on")
	wantCode(t, invDo(t, h, "POST", "/api/coffees", `{"name":"b","roasted_on":"2026-11-24","first_frozen_on":"2026-11-03"}`), 400, "first_frozen_on is before roasted_on")
	wantCode(t, invDo(t, h, "POST", "/api/coffees", `{"name":"b","roaster_id":9}`), 404, "roaster_id")
	wantCode(t, invDo(t, h, "POST", "/api/coffees", `{"name":"MEDIUM roast a","roaster_id":1}`), 409, "medium roast A")
	wantCode(t, invDo(t, h, "POST", "/api/coffees", `{"name":"future","roasted_on":"2030-01-01"}`), 200, "")
	rec = invDo(t, h, "PUT", "/api/coffees/1", `{"name":"medium roast A","roaster_id":null,"roasted_on":"2026-11-03","first_frozen_on":"2026-11-24"}`)
	wantCode(t, rec, 200, "")
	c = decode[map[string]any](t, rec)
	if c["roaster_name"] != "" || c["roaster_id"] != nil || c["age_at_freezing_days"] != float64(21) {
		t.Fatalf("after PUT = %v", c)
	}
	rec = invDo(t, h, "PUT", "/api/coffees/1", `{"name":"medium roast A"}`)
	c = decode[map[string]any](t, rec)
	if c["roasted_on"] != nil || c["age_at_freezing_days"] != nil {
		t.Fatalf("PUT without dates = %v", c)
	}
	wantCode(t, invDo(t, h, "PUT", "/api/coffees/9", `{"name":"x"}`), 404, "")
	list := decode[[]map[string]any](t, apiDo(t, h, "GET", "/api/coffees", ""))
	if len(list) != 2 {
		t.Fatalf("list = %v", list)
	}
}

func TestAPIDrinks(t *testing.T) {
	t.Parallel()
	h := inventoryHandler(t)
	wantCode(t, invDo(t, h, "POST", "/api/drinks", `{"name":"espresso"}`), 200, "")
	wantCode(t, invDo(t, h, "POST", "/api/drinks", `{"name":"Espresso "}`), 409, "espresso")
	rec := invDo(t, h, "PUT", "/api/drinks/1", `{"name":"ristretto"}`)
	wantCode(t, rec, 200, "")
	if d := decode[map[string]any](t, rec); d["name"] != "ristretto" || d["id"] != float64(1) {
		t.Fatalf("drink = %v", d)
	}
	wantCode(t, invDo(t, h, "PUT", "/api/drinks/5", `{"name":"x"}`), 404, "")
	list := decode[[]map[string]any](t, apiDo(t, h, "GET", "/api/drinks", ""))
	if len(list) != 1 || list[0]["name"] != "ristretto" {
		t.Fatalf("list = %v", list)
	}
}
