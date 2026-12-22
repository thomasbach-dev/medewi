package daemon

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/store"
)

var profileNow = time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)

func shotAt(bar float64) backup.Profile {
	b := bar
	t := 10.0
	return backup.Profile{Shot: []backup.Point{{TimeS: &t, Bar: &b}}, End: "stop"}
}

// profileEnv is a handler and its store.
type profileEnv struct {
	h  http.Handler
	st *store.Store
}

// newProfileEnv stores a read of four slots: TEST A and TEST B in slots 1
// and 2, TEST C in slot 3 and 4 empty. Profiles 1 to 3 are those.
func newProfileEnv(t *testing.T) profileEnv {
	t.Helper()
	path := filepath.Join(t.TempDir(), "medewi.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	d := New(daemonConfig("127.0.0.1:1", st))
	n := 0
	d.tn.now = func() time.Time { n++; return profileNow.Add(time.Duration(n) * time.Hour) }
	m := backup.Machine{Slots: [4]backup.Slot{
		{Label: "TEST A", Profile: shotAt(6)},
		{Label: "TEST B", Profile: shotAt(7)},
		{Label: "TEST C", Profile: shotAt(8)},
		{Empty: true},
	}}
	if _, _, _, err := st.AddMachineRead(m, "3.2", "medewictl", profileNow); err != nil {
		t.Fatal(err)
	}
	return profileEnv{NewHandler(d, nil), st}
}

// replaceRead stores a later read in which only TEST B is left, in slot 1.
func (e profileEnv) replaceRead(t *testing.T) {
	t.Helper()
	m := backup.Machine{Slots: [4]backup.Slot{{Label: "TEST B", Profile: shotAt(7)}, {Empty: true}, {Empty: true}, {Empty: true}}}
	if _, _, _, err := e.st.AddMachineRead(m, "3.2", "medewictl", profileNow.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
}

// recipeWith makes a recipe (id 1) in a new batch (id 1), with a first
// version without profile and a second version that names profile 1.
func (e profileEnv) recipeWith(t *testing.T, profile int, finished bool) {
	t.Helper()
	ctx := t.Context()
	st := e.st
	cid, err := st.AddCoffee(ctx, store.Coffee{Name: "medium roast A"})
	if err != nil {
		t.Fatal(err)
	}
	did, err := st.AddDrink(ctx, "Espresso")
	if err != nil {
		t.Fatal(err)
	}
	bid, err := st.AddBatch(ctx, cid, "2026-12-01")
	if err != nil {
		t.Fatal(err)
	}
	v := store.RecipeVersion{TemperatureC: 92, Grind: "2.4", TargetOutG: 45}
	rid, err := st.AddRecipe(ctx, bid, did, v, profileNow)
	if err != nil {
		t.Fatal(err)
	}
	p := int64(profile)
	v.ProfileID = &p
	if _, err := st.AddRecipeVersion(ctx, rid, v, profileNow); err != nil {
		t.Fatal(err)
	}
	if finished {
		if _, err := st.FinishBatch(ctx, bid, profileNow.Add(30*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAPIProfileList(t *testing.T) {
	t.Parallel()
	e := newProfileEnv(t)
	e.replaceRead(t)
	wantCode(t, invDo(t, e.h, "POST", "/api/profiles/3/archive", ""), 200, "")
	l := decode[map[string][]map[string]any](t, apiDo(t, e.h, "GET", "/api/profiles", ""))["profiles"]
	if len(l) != 2 {
		t.Fatalf("list = %v", l)
	}
	p := l[0]
	if p["id"] != float64(2) || p["name"] != "TEST B" || p["label"] != "TEST B" || p["origin"] != "machine read" ||
		p["archived_at"] != nil || p["made_from_id"] != nil {
		t.Fatalf("profile = %v", p)
	}
	if _, isObj := p["fields"].(map[string]any); !isObj {
		t.Fatalf("fields = %T, want an object", p["fields"])
	}
	l = decode[map[string][]map[string]any](t, apiDo(t, e.h, "GET", "/api/profiles?all=1", ""))["profiles"]
	if len(l) != 3 || l[0]["archived_at"] == nil {
		t.Fatalf("list all = %v", l)
	}
}

func TestAPIProfileEmptyList(t *testing.T) {
	t.Parallel()
	h := inventoryHandler(t)
	if got := apiDo(t, h, "GET", "/api/profiles", "").Body.String(); got != "{\"profiles\":[]}\n" {
		t.Fatalf("empty list = %q", got)
	}
}

func TestAPIProfileShow(t *testing.T) {
	t.Parallel()
	e := newProfileEnv(t)
	wantCode(t, invDo(t, e.h, "PUT", "/api/profiles/2", `{"name":"B lighter","made_from_id":1}`), 200, "")
	p := decode[map[string]any](t, apiDo(t, e.h, "GET", "/api/profiles/2", ""))
	lin, _ := p["lineage"].([]any)
	slots, _ := p["in_slots"].([]any)
	if len(lin) != 2 || lin[0].(map[string]any)["id"] != float64(2) || lin[0].(map[string]any)["name"] != "B lighter" ||
		lin[1].(map[string]any)["label"] != "TEST A" || len(slots) != 1 || slots[0] != float64(2) {
		t.Fatalf("profile = %v", p)
	}
	e.replaceRead(t)
	p = decode[map[string]any](t, apiDo(t, e.h, "GET", "/api/profiles/3", ""))
	if s, ok := p["in_slots"].([]any); !ok || len(s) != 0 {
		t.Fatalf("in_slots = %#v, want []", p["in_slots"])
	}
	wantCode(t, apiDo(t, e.h, "GET", "/api/profiles/9", ""), 404, "profile")
	wantCode(t, apiDo(t, e.h, "GET", "/api/profiles/x", ""), 400, "id")
}

func TestAPIProfileNoReadNoSlots(t *testing.T) {
	t.Parallel()
	d := New(daemonConfig("127.0.0.1:1", openStore(t)))
	if _, _, _, err := d.Store().AddMachineRead(backup.Machine{Slots: [4]backup.Slot{{Label: "TEST A", Profile: shotAt(6)}}}, "3.2", "medewictl", profileNow); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(d, nil)
	wantCode(t, invDo(t, h, "POST", "/api/profiles/1/archive", ""), 409, "slot 1")
}

func TestAPIProfileRename(t *testing.T) {
	t.Parallel()
	e := newProfileEnv(t)
	rec := invDo(t, e.h, "PUT", "/api/profiles/1", `{"name":"  A softer ","made_from_id":null}`)
	wantCode(t, rec, 200, "")
	if p := decode[map[string]any](t, rec); p["name"] != "A softer" || p["label"] != "TEST A" {
		t.Fatalf("profile = %v", p)
	}
	wantCode(t, invDo(t, e.h, "PUT", "/api/profiles/1", `{"name":""}`), 400, "name")
	wantCode(t, invDo(t, e.h, "PUT", "/api/profiles/1", `{"name":"`+strings.Repeat("x", 101)+`"}`), 400, "name")
	wantCode(t, invDo(t, e.h, "PUT", "/api/profiles/1", `{"name":"A","made_from_id":0}`), 400, "made_from_id")
	wantCode(t, invDo(t, e.h, "PUT", "/api/profiles/9", `{"name":"A"}`), 404, "profile")
	wantCode(t, invDo(t, e.h, "PUT", "/api/profiles/1", `{"name":"A","made_from_id":9}`), 404, "made_from_id")
	wantCode(t, invDo(t, e.h, "PUT", "/api/profiles/1", `{"name":"A","made_from_id":1}`), 409, "made_from_id: a profile cannot descend from itself")
	// A full replace: a left-out made_from_id clears the link.
	wantCode(t, invDo(t, e.h, "PUT", "/api/profiles/2", `{"name":"B","made_from_id":1}`), 200, "")
	wantCode(t, invDo(t, e.h, "PUT", "/api/profiles/1", `{"name":"A","made_from_id":2}`), 409, "made_from_id: a profile cannot descend from itself")
	p := decode[map[string]any](t, invDo(t, e.h, "PUT", "/api/profiles/2", `{"name":"B"}`))
	if p["made_from_id"] != nil {
		t.Fatalf("profile = %v", p)
	}
}

func TestAPIProfileArchive(t *testing.T) {
	t.Parallel()
	e := newProfileEnv(t)
	wantCode(t, invDo(t, e.h, "POST", "/api/profiles/2/archive", ""), 409, "in slot 2 of the last machine read")
	e.replaceRead(t)
	rec := invDo(t, e.h, "POST", "/api/profiles/2/archive", "")
	wantCode(t, rec, 409, "in slot 1 of the last machine read")
	rec = invDo(t, e.h, "POST", "/api/profiles/1/archive", "")
	wantCode(t, rec, 200, "")
	p := decode[map[string]any](t, rec)
	at, err := time.Parse(time.RFC3339Nano, p["archived_at"].(string))
	if err != nil || !at.Equal(profileNow.Add(time.Hour)) {
		t.Fatalf("archived_at = %v, %v", p["archived_at"], err)
	}
	// Archiving again changes nothing, the time stays.
	first := p["archived_at"]
	p = decode[map[string]any](t, invDo(t, e.h, "POST", "/api/profiles/1/archive", ""))
	if p["archived_at"] != first {
		t.Fatalf("archived_at = %v", p["archived_at"])
	}
	rec = invDo(t, e.h, "POST", "/api/profiles/1/unarchive", "")
	wantCode(t, rec, 200, "")
	if p := decode[map[string]any](t, rec); p["archived_at"] != nil {
		t.Fatalf("profile = %v", p)
	}
	p = decode[map[string]any](t, invDo(t, e.h, "POST", "/api/profiles/1/unarchive", ""))
	if p["archived_at"] != nil {
		t.Fatalf("profile = %v", p)
	}
	wantCode(t, invDo(t, e.h, "POST", "/api/profiles/9/archive", ""), 404, "profile")
	wantCode(t, invDo(t, e.h, "POST", "/api/profiles/9/unarchive", ""), 404, "profile")
}

func TestAPIProfileArchiveInRecipe(t *testing.T) {
	t.Parallel()
	e := newProfileEnv(t)
	e.replaceRead(t)
	e.recipeWith(t, 1, false)
	wantCode(t, invDo(t, e.h, "POST", "/api/profiles/1/archive", ""), 409, "in the current version of recipe #1")
}

func TestAPIProfileArchiveOlderVersionOrFinishedBatch(t *testing.T) {
	t.Parallel()
	// Only an older version names the profile: a newer one has none.
	e := newProfileEnv(t)
	e.replaceRead(t)
	e.recipeWith(t, 1, false)
	newer := store.RecipeVersion{TemperatureC: 92, Grind: "2.4", TargetOutG: 45}
	if _, err := e.st.AddRecipeVersion(t.Context(), 1, newer, profileNow); err != nil {
		t.Fatal(err)
	}
	wantCode(t, invDo(t, e.h, "POST", "/api/profiles/1/archive", ""), 200, "")
	// A finished batch does not hold the profile.
	e = newProfileEnv(t)
	e.replaceRead(t)
	e.recipeWith(t, 1, true)
	wantCode(t, invDo(t, e.h, "POST", "/api/profiles/1/archive", ""), 200, "")
}

// TestAPIProfileImport: POST /api/profiles stores new fields as a
// profile with origin "import"; fields the library holds find that
// profile, unchanged.
func TestAPIProfileImport(t *testing.T) {
	t.Parallel()
	e := newProfileEnv(t)
	body := `{"fields":{"shot":[{"time_s":10,"bar":9},{"time_s":null,"bar":null}],"end":"stop"},"label":" LEVER ","name":"Lever 9"}`
	rec := invDo(t, e.h, "POST", "/api/profiles", body)
	wantCode(t, rec, 200, "")
	p := decode[map[string]any](t, rec)
	if p["id"] != float64(4) || p["created"] != true || p["label"] != "LEVER" || p["name"] != "Lever 9" || p["origin"] != "import" {
		t.Fatalf("profile = %v", p)
	}
	if f, _ := p["fields"].(map[string]any); len(f["shot"].([]any)) != 1 {
		t.Errorf("fields = %v; want the trailing unset point cut", p["fields"])
	}
	// The same fields as slot 2 of the read: profile 2, unchanged.
	rec = invDo(t, e.h, "POST", "/api/profiles", `{"fields":{"shot":[{"time_s":10,"bar":7}],"end":"stop"},"label":"X","name":"Y"}`)
	wantCode(t, rec, 200, "")
	if p := decode[map[string]any](t, rec); p["id"] != float64(2) || p["created"] != false || p["name"] != "TEST B" {
		t.Fatalf("known = %v", p)
	}
	// Without a name, the label names it.
	p = decode[map[string]any](t, invDo(t, e.h, "POST", "/api/profiles", `{"fields":{"shot":[{"time_s":10,"bar":5}],"end":"stop"},"label":"SOFT"}`))
	if p["name"] != "SOFT" {
		t.Errorf("no name: %v", p)
	}
	for _, c := range []struct{ body, want string }{
		{`{"label":"A"}`, "fields"},
		{`{"fields":{"end":"stop"}}`, "fields: profile fields: empty"},
		{`{"fields":{"shot":[{"time_s":10,"bar":9}],"end":"stop","x":1}}`, `unknown field \"x\"`},
		{`{"fields":{"shot":[{"time_s":10,"bar":9}],"end":"stop"},"label":"1234567890"}`, "label"},
		{`{"fields":{"shot":[{"time_s":10,"bar":9}],"end":"stop"},"name":"` + strings.Repeat("x", 101) + `"}`, "name"},
	} {
		wantCode(t, invDo(t, e.h, "POST", "/api/profiles", c.body), 400, c.want)
	}
}

// TestAPIProfileImportArchived: the fields of an archived profile find
// it, still archived; the import does not unarchive it.
func TestAPIProfileImportArchived(t *testing.T) {
	t.Parallel()
	e := newProfileEnv(t)
	e.replaceRead(t) // profile 3 leaves the slots
	wantCode(t, invDo(t, e.h, "POST", "/api/profiles/3/archive", ""), 200, "")
	rec := invDo(t, e.h, "POST", "/api/profiles", `{"fields":{"shot":[{"time_s":10,"bar":8}],"end":"stop"}}`)
	wantCode(t, rec, 200, "")
	if p := decode[map[string]any](t, rec); p["id"] != float64(3) || p["created"] != false || p["archived_at"] == nil {
		t.Fatalf("profile = %v", p)
	}
}
