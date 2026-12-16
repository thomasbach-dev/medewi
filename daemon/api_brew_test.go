package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/brew"
	"github.com/thomasbach-dev/medewi/store"
)

// brewEnv is a daemon without a machine, with the profiles 1 to 3 (see
// storeProfiles), one batch and two recipes of it: recipe 1 (Espresso,
// TEST A at 92 °C) and recipe 2 (Lungo, TEST B at 94 °C), made at 09:00.
type brewEnv struct {
	h   http.Handler
	d   *Daemon
	st  *store.Store
	now *time.Time // the daemon's clock; tests may move it
}

var brewEnvStart = time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)

func newBrewEnv(t *testing.T) *brewEnv {
	t.Helper()
	st := openStore(t)
	storeProfiles(t, st)
	e := &brewEnv{st: st, now: new(time.Time)}
	*e.now = brewEnvStart
	d := New(daemonConfig("127.0.0.1:1", st))
	d.tn.now = func() time.Time { return *e.now }
	e.d, e.h = d, NewHandler(d, nil)
	wantCode(t, invDo(t, e.h, "POST", "/api/coffees", `{"name":"medium roast A"}`), 200, "")
	wantCode(t, invDo(t, e.h, "POST", "/api/drinks", `{"name":"Espresso"}`), 200, "")
	wantCode(t, invDo(t, e.h, "POST", "/api/drinks", `{"name":"Lungo"}`), 200, "")
	wantCode(t, invDo(t, e.h, "POST", "/api/batches", `{"coffee_id":1,"opened_on":"2026-12-01"}`), 200, "")
	wantCode(t, invDo(t, e.h, "POST", "/api/recipes", `{"batch_id":1,"drink_id":1,"version":{"temperature_c":92,"grind":"2.4","target_out_g":45,"profile_id":1}}`), 200, "")
	wantCode(t, invDo(t, e.h, "POST", "/api/recipes", `{"batch_id":1,"drink_id":2,"version":{"temperature_c":94,"grind":"2.0","target_out_g":90,"profile_id":2}}`), 200, "")
	return e
}

