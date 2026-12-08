package daemon

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/brew"
	"github.com/thomasbach-dev/medewi/store"
)

// Finishing a batch says whether it cleared the default and the next; a
// batch's doses left count its linked shots.
func TestAPIBatchFinishCleared(t *testing.T) {
	t.Parallel()
	e := newBrewEnv(t)
	wantCode(t, invDo(t, e.h, "POST", "/api/batches/1/portion", `{"grams_in":18,"doses":16,"frozen_on":"2026-12-02"}`), 200, "")
	wantCode(t, invDo(t, e.h, "PUT", "/api/choice/default", `{"recipe_id":1}`), 200, "")
	e.brew(t, brewEnvStart.Add(10*time.Minute), brew.Shot, store.Reported{})
	if b := decode[[]map[string]any](t, apiDo(t, e.h, "GET", "/api/batches", ""))[0]; b["doses_left"] != float64(15) {
		t.Fatalf("batch = %v", b)
	}
	wantCode(t, invDo(t, e.h, "PUT", "/api/choice/next", `{"recipe_id":2}`), 200, "")
	rec := apiDo(t, e.h, "POST", "/api/batches/1/finish", "")
	wantCode(t, rec, 200, "")
	b := decode[map[string]any](t, rec)
	if c := obj(b["cleared"]); c["default"] != true || c["next"] != true || len(c) != 2 || b["finished_at"] == nil || b["id"] != float64(1) {
		t.Fatalf("finished = %v", b)
	}
	rec = apiDo(t, e.h, "POST", "/api/batches/1/finish", "")
	wantCode(t, rec, 200, "")
	if c := obj(decode[map[string]any](t, rec)["cleared"]); c["default"] != false || c["next"] != false {
		t.Fatalf("finished again = %v", c)
	}
}

// batchHandler is inventoryHandler with a fixed clock and one coffee.
func batchHandler(t *testing.T, now time.Time) http.Handler {
	t.Helper()
	d := New(daemonConfig("127.0.0.1:1", openStore(t)))
	d.tn.now = func() time.Time { return now }
	h := NewHandler(d, nil)
	wantCode(t, invDo(t, h, "POST", "/api/coffees", `{"name":"medium roast A"}`), 200, "")
	return h
}

func TestAPIBatchLifecycle(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 24, 9, 30, 0, 0, time.UTC)
	h := batchHandler(t, now)
	rec := invDo(t, h, "POST", "/api/batches", `{"coffee_id":1,"opened_on":"2026-11-20"}`)
	wantCode(t, rec, 200, "")
	b := decode[map[string]any](t, rec)
	if b["id"] != float64(1) || b["coffee_name"] != "medium roast A" || b["doses_left"] != nil ||
		b["grams_in"] != nil || b["finished_at"] != nil || b["opened_on"] != "2026-11-20" {
		t.Fatalf("batch = %v", b)
	}
	rec = invDo(t, h, "POST", "/api/batches/1/portion", `{"grams_in":18,"basket":" 18 g VST ","doses":16,"frozen_on":"2026-11-24"}`)
	wantCode(t, rec, 200, "")
	b = decode[map[string]any](t, rec)
	at, err := time.Parse(time.RFC3339Nano, b["portioned_at"].(string))
	if err != nil || !at.Equal(now) || b["doses_left"] != float64(16) || b["basket"] != "18 g VST" ||
		b["doses_frozen"] != float64(16) || b["frozen_on"] != "2026-11-24" || b["grams_in"] != float64(18) {
		t.Fatalf("portioned = %v (%v)", b, err)
	}
	cs := decode[[]map[string]any](t, apiDo(t, h, "GET", "/api/coffees", ""))
	if cs[0]["first_frozen_on"] != "2026-11-24" {
		t.Fatalf("coffee = %v", cs[0])
	}
	wantCode(t, invDo(t, h, "POST", "/api/batches/1/portion", `{"grams_in":18,"doses":16,"frozen_on":"2026-11-24"}`), 409, "already portioned")

	rec = invDo(t, h, "PUT", "/api/batches/1", `{"opened_on":"2026-11-20","grams_in":18,"basket":"18 g VST","correction":-2,"doses_frozen":16,"frozen_on":"2026-11-24"}`)
	wantCode(t, rec, 200, "")
	if b = decode[map[string]any](t, rec); b["doses_left"] != float64(14) || b["correction"] != float64(-2) {
		t.Fatalf("after PUT = %v", b)
	}
	wantCode(t, invDo(t, h, "PUT", "/api/batches/1", `{"opened_on":"2026-11-20","correction":0}`), 409, "a portioned batch needs grams_in, doses_frozen and frozen_on")

	rec = apiDo(t, h, "POST", "/api/batches/1/finish", "")
	wantCode(t, rec, 200, "")
	b = decode[map[string]any](t, rec)
	if fin, _ := b["finished_at"].(string); fin == "" {
		t.Fatalf("finished = %v", b)
	}
	wantCode(t, invDo(t, h, "PUT", "/api/batches/1", `{"opened_on":"2026-11-20","grams_in":18,"correction":0,"doses_frozen":16,"frozen_on":"2026-11-24"}`), 200, "")
	if got := apiDo(t, h, "GET", "/api/batches", ""); got.Body.String() != "[]\n" {
		t.Fatalf("open list = %q", got.Body)
	}
	if l := decode[[]map[string]any](t, apiDo(t, h, "GET", "/api/batches?all=1", "")); len(l) != 1 {
		t.Fatalf("all = %v", l)
	}
	rec = apiDo(t, h, "POST", "/api/batches/1/reopen", "")
	wantCode(t, rec, 200, "")
	if l := decode[[]map[string]any](t, apiDo(t, h, "GET", "/api/batches", "")); len(l) != 1 || l[0]["finished_at"] != nil {
		t.Fatalf("after reopen = %v", l)
	}
}

