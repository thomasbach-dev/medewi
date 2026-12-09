package daemon

import (
	"net/url"
	"strings"
	"testing"

	"github.com/thomasbach-dev/medewi/store"
)

func adjustPath(recipe int64, rest string) string {
	return "/panel/recipes/" + id(recipe) + "/adjust" + rest
}

func (e *panelEnv) versions(recipe int64) []store.RecipeVersion {
	e.t.Helper()
	vs, err := e.st.RecipeVersions(e.t.Context(), recipe)
	if err != nil {
		e.t.Fatal(err)
	}
	return vs
}

func TestAdjustChanges(t *testing.T) {
	t.Parallel()
	cur := store.RecipeVersion{Grind: "2.4", TargetOutG: 45}
	for name, c := range map[string]struct {
		grind string
		out   float64
		want  string
	}{
		"grind":            {"2.3", 45, "grinder 2.4 → 2.3"},
		"target":           {"2.4", 43.5, "target out 45 g → 43.5 g"},
		"both":             {"2.3", 43, "grinder 2.4 → 2.3, target out 45 g → 43 g"},
		"none":             {"2.4", 45, ""},
		"spaces":           {" 2.4 ", 45, ""},
		"below a tenth":    {"2.4", 45.04, ""},
		"a tenth and more": {"2.4", 45.1, "target out 45 g → 45.1 g"},
	} {
		if got := strings.Join(adjustChanges(cur, c.grind, c.out), ", "); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestPanelAdjustForm(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	cappuccino, espresso := e.twoRecipes()
	page := e.get(adjustPath(cappuccino, ""), "barista")
	wantHTML(t, page, "<!doctype html>", `id="adjust"`, "Adjust: Cappuccino", "medium roast A", "saves as version 2",
		`hx-post="`+adjustPath(cappuccino, "")+`"`, `hx-post="`+adjustPath(cappuccino, "/preview")+`"`,
		`name="grind" value="2.4"`, "was 2.4", `name="target_out_g" value="45"`, "was 45 g", `inputmode="decimal"`,
		`name="note" value=""`, `name="base_seq" value="1"`,
		"Stays as it is", "soak", "92.0 °C", "Dbl Espresso", "62 ml", "medewictl recipe set",
		`disabled>Save version 2</button>`, `href="/"`)
	lacksHTML(t, page, `name="temp`, `name="profile`, `name="dose`, `role="alert"`, "A version cannot be changed")

	// Opened from a shot, "back" goes to the shot.
	shot := e.linked(dec(9, 7, 14), store.Reported{})
	wantHTML(t, e.get(adjustPath(cappuccino, "?shot="+id(shot)), "barista"), `href="`+shotPath(shot, "")+`"`,
		`name="shot" value="`+id(shot)+`"`)

	r, err := e.st.Recipe(t.Context(), espresso)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.FinishBatch(t.Context(), r.BatchID, e.now); err != nil {
		t.Fatal(err)
	}
	finished := e.get(adjustPath(espresso, ""), "barista")
	wantHTML(t, finished, "This coffee is finished.", `href="/"`)
	lacksHTML(t, finished, `name="grind"`, "<button class=\"act\"")
	if rec := panelGet(t, e.h, adjustPath(999, ""), "barista"); rec.Code != 404 {
		t.Errorf("unknown recipe: %d, want 404", rec.Code)
	}
}

func adjustForm(grind, out, note, base string) url.Values {
	return url.Values{"grind": {grind}, "target_out_g": {out}, "note": {note}, "base_seq": {base}}
}

func TestPanelAdjustPreview(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	cappuccino, _ := e.twoRecipes()
	changed := e.post(adjustPath(cappuccino, "/preview"), adjustForm("2.3", "45", "", "1"))
	wantHTML(t, changed, `id="adjust-summary"`, "Version 2: grinder 2.4 → 2.3.", "A version cannot be changed or deleted later.",
		`<button class="act">Save version 2</button>`)
	lacksHTML(t, changed, `name="grind"`, "disabled", "<html")

	same := e.post(adjustPath(cappuccino, "/preview"), adjustForm("2.4", "45,0", "a note alone changes nothing", "1"))
	wantHTML(t, same, `id="adjust-summary"`, "Nothing changed.", `disabled>Save version 2</button>`)
	lacksHTML(t, same, "A version cannot be changed")

	for name, form := range map[string]url.Values{
		"empty grind": adjustForm(" ", "45", "", "1"),
		"no number":   adjustForm("2.3", "abc", "", "1"),
		"too much":    adjustForm("2.3", "300", "", "1"),
	} {
		bad := e.post(adjustPath(cappuccino, "/preview"), form)
		if !strings.Contains(bad, "disabled>Save version 2</button>") || !strings.Contains(bad, `role="alert"`) {
			t.Errorf("%s: the preview offers a save or names no problem: %s", name, bad)
		}
	}
	if len(e.versions(cappuccino)) != 1 {
		t.Error("a preview stored a version")
	}
}

func TestPanelAdjustSave(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	cappuccino, _ := e.twoRecipes()
	done := e.post(adjustPath(cappuccino, ""), adjustForm(" 2.3 ", "43,5", " less bitter ", "1"))
	vs := e.versions(cappuccino) // newest first
	if len(vs) != 2 {
		t.Fatalf("%d versions, want 2: %s", len(vs), done)
	}
	got, old := vs[0], vs[1]
	if got.Seq != 2 || got.Grind != "2.3" || got.TargetOutG != 43.5 || got.Note != "less bitter" || !got.CreatedAt.Equal(e.now) {
		t.Errorf("new version = %+v", got)
	}
	if got.TemperatureC != old.TemperatureC || got.Dose != old.Dose || *got.DoseVolumeML != *old.DoseVolumeML ||
		*got.ProfileID != *old.ProfileID {
		t.Errorf("not copied from version 1: %+v, was %+v", got, old)
	}
	wantHTML(t, done, `id="adjust"`, "Saved version 2: grinder 2.4 → 2.3, target out 45 g → 43.5 g.", `href="/"`)
	lacksHTML(t, done, `name="grind"`, `role="alert"`, "<html")
}

func TestPanelAdjustRefusals(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	cappuccino, espresso := e.twoRecipes()
	for name, c := range map[string]struct {
		form url.Values
		says string
	}{
		"nothing changed":  {adjustForm("2.4", "45", "only a note", "1"), "Nothing changed."},
		"empty grind":      {adjustForm("", "45", "", "1"), "grind"},
		"zero out":         {adjustForm("2.3", "0", "", "1"), "arget out"},
		"out not a number": {adjustForm("2.3", "abc", "", "1"), "arget out"},
		"out too much":     {adjustForm("2.3", "300", "", "1"), "arget out"},
		"long note":        {adjustForm("2.3", "45", strings.Repeat("x", 201), "1"), "note"},
		"stale":            {adjustForm("2.3", "45", "", "7"), "The recipe was changed meanwhile. Open the form again."},
	} {
		body := e.post(adjustPath(cappuccino, ""), c.form)
		wantHTML(t, body, `id="adjust"`, `role="alert"`, c.says)
		if name != "stale" && !strings.Contains(body, `name="grind" value="`+strings.TrimSpace(c.form.Get("grind"))+`"`) {
			t.Errorf("%s: the form lost what was typed: %s", name, body)
		}
		if n := len(e.versions(cappuccino)); n != 1 {
			t.Fatalf("%s: %d versions, want 1", name, n)
		}
	}

	// The same form twice: one version, and the second tap is told.
	form := adjustForm("2.3", "45", "", "1")
	e.post(adjustPath(cappuccino, ""), form)
	again := e.post(adjustPath(cappuccino, ""), form)
	wantHTML(t, again, `role="alert"`, "The recipe was changed meanwhile. Open the form again.")
	if n := len(e.versions(cappuccino)); n != 2 {
		t.Fatalf("after a double tap: %d versions, want 2", n)
	}

	r, err := e.st.Recipe(t.Context(), espresso)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.FinishBatch(t.Context(), r.BatchID, e.now); err != nil {
		t.Fatal(err)
	}
	late := e.post(adjustPath(espresso, ""), adjustForm("1.8", "45", "", "1"))
	wantHTML(t, late, `role="alert"`, "This coffee is finished.")
	if n := len(e.versions(espresso)); n != 1 {
		t.Errorf("finished batch: %d versions, want 1", n)
	}
	for form, want := range map[string]int{"grind=2.3&target_out_g=45&base_seq=x": 400, "grind=2.3&target_out_g=45": 400} {
		v, _ := url.ParseQuery(form)
		if rec := panelPost(t, e.h, adjustPath(cappuccino, ""), v, "barista"); rec.Code != want {
			t.Errorf("%q: %d, want %d", form, rec.Code, want)
		}
	}
	if rec := panelPost(t, e.h, adjustPath(999, ""), adjustForm("2.3", "45", "", "1"), "barista"); rec.Code != 404 {
		t.Errorf("unknown recipe: %d, want 404", rec.Code)
	}
}