// brew stores a closed brew of kind that started at at with rep and links
// it as the daemon does when it closes.
func (e *brewEnv) brew(t *testing.T, at time.Time, kind brew.Kind, rep store.Reported) int64 {
	t.Helper()
	ctx := context.Background()
	id, err := e.st.BeginBrew(ctx, at, rep)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.FinishBrew(ctx, id, brew.Summary{
		StartedAt: at, EndedAt: at.Add(28 * time.Second), Kind: kind,
		Duration: 28 * time.Second, PeakBar: 9, VolumeML: 40,
	}); err != nil {
		t.Fatal(err)
	}
	if kind == brew.Shot {
		if _, err := e.st.LinkBrew(ctx, id, at.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func i64(v int64) *int64 { return &v }

// brewByID returns brew id from GET /api/brews.
func brewByID(t *testing.T, h http.Handler, id int64) map[string]any {
	t.Helper()
	for _, b := range decode[[]map[string]any](t, apiDo(t, h, "GET", "/api/brews", "")) {
		if b["id"] == float64(id) {
			return b
		}
	}
	t.Fatalf("no brew %d", id)
	return nil
}

func obj(v any) map[string]any { m, _ := v.(map[string]any); return m }

func TestAPIBrewJSON(t *testing.T) {
	t.Parallel()
	e := newBrewEnv(t)
	at := brewEnvStart.Add(10 * time.Minute)
	unlinked := e.brew(t, at, brew.Shot, store.Reported{})
	wantCode(t, invDo(t, e.h, "PUT", "/api/choice/default", `{"recipe_id":1}`), 200, "")
	same := e.brew(t, at.Add(time.Minute), brew.Shot, store.Reported{Label: "TEST A", SetpointC: f64(92.2), ProfileID: i64(1)})
	off := e.brew(t, at.Add(2*time.Minute), brew.Shot, store.Reported{Label: "TEST B", SetpointC: f64(94), ProfileID: i64(2)})

	b := brewByID(t, e.h, unlinked)
	rep := obj(b["reported"])
	if b["link"] != "" || b["recipe"] != nil || b["deviation"] != nil || b["suggestion"] != nil ||
		b["grams_in_g"] != nil || b["grams_out_g"] != nil || len(b) != 15 ||
		rep["label"] != "" || rep["setpoint_c"] != nil || rep["profile_id"] != nil || rep["profile_name"] != "" || len(rep) != 4 {
		t.Fatalf("unlinked = %v", b)
	}

	b = brewByID(t, e.h, same)
	r, dev, rep := obj(b["recipe"]), obj(b["deviation"]), obj(b["reported"])
	says := obj(dev["says"])
	if b["link"] != "default" || b["suggestion"] != nil ||
		r["recipe_id"] != float64(1) || r["version_id"] != float64(1) || r["version_seq"] != float64(1) ||
		r["coffee_name"] != "medium roast A" || r["drink_name"] != "Espresso" ||
		r["batch_grams_in_g"] != nil || len(r) != 6 ||
		dev["profile"] != "same" || dev["temperature"] != "same" || len(dev) != 3 ||
		says["profile_name"] != "TEST A" || says["profile_label"] != "TEST A" || says["temperature_c"] != float64(92) ||
		rep["label"] != "TEST A" || rep["setpoint_c"] != 92.2 || rep["profile_id"] != float64(1) || rep["profile_name"] != "TEST A" {
		t.Fatalf("same = %v", b)
	}

	b = brewByID(t, e.h, off)
	dev, sug := obj(b["deviation"]), obj(b["suggestion"])
	if obj(b["recipe"])["recipe_id"] != float64(1) || dev["profile"] != "differs" || dev["temperature"] != "differs" ||
		sug["recipe_id"] != float64(2) || sug["coffee_name"] != "medium roast A" || sug["drink_name"] != "Lungo" || len(sug) != 3 {
		t.Fatalf("off = %v", b)
	}

	// Unknown: no setpoint, no label, no profile.
	wantCode(t, invDo(t, e.h, "PUT", "/api/brews/"+itoa(unlinked)+"/weights", `{"grams_in_g":18}`), 200, "")
	rec := invDo(t, e.h, "POST", "/api/brews/"+itoa(unlinked)+"/move", `{"recipe_id":1}`)
	wantCode(t, rec, 200, "")
	dev = obj(decode[map[string]any](t, rec)["deviation"])
	if dev["profile"] != "unknown" || dev["temperature"] != "unknown" {
		t.Fatalf("unknown = %v", dev)
	}
}

// The deviation says the version's profile id, dose and dose volume.
func TestAPIBrewSaysDoseAndProfileID(t *testing.T) {
	t.Parallel()
	e := newBrewEnv(t)
	wantCode(t, invDo(t, e.h, "PUT", "/api/choice/default", `{"recipe_id":1}`), 200, "")
	at := brewEnvStart.Add(10 * time.Minute)
	plain := e.brew(t, at, brew.Shot, store.Reported{})
	wantCode(t, invDo(t, e.h, "POST", "/api/recipes/1/versions",
		`{"temperature_c":92,"grind":"2.4","target_out_g":45,"dose":"Dbl Espresso","dose_volume_ml":62,"profile_id":3}`), 200, "")
	dosed := e.brew(t, at.Add(time.Minute), brew.Shot, store.Reported{})

	says := obj(obj(brewByID(t, e.h, plain)["deviation"])["says"])
	if says["profile_id"] != float64(1) || says["dose"] != "" || says["dose_volume_ml"] != nil || len(says) != 6 {
		t.Errorf("without a dose: %v", says)
	}
	if _, ok := says["dose_volume_ml"]; !ok {
		t.Errorf("dose_volume_ml left out: %v", says)
	}
	says = obj(obj(brewByID(t, e.h, dosed)["deviation"])["says"])
	if says["profile_id"] != float64(3) || says["dose"] != "Dbl Espresso" || says["dose_volume_ml"] != float64(62) {
		t.Errorf("with a dose: %v", says)
	}
}

func TestAPIBrewByID(t *testing.T) {
	t.Parallel()
	e := newBrewEnv(t)
	wantCode(t, invDo(t, e.h, "PUT", "/api/choice/default", `{"recipe_id":1}`), 200, "")
	at := brewEnvStart.Add(10 * time.Minute)
	linked := e.brew(t, at, brew.Shot, store.Reported{Label: "TEST B", SetpointC: f64(94), ProfileID: i64(2)})
	unlinked := e.brew(t, at.Add(time.Minute), brew.Flush, store.Reported{})
	for _, id := range []int64{linked, unlinked} {
		rec := apiDo(t, e.h, "GET", "/api/brews/"+itoa(id), "")
		wantCode(t, rec, 200, "")
		if got, want := decode[map[string]any](t, rec), brewByID(t, e.h, id); !reflect.DeepEqual(got, want) {
			t.Errorf("brew %d: %v, want the list's %v", id, got, want)
		}
	}
	for _, p := range []string{"999", "0", "-1", "x"} {
		wantCode(t, apiDo(t, e.h, "GET", "/api/brews/"+p, ""), 404, "no such brew")
	}
}

// A linked brew carries the grams in of its batch; null without any.
func TestAPIBrewBatchGramsIn(t *testing.T) {
	t.Parallel()
	e := newBrewEnv(t)
	wantCode(t, invDo(t, e.h, "PUT", "/api/choice/default", `{"recipe_id":1}`), 200, "")
	id := e.brew(t, brewEnvStart.Add(10*time.Minute), brew.Shot, store.Reported{})
	if g, ok := obj(brewByID(t, e.h, id)["recipe"])["batch_grams_in_g"]; !ok || g != nil {
		t.Errorf("batch without grams in: %v, %v", g, ok)
	}
	wantCode(t, invDo(t, e.h, "POST", "/api/batches/1/portion", `{"grams_in":18.5,"doses":16,"frozen_on":"2026-12-02"}`), 200, "")
	if g := obj(brewByID(t, e.h, id)["recipe"])["batch_grams_in_g"]; g != 18.5 {
		t.Errorf("portioned batch: %v, want 18.5", g)
	}
	rec := apiDo(t, e.h, "GET", "/api/brews/"+itoa(id), "")
	if g := obj(decode[map[string]any](t, rec)["recipe"])["batch_grams_in_g"]; g != 18.5 {
		t.Errorf("by id: %v, want 18.5", g)
	}
}

// A change to the last brew shows in the status.
func TestAPIStatusLastBrewFollowsChanges(t *testing.T) {
	t.Parallel()
	e := newBrewEnv(t)
	wantCode(t, invDo(t, e.h, "PUT", "/api/choice/default", `{"recipe_id":1}`), 200, "")
	id := e.brew(t, brewEnvStart.Add(10*time.Minute), brew.Shot, store.Reported{Label: "TEST B", SetpointC: f64(94), ProfileID: i64(2)})
	e.d.refreshLastBrew(context.Background())
	last := func() map[string]any {
		t.Helper()
		return obj(decode[map[string]any](t, apiDo(t, e.h, "GET", "/api/status", ""))["last_brew"])
	}
	if l := last(); l["link"] != "default" || l["suggestion"] == nil {
		t.Fatalf("before: %v", l)
	}
	path := "/api/brews/" + itoa(id)

	wantCode(t, invDo(t, e.h, "POST", path+"/move", `{"recipe_id":2}`), 200, "")
	if l := last(); l["link"] != "moved" || obj(l["recipe"])["recipe_id"] != float64(2) {
		t.Errorf("after move: %v", l)
	}
	wantCode(t, invDo(t, e.h, "PUT", path+"/weights", `{"grams_in_g":18,"grams_out_g":44}`), 200, "")
	if l := last(); l["grams_in_g"] != float64(18) || l["grams_out_g"] != float64(44) {
		t.Errorf("after weights: %v", l)
	}
	wantCode(t, apiDo(t, e.h, "DELETE", path+"/suggestion", ""), 200, "")
	if l := last(); l["suggestion"] != nil {
		t.Errorf("after dropping the suggestion: %v", l)
	}
	wantCode(t, invDo(t, e.h, "POST", path+"/note", `{"text":"sour"}`), 200, "")
	if l := last(); l["notes"] != "sour" {
		t.Errorf("after note: %v", l)
	}
}

// A change while a brew is open leaves the last brew at the closed one.
func TestAPIStatusLastBrewSkipsOpenBrew(t *testing.T) {
	t.Parallel()
	e := newBrewEnv(t)
	prev := e.brew(t, brewEnvStart.Add(10*time.Minute), brew.Shot, store.Reported{})
	e.d.refreshLastBrew(context.Background())
	if _, err := e.st.BeginBrew(context.Background(), brewEnvStart.Add(20*time.Minute), store.Reported{}); err != nil {
		t.Fatal(err)
	}
	wantCode(t, invDo(t, e.h, "POST", "/api/brews/"+itoa(prev)+"/note", `{"text":"sour"}`), 200, "")
	l := obj(decode[map[string]any](t, apiDo(t, e.h, "GET", "/api/status", ""))["last_brew"])
	if l["id"] != float64(prev) || l["notes"] != "sour" {
		t.Errorf("last_brew = %v, want brew %d with the note", l, prev)
	}
}

// The status's last brew is the same JSON.
func TestAPIStatusLastBrewJSON(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	storeProfiles(t, st)
	d := New(daemonConfig("127.0.0.1:1", st))
	at := brewEnvStart
	id, err := st.BeginBrew(context.Background(), at, store.Reported{Label: "TEST A", ProfileID: i64(1)})
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.Brew(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	d.update(func(s *Status) { s.LastBrew = &b })
	m := decode[map[string]any](t, apiDo(t, NewHandler(d, nil), "GET", "/api/status", ""))
	last := obj(m["last_brew"])
	if last["link"] != "" || obj(last["reported"])["profile_name"] != "TEST A" || len(last) != 15 {
		t.Fatalf("last_brew = %v", last)
	}
}

func TestAPIBrewsSinceUntil(t *testing.T) {
	t.Parallel()
	e := newBrewEnv(t)
	for i := range 3 {
		e.brew(t, brewEnvStart.Add(time.Duration(10+10*i)*time.Minute), brew.Shot, store.Reported{})
	}
	n := func(q string) int {
		t.Helper()
		rec := apiDo(t, e.h, "GET", "/api/brews?"+q, "")
		wantCode(t, rec, 200, "")
		return len(decode[[]map[string]any](t, rec))
	}
	if got := n("since=2026-12-07T09:20:00Z"); got != 2 {
		t.Errorf("since = %d, want 2", got)
	}
	// The brews started at 09:10, 09:20 and 09:30; until is exclusive.
	if got := n("until=2026-12-07T09:20:00Z"); got != 1 {
		t.Errorf("until = %d, want 1", got)
	}
	if got := n("since=2026-12-07T10:20:00%2B01:00&until=2026-12-07T09:30:00Z"); got != 1 {
		t.Errorf("both = %d, want 1", got)
	}
	if got := n("since=2026-12-07T09:10:00Z&limit=1"); got != 1 {
		t.Errorf("limit = %d, want 1", got)
	}
	wantCode(t, apiDo(t, e.h, "GET", "/api/brews?since=yesterday", ""), 400, "since")
	wantCode(t, apiDo(t, e.h, "GET", "/api/brews?until=2026-12-07", ""), 400, "until")
}

func TestAPIBrewsExcludeFlush(t *testing.T) {
	t.Parallel()
	e := newBrewEnv(t)
	// Oldest first: three shots, then four newer flushes.
	for i := range 3 {
		e.brew(t, brewEnvStart.Add(time.Duration(10+10*i)*time.Minute), brew.Shot, store.Reported{})
	}
	for i := range 4 {
		e.brew(t, brewEnvStart.Add(time.Duration(40+10*i)*time.Minute), brew.Flush, store.Reported{})
	}
	kinds := func(q string) []string {
		t.Helper()
		rec := apiDo(t, e.h, "GET", "/api/brews?"+q, "")
		wantCode(t, rec, 200, "")
		var out []string
		for _, b := range decode[[]map[string]any](t, rec) {
			out = append(out, b["kind"].(string))
		}
		return out
	}
	if got := kinds("limit=3"); len(got) != 3 || got[0] != "flush" {
		t.Errorf("without exclude = %v, want today's mix of 3", got)
	}
	if got := kinds(""); len(got) != 7 {
		t.Errorf("default = %v, want all 7", got)
	}
	got := kinds("exclude=flush&limit=3")
	if len(got) != 3 || got[0] != "shot" || got[1] != "shot" || got[2] != "shot" {
		t.Errorf("exclude=flush&limit=3 = %v, want 3 shots", got)
	}
	wantCode(t, apiDo(t, e.h, "GET", "/api/brews?exclude=shot", ""), 400, "exclude")
}

func TestAPIBrewMove(t *testing.T) {
	t.Parallel()
	e := newBrewEnv(t)
	at := brewEnvStart.Add(10 * time.Minute)
	wantCode(t, invDo(t, e.h, "PUT", "/api/choice/default", `{"recipe_id":1}`), 200, "")
	off := e.brew(t, at, brew.Shot, store.Reported{Label: "TEST B", SetpointC: f64(94), ProfileID: i64(2)})
	flush := e.brew(t, at.Add(time.Minute), brew.Flush, store.Reported{})
	open, err := e.st.BeginBrew(context.Background(), at.Add(2*time.Minute), store.Reported{})
	if err != nil {
		t.Fatal(err)
	}
	move := func(id int64, body string) *httptest.ResponseRecorder {
		return invDo(t, e.h, "POST", "/api/brews/"+itoa(id)+"/move", body)
	}

	rec := move(off, `{"suggested":true}`)
	wantCode(t, rec, 200, "")
	b := decode[map[string]any](t, rec)
	if b["link"] != "moved" || obj(b["recipe"])["recipe_id"] != float64(2) || b["suggestion"] != nil ||
		obj(b["deviation"])["profile"] != "same" {
		t.Fatalf("moved to the suggestion = %v", b)
	}
	wantCode(t, move(off, `{"suggested":true}`), 409, "the brew has no suggestion")

	rec = move(off, `{"recipe_id":1}`)
	wantCode(t, rec, 200, "")
	if b = decode[map[string]any](t, rec); obj(b["recipe"])["drink_name"] != "Espresso" || b["link"] != "moved" {
		t.Fatalf("moved by id = %v", b)
	}
	rec = move(off, `{"recipe_id":null}`)
	wantCode(t, rec, 200, "")
	if b = decode[map[string]any](t, rec); b["recipe"] != nil || b["deviation"] != nil || b["link"] != "moved" {
		t.Fatalf("unlinked = %v", b)
	}
	if got := brewByID(t, e.h, off); got["link"] != "moved" || got["recipe"] != nil {
		t.Fatalf("stored = %v", got)
	}

	wantCode(t, move(off, `{"recipe_id":9}`), 404, "recipe_id")
	wantCode(t, move(9999, `{"recipe_id":1}`), 404, "no such brew")
	wantCode(t, move(9999, `{"suggested":true}`), 404, "no such brew")
	wantCode(t, move(flush, `{"recipe_id":1}`), 409, "a flush belongs to no recipe")
	wantCode(t, move(open, `{"recipe_id":1}`), 409, "the brew is still open")
	wantCode(t, move(off, `{}`), 400, "recipe_id")
	wantCode(t, move(off, `{"suggested":false}`), 400, "recipe_id")
	wantCode(t, move(off, `{"suggested":true,"recipe_id":1}`), 400, "suggested")
	wantCode(t, move(off, `{"suggested":true,"recipe_id":null}`), 400, "suggested")
	wantCode(t, move(off, `{"recipe_id":0}`), 400, "recipe_id")
	wantCode(t, move(off, `{"recipe_id":"1"}`), 400, "")
}

func TestAPIBrewWeights(t *testing.T) {
	t.Parallel()
	e := newBrewEnv(t)
	id := e.brew(t, brewEnvStart.Add(10*time.Minute), brew.Shot, store.Reported{})
	put := func(body string) *httptest.ResponseRecorder {
		return invDo(t, e.h, "PUT", "/api/brews/"+itoa(id)+"/weights", body)
	}
	rec := put(`{"grams_in_g":18.2,"grams_out_g":44}`)
	wantCode(t, rec, 200, "")
	if b := decode[map[string]any](t, rec); b["grams_in_g"] != 18.2 || b["grams_out_g"] != float64(44) || b["id"] != float64(id) {
		t.Fatalf("set = %v", b)
	}
	rec = put(`{"grams_in_g":18.2}`)
	wantCode(t, rec, 200, "")
	if b := decode[map[string]any](t, rec); b["grams_in_g"] != 18.2 || b["grams_out_g"] != nil {
		t.Fatalf("out left out = %v", b)
	}
	rec = put(`{"grams_in_g":null,"grams_out_g":null}`)
	wantCode(t, rec, 200, "")
	if b := brewByID(t, e.h, id); b["grams_in_g"] != nil || b["grams_out_g"] != nil {
		t.Fatalf("cleared = %v", b)
	}
	wantCode(t, put(`{"grams_in_g":1,"grams_out_g":200}`), 200, "")
	wantCode(t, put(`{"grams_in_g":40,"grams_out_g":1}`), 200, "")
	for body, field := range map[string]string{
		`{"grams_in_g":0.9}`:  "grams_in_g",
		`{"grams_in_g":40.1}`: "grams_in_g",
		`{"grams_out_g":0}`:   "grams_out_g",
		`{"grams_out_g":201}`: "grams_out_g",
	} {
		wantCode(t, put(body), 400, field)
	}
	wantCode(t, invDo(t, e.h, "PUT", "/api/brews/9999/weights", `{"grams_in_g":18}`), 404, "no such brew")

	flush := e.brew(t, brewEnvStart.Add(20*time.Minute), brew.Flush, store.Reported{})
	open, err := e.st.BeginBrew(context.Background(), brewEnvStart.Add(30*time.Minute), store.Reported{})
	if err != nil {
		t.Fatal(err)
	}
	wantCode(t, invDo(t, e.h, "PUT", "/api/brews/"+itoa(flush)+"/weights", `{"grams_in_g":18}`), 409, "a flush belongs to no recipe")
	wantCode(t, invDo(t, e.h, "PUT", "/api/brews/"+itoa(open)+"/weights", `{"grams_in_g":18}`), 409, "the brew is still open")
}

func TestAPIBrewDropSuggestion(t *testing.T) {
	t.Parallel()
	e := newBrewEnv(t)
	wantCode(t, invDo(t, e.h, "PUT", "/api/choice/default", `{"recipe_id":1}`), 200, "")
	id := e.brew(t, brewEnvStart.Add(10*time.Minute), brew.Shot, store.Reported{Label: "TEST B", SetpointC: f64(94), ProfileID: i64(2)})
	if b := brewByID(t, e.h, id); b["suggestion"] == nil {
		t.Fatalf("no suggestion to drop: %v", b)
	}
	path := "/api/brews/" + itoa(id) + "/suggestion"
	for range 2 { // no suggestion is fine
		rec := apiDo(t, e.h, "DELETE", path, "")
		wantCode(t, rec, 200, "")
		if b := decode[map[string]any](t, rec); b["suggestion"] != nil || b["link"] != "default" {
			t.Fatalf("dropped = %v", b)
		}
	}
	wantCode(t, apiDo(t, e.h, "DELETE", "/api/brews/9999/suggestion", ""), 404, "no such brew")
}