func TestAPIBatchChecks(t *testing.T) {
	t.Parallel()
	h := batchHandler(t, time.Date(2026, 11, 24, 9, 30, 0, 0, time.UTC))
	wantCode(t, invDo(t, h, "POST", "/api/batches", `{"coffee_id":9,"opened_on":"2026-11-20"}`), 404, "coffee_id")
	wantCode(t, invDo(t, h, "POST", "/api/batches", `{"coffee_id":1}`), 400, "opened_on")
	wantCode(t, invDo(t, h, "POST", "/api/batches", `{"coffee_id":1,"opened_on":"2026-13-01"}`), 400, "opened_on")
	wantCode(t, invDo(t, h, "POST", "/api/batches", `{"opened_on":"2026-11-20"}`), 400, "coffee_id")
	wantCode(t, invDo(t, h, "POST", "/api/batches", `{"coffee_id":1,"opened_on":"2026-11-20"}`), 200, "")
	p := func(body string) *httptest.ResponseRecorder {
		return invDo(t, h, "POST", "/api/batches/1/portion", body)
	}
	wantCode(t, p(`{"grams_in":0,"doses":16,"frozen_on":"2026-11-24"}`), 400, "grams_in")
	wantCode(t, p(`{"grams_in":41,"doses":16,"frozen_on":"2026-11-24"}`), 400, "grams_in")
	wantCode(t, p(`{"grams_in":18,"doses":0,"frozen_on":"2026-11-24"}`), 400, "doses")
	wantCode(t, p(`{"grams_in":18,"doses":501,"frozen_on":"2026-11-24"}`), 400, "doses")
	wantCode(t, p(`{"grams_in":18,"doses":16}`), 400, "frozen_on")
	wantCode(t, p(`{"grams_in":18,"doses":16,"frozen_on":"2026-11-24","basket":"a\nb"}`), 400, "basket")
	wantCode(t, invDo(t, h, "PUT", "/api/batches/1", `{"opened_on":"2026-11-20","correction":501}`), 400, "correction")
	wantCode(t, invDo(t, h, "PUT", "/api/batches/1", `{"opened_on":"2026-11-20","grams_in":41}`), 400, "grams_in")
	wantCode(t, invDo(t, h, "PUT", "/api/batches/1", `{"opened_on":"2026-11-20","doses_frozen":0}`), 400, "doses_frozen")
	wantCode(t, invDo(t, h, "PUT", "/api/batches/1", `{"opened_on":"2026-11-20","doses_frozen":5}`), 409, "portion the batch first")
	wantCode(t, invDo(t, h, "PUT", "/api/batches/1", `{"opened_on":"2026-11-20","frozen_on":"2026-11-24"}`), 409, "portion the batch first")
	wantCode(t, invDo(t, h, "PUT", "/api/batches/9", `{"opened_on":"2026-11-20"}`), 404, "")
	wantCode(t, invDo(t, h, "POST", "/api/batches/9/portion", `{"grams_in":18,"doses":16,"frozen_on":"2026-11-24"}`), 404, "")
	wantCode(t, apiDo(t, h, "POST", "/api/batches/9/finish", ""), 404, "")
	wantCode(t, apiDo(t, h, "POST", "/api/batches/9/reopen", ""), 404, "")
	// a finished, unportioned batch cannot be portioned
	wantCode(t, apiDo(t, h, "POST", "/api/batches/1/finish", ""), 200, "")
	wantCode(t, p(`{"grams_in":18,"doses":16,"frozen_on":"2026-11-24"}`), 409, "the batch is finished")
}

func TestAPIBatchCorrectionNeedsPortioning(t *testing.T) {
	t.Parallel()
	h := batchHandler(t, time.Date(2026, 11, 24, 9, 30, 0, 0, time.UTC))
	wantCode(t, invDo(t, h, "POST", "/api/batches", `{"coffee_id":1,"opened_on":"2026-11-20"}`), 200, "")
	wantCode(t, invDo(t, h, "PUT", "/api/batches/1", `{"opened_on":"2026-11-20","correction":-2}`), 409, "portion the batch first")
	wantCode(t, invDo(t, h, "PUT", "/api/batches/1", `{"opened_on":"2026-11-20","correction":0}`), 200, "")
}

func TestAPIPortionFrozenBeforeRoast(t *testing.T) {
	t.Parallel()
	h := batchHandler(t, time.Date(2026, 11, 24, 9, 30, 0, 0, time.UTC))
	wantCode(t, invDo(t, h, "PUT", "/api/coffees/1", `{"name":"medium roast A","roasted_on":"2026-11-10"}`), 200, "")
	wantCode(t, invDo(t, h, "POST", "/api/batches", `{"coffee_id":1,"opened_on":"2026-11-01"}`), 200, "")
	wantCode(t, invDo(t, h, "POST", "/api/batches/1/portion", `{"grams_in":18,"doses":16,"frozen_on":"2026-11-09"}`), 400, "frozen_on is before the coffee's roast date")
	wantCode(t, invDo(t, h, "POST", "/api/batches/1/portion", `{"grams_in":18,"doses":16,"frozen_on":"2026-11-10"}`), 200, "")
}
