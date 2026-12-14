package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/brew"
	"github.com/thomasbach-dev/medewi/store"
)

var exportNow = time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)

// dec is a time on a day of December 2026, UTC.
func dec(day, hour, minute int) time.Time {
	return time.Date(2026, 12, day, hour, minute, 0, 0, time.UTC)
}

// exportFixture fills a store through the store's own functions.
type exportFixture struct {
	t      *testing.T
	st     *store.Store
	drinks map[string]int64
}

func newExportFixture(t *testing.T) *exportFixture {
	t.Helper()
	return &exportFixture{t: t, st: openStore(t), drinks: map[string]int64{}}
}

func (x *exportFixture) coffee(c store.Coffee) int64 {
	x.t.Helper()
	id, err := x.st.AddCoffee(x.t.Context(), c)
	if err != nil {
		x.t.Fatal(err)
	}
	return id
}

// batch opens a batch on 2026-11-20; portioned, it holds 12 doses of 18 g,
// entered on 2026-11-21 at 09:00.
func (x *exportFixture) batch(coffee int64, portioned bool) int64 {
	x.t.Helper()
	id, err := x.st.AddBatch(x.t.Context(), coffee, "2026-11-20")
	if err != nil {
		x.t.Fatal(err)
	}
	if portioned {
		p := store.Portion{GramsIn: 18, Basket: "18 g", Doses: 12, FrozenOn: "2026-11-21"}
		if err := x.st.PortionBatch(x.t.Context(), id, p, time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)); err != nil {
			x.t.Fatal(err)
		}
	}
	return id
}

func (x *exportFixture) recipe(batch int64, drink string, v store.RecipeVersion, at time.Time) int64 {
	x.t.Helper()
	d, ok := x.drinks[drink]
	if !ok {
		var err error
		if d, err = x.st.AddDrink(x.t.Context(), drink); err != nil {
			x.t.Fatal(err)
		}
		x.drinks[drink] = d
	}
	id, err := x.st.AddRecipe(x.t.Context(), batch, d, v, at)
	if err != nil {
		x.t.Fatal(err)
	}
	return id
}

func (x *exportFixture) version(recipe int64, v store.RecipeVersion, at time.Time) {
	x.t.Helper()
	if _, err := x.st.AddRecipeVersion(x.t.Context(), recipe, v, at); err != nil {
		x.t.Fatal(err)
	}
}

// shot stores a closed 30 s shot of 40 ml that started at start (volume
// unknown with unknownVolume) and links it to recipe by a move: to the
// version that was current at start.
func (x *exportFixture) shot(recipe int64, start time.Time, rep store.Reported, unknownVolume bool) int64 {
	x.t.Helper()
	ctx := x.t.Context()
	id, err := x.st.BeginBrew(ctx, start, rep)
	if err != nil {
		x.t.Fatal(err)
	}
	sum := brew.Summary{
		StartedAt: start, EndedAt: start.Add(30 * time.Second), Kind: brew.Shot, Normal: brew.Shot,
		Duration: 30 * time.Second, PeakBar: 9, VolumeML: 40, VolumeUnknown: unknownVolume,
	}
	if err := x.st.FinishBrew(ctx, id, sum); err != nil {
		x.t.Fatal(err)
	}
	if err := x.st.MoveBrew(ctx, id, &recipe); err != nil {
		x.t.Fatal(err)
	}
	return id
}

func (x *exportFixture) export(f exportFilter) exportDoc {
	x.t.Helper()
	doc, err := buildExport(x.t.Context(), x.st, f, exportNow)
	if err != nil {
		x.t.Fatal(err)
	}
	return doc
}

func marshalled(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// simple is a version of 45 g out at 92 °C.
func simple() store.RecipeVersion {
	return store.RecipeVersion{TemperatureC: 92, Grind: "2.4", TargetOutG: 45, Note: "first try"}
}

func TestExportEmpty(t *testing.T) {
	t.Parallel()
	x := newExportFixture(t)
	doc := x.export(exportFilter{})
	if doc.Format != "medewi-export/1" || !doc.ExportedAt.Equal(exportNow) || doc.About != exportAbout {
		t.Errorf("head = %q, %v, %q", doc.Format, doc.ExportedAt, doc.About)
	}
	if !strings.HasPrefix(exportAbout, "One coffee is one bag.") || !strings.HasSuffix(exportAbout, "same, differs or unknown.") {
		t.Errorf("about = %q", exportAbout)
	}
	js := marshalled(t, doc)
	for _, want := range []string{`"coffees":[]`, `"profiles":[]`, `"shots_not_linked":0`} {
		if !strings.Contains(js, want) {
			t.Errorf("document lacks %s: %s", want, js)
		}
	}
}

func TestExportChain(t *testing.T) {
	t.Parallel()
	x := newExportFixture(t)
	ctx := t.Context()
	rid, err := x.st.AddRoaster(ctx, store.Roaster{Name: "roaster A", Location: "town A"})
	if err != nil {
		t.Fatal(err)
	}
	roasted, frozen := store.Date("2026-11-01"), store.Date("2026-11-15")
	c := x.coffee(store.Coffee{Name: "medium roast A", RoasterID: &rid, RoastedOn: &roasted, FirstFrozenOn: &frozen})
	b := x.batch(c, true)
	v1 := simple()
	v1.Dose, v1.DoseVolumeML = "TEST DOSE", f64(62)
	r := x.recipe(b, "cappuccino", v1, dec(1, 8, 0))
	v2 := simple()
	v2.Grind, v2.Note = "2.2", "finer"
	x.version(r, v2, dec(1, 12, 0))
	s1 := x.shot(r, dec(1, 10, 0), store.Reported{Label: "TEST A", SetpointC: f64(92)}, false)
	x.shot(r, dec(2, 10, 0), store.Reported{SetpointC: f64(89)}, false)
	if err := x.st.SetBrewWeights(ctx, s1, nil, f64(44)); err != nil {
		t.Fatal(err)
	}
	if err := x.st.SetNotes(ctx, s1, "a bit sour"); err != nil {
		t.Fatal(err)
	}
	if err := x.st.SetDefault(ctx, &r); err != nil {
		t.Fatal(err)
	}

	doc := x.export(exportFilter{})
	if len(doc.Coffees) != 1 || len(doc.Coffees[0].Batches) != 1 || len(doc.Coffees[0].Batches[0].Recipes) != 1 {
		t.Fatalf("document = %s", marshalled(t, doc))
	}
	co := doc.Coffees[0]
	if co.Name != "medium roast A" || co.Roaster == nil || co.Roaster.Name != "roaster A" || co.Roaster.Location != "town A" ||
		co.AgeAtFreezingDays == nil || *co.AgeAtFreezingDays != 14 || *co.RoastedOn != roasted || *co.FirstFrozenOn != frozen {
		t.Errorf("coffee = %s", marshalled(t, co))
	}
	ba := co.Batches[0]
	if ba.OpenedOn != "2026-11-20" || *ba.FrozenOn != "2026-11-21" || *ba.GramsInG != 18 || ba.Basket != "18 g" ||
		*ba.DosesFrozen != 12 || *ba.DosesLeft != 10 || ba.FinishedAt != nil || ba.PortionedAt == nil {
		t.Errorf("batch = %s", marshalled(t, ba))
	}
	re := ba.Recipes[0]
	if re.Drink != "cappuccino" || !re.IsDefault || len(re.Versions) != 2 {
		t.Fatalf("recipe = %s", marshalled(t, re))
	}
	first, second := re.Versions[0], re.Versions[1]
	if first.Seq != 1 || first.IsCurrent || second.Seq != 2 || !second.IsCurrent {
		t.Errorf("versions are not oldest first with the last one current: %s", marshalled(t, re.Versions))
	}
	if first.RatioOutPerIn == nil || *first.RatioOutPerIn != 2.5 || first.TargetOutG != 45 || first.TemperatureC != 92 ||
		first.Note != "first try" || *first.MachineDose != "TEST DOSE" || *first.MachineDoseVolumeML != 62 || second.Grind != "2.2" {
		t.Errorf("version 1 = %s", marshalled(t, first))
	}
	if len(first.Shots) != 1 || len(second.Shots) != 1 {
		t.Fatalf("shots = %d and %d, want one under each version", len(first.Shots), len(second.Shots))
	}
	sh := first.Shots[0]
	if sh.ID != s1 || !sh.StartedAt.Equal(dec(1, 10, 0)) || sh.Kind != "shot" || *sh.DurationS != 30 || *sh.VolumeML != 40 ||
		*sh.PeakPressureBar != 9 || *sh.GramsInG != 18 || *sh.GramsInSource != "batch" || *sh.GramsOutG != 44 ||
		*sh.RatioOutPerIn != 2.44 || sh.Note != "a bit sour" || sh.Link != "moved" || *sh.Reported.ProfileLabel != "TEST A" {
		t.Errorf("shot 1 = %s", marshalled(t, sh))
	}
	if sh.Deviation.Profile != "unknown" || sh.Deviation.Temperature != "same" {
		t.Errorf("shot 1 deviation = %+v", sh.Deviation)
	}
	if d := second.Shots[0].Deviation; d.Temperature != "differs" {
		t.Errorf("shot 2 deviation = %+v, want the temperature to differ", d)
	}
	if js := marshalled(t, doc); strings.Contains(js, `"curve"`) {
		t.Error("the document has a curve that nobody asked for")
	}
}

func TestExportMissingValues(t *testing.T) {
	t.Parallel()
	x := newExportFixture(t)
	c := x.coffee(store.Coffee{Name: "dark roast B"})
	b := x.batch(c, false)
	r := x.recipe(b, "espresso", simple(), dec(1, 8, 0))
	x.shot(r, dec(1, 10, 0), store.Reported{}, true)
	js := marshalled(t, x.export(exportFilter{}))
	for _, want := range []string{
		`"roaster":null`, `"roasted_on":null`, `"age_at_freezing_days":null`,
		`"grams_in_g":null`, `"doses_frozen":null`, `"doses_left":null`, `"frozen_on":null`, `"portioned_at":null`,
		`"profile_id":null`, `"profile_name":null`, `"machine_dose":null`, `"machine_dose_volume_ml":null`,
		`"volume_ml":null`, `"setpoint_c":null`, `"profile_label":null`, `"grams_in_source":null`, `"grams_out_g":null`,
		`"deviation":{"profile":"unknown","temperature":"unknown"}`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("document lacks %s: %s", want, js)
		}
	}
	if n := strings.Count(js, `"ratio_out_per_in":null`); n != 2 {
		t.Errorf("%d null ratios, want the version's and the shot's: %s", n, js)
	}
}

// A brew that a crash left open is closed at the next start without a
// duration, a peak or a volume. Linked by hand, it must not read as a
// shot of 0 s and 0 bar.
func TestExportCrashClosedShot(t *testing.T) {
	t.Parallel()
	x := newExportFixture(t)
	ctx := t.Context()
	b := x.batch(x.coffee(store.Coffee{Name: "medium roast A"}), true)
	r := x.recipe(b, "espresso", simple(), dec(1, 8, 0))
	id, err := x.st.BeginBrew(ctx, dec(1, 10, 0), store.Reported{})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := x.st.CloseDangling(ctx); err != nil || n != 1 {
		t.Fatalf("CloseDangling = %d, %v", n, err)
	}
	if err := x.st.MoveBrew(ctx, id, &r); err != nil {
		t.Fatal(err)
	}
	sh := x.export(exportFilter{}).Coffees[0].Batches[0].Recipes[0].Versions[0].Shots[0]
	if sh.Kind != "truncated-crash" || sh.DurationS != nil || sh.PeakPressureBar != nil || sh.VolumeML != nil {
		t.Errorf("shot = %s, want duration, peak and volume null", marshalled(t, sh))
	}
	js := marshalled(t, sh)
	for _, want := range []string{`"duration_s":null`, `"peak_pressure_bar":null`, `"volume_ml":null`} {
		if !strings.Contains(js, want) {
			t.Errorf("shot lacks %s: %s", want, js)
		}
	}
}

func TestExportOwnGramsIn(t *testing.T) {
	t.Parallel()
	x := newExportFixture(t)
	b := x.batch(x.coffee(store.Coffee{Name: "medium roast A"}), true)
	r := x.recipe(b, "espresso", simple(), dec(1, 8, 0))
	id := x.shot(r, dec(1, 10, 0), store.Reported{}, false)
	if err := x.st.SetBrewWeights(t.Context(), id, f64(17.5), f64(35)); err != nil {
		t.Fatal(err)
	}
	sh := x.export(exportFilter{}).Coffees[0].Batches[0].Recipes[0].Versions[0].Shots[0]
	if *sh.GramsInG != 17.5 || *sh.GramsInSource != "shot" || *sh.RatioOutPerIn != 2 {
		t.Errorf("shot = %s", marshalled(t, sh))
	}
}

// exportProfiles stores a machine read with two filled slots and returns
// the ids of their profiles.
func exportProfiles(t *testing.T, st *store.Store) (a, b int64) {
	t.Helper()
	slot := func(label string, bar float64) backup.Slot {
		return backup.Slot{Label: label, Profile: backup.Profile{Shot: []backup.Point{{TimeS: f64(30), Bar: f64(bar)}}}}
	}
	m := backup.Machine{Slots: [4]backup.Slot{slot("TEST A", 6), slot("TEST B", 9), {Empty: true}, {Empty: true}}, InUse: 1}
	_, _, ids, err := st.AddMachineRead(m, "3.2", "medewictl", dec(1, 7, 0))
	if err != nil || len(ids) != 2 {
		t.Fatalf("AddMachineRead: ids %v, err %v", ids, err)
	}
	return ids[0], ids[1]
}

func TestExportProfiles(t *testing.T) {
	t.Parallel()
	x := newExportFixture(t)
	pa, pb := exportProfiles(t, x.st)
	bt := x.batch(x.coffee(store.Coffee{Name: "medium roast A"}), true)
	v := simple()
	v.ProfileID = &pa
	r := x.recipe(bt, "espresso", v, dec(1, 8, 0))
	x.shot(r, dec(1, 10, 0), store.Reported{Label: "TEST B", ProfileID: &pb}, false)
	x.shot(r, dec(1, 11, 0), store.Reported{Label: "TEST B", ProfileID: &pb}, false)
	// A second read without slot 1 frees profile A; the recipe must leave
	// it too before it can be archived.
	v2 := simple()
	v2.ProfileID = &pb
	x.version(r, v2, dec(2, 8, 0))
	m := backup.Machine{Slots: [4]backup.Slot{{Empty: true}, {Label: "TEST B", Profile: backup.Profile{Shot: []backup.Point{{TimeS: f64(30), Bar: f64(9)}}}}, {Empty: true}, {Empty: true}}, InUse: 2}
	if _, _, _, err := x.st.AddMachineRead(m, "3.2", "medewictl", dec(2, 9, 0)); err != nil {
		t.Fatal(err)
	}
	at := dec(3, 0, 0)
	if err := x.st.SetProfileArchived(pa, &at); err != nil {
		t.Fatal(err)
	}

	doc := x.export(exportFilter{})
	if len(doc.Profiles) != 2 || doc.Profiles[0].ID != pa || doc.Profiles[1].ID != pb {
		t.Fatalf("profiles = %s, want %d and %d once each", marshalled(t, doc.Profiles), pa, pb)
	}
	a := doc.Profiles[0]
	stored, err := x.st.Profile(pa)
	if err != nil {
		t.Fatal(err)
	}
	if a.ArchivedAt == nil || a.Label != "TEST A" || string(a.Fields) != stored.Fields || a.Origin != stored.Origin {
		t.Errorf("profile A = %s", marshalled(t, a))
	}
	ver := doc.Coffees[0].Batches[0].Recipes[0].Versions[0]
	if *ver.ProfileID != pa || *ver.ProfileName != stored.Name {
		t.Errorf("version = %s", marshalled(t, ver))
	}
	if d := ver.Shots[0].Deviation; d.Profile != "differs" {
		t.Errorf("deviation = %+v, want the profile to differ", d)
	}
}

// exportThree stores two coffees: A with two batches, B with one; each
// batch has one recipe (created on the 1st at 08:00) and one shot at 10:00.
func exportThree(t *testing.T) (x *exportFixture, coffees [2]int64, batches, recipes [3]int64) {
	t.Helper()
	x = newExportFixture(t)
	coffees = [2]int64{x.coffee(store.Coffee{Name: "medium roast A"}), x.coffee(store.Coffee{Name: "dark roast B"})}
	for i, c := range []int64{coffees[0], coffees[0], coffees[1]} {
		batches[i] = x.batch(c, true)
		recipes[i] = x.recipe(batches[i], "espresso", simple(), dec(1, 8, 0))
		x.shot(recipes[i], dec(1, 10, 0), store.Reported{}, false)
	}
	return x, coffees, batches, recipes
}

func TestExportFilters(t *testing.T) {
	t.Parallel()
	x, coffees, batches, recipes := exportThree(t)

	all := x.export(exportFilter{})
	if len(all.Coffees) != 2 || all.Coffees[0].Name != "dark roast B" || len(all.Coffees[1].Batches) != 2 {
		t.Errorf("no filter = %s, want both coffees by name", marshalled(t, all.Coffees))
	}
	byCoffee := x.export(exportFilter{CoffeeID: &coffees[0]})
	if len(byCoffee.Coffees) != 1 || byCoffee.Coffees[0].ID != coffees[0] || len(byCoffee.Coffees[0].Batches) != 2 {
		t.Errorf("coffee filter = %s", marshalled(t, byCoffee.Coffees))
	}
	byBatch := x.export(exportFilter{BatchID: &batches[1]})
	if len(byBatch.Coffees) != 1 || len(byBatch.Coffees[0].Batches) != 1 || byBatch.Coffees[0].Batches[0].ID != batches[1] {
		t.Errorf("batch filter = %s", marshalled(t, byBatch.Coffees))
	}
	byRecipe := x.export(exportFilter{RecipeID: &recipes[2]})
	if len(byRecipe.Coffees) != 1 || byRecipe.Coffees[0].ID != coffees[1] || len(byRecipe.Coffees[0].Batches) != 1 ||
		len(byRecipe.Coffees[0].Batches[0].Recipes) != 1 || byRecipe.Coffees[0].Batches[0].Recipes[0].ID != recipes[2] {
		t.Errorf("recipe filter = %s", marshalled(t, byRecipe.Coffees))
	}

	unknown := int64(99)
	for field, f := range map[string]exportFilter{
		"coffee": {CoffeeID: &unknown}, "batch": {BatchID: &unknown}, "recipe": {RecipeID: &unknown},
	} {
		_, err := buildExport(context.Background(), x.st, f, exportNow)
		var u *unknownIDError
		if !errors.As(err, &u) || u.Field != field {
			t.Errorf("unknown %s: err = %v, want an unknownIDError for it", field, err)
		}
	}
}

func TestExportEmptyBatchKept(t *testing.T) {
	t.Parallel()
	x := newExportFixture(t)
	c := x.coffee(store.Coffee{Name: "medium roast A"})
	x.batch(c, false)
	x.coffee(store.Coffee{Name: "dark roast B"})
	js := marshalled(t, x.export(exportFilter{}))
	if !strings.Contains(js, `"recipes":[]`) || !strings.Contains(js, `"batches":[]`) {
		t.Errorf("without a range empty batches and coffees stay: %s", js)
	}
	since := dec(1, 0, 0)
	if doc := x.export(exportFilter{Since: &since}); len(doc.Coffees) != 0 {
		t.Errorf("with a range they go: %s", marshalled(t, doc.Coffees))
	}
}

func TestExportRange(t *testing.T) {
	t.Parallel()
	x, coffees, _, recipes := exportThree(t)
	ctx := t.Context()
	// Recipe 0: more shots at 11:00 and 12:00. Recipe 1: no more shot, a
	// second version at 11:30. Recipe 2: nothing more.
	x.shot(recipes[0], dec(1, 11, 0), store.Reported{}, false)
	x.shot(recipes[0], dec(1, 12, 0), store.Reported{}, false)
	x.version(recipes[1], simple(), dec(1, 11, 30))
	// One unlinked shot in the range and one before it.
	// The daemon examines every shot when it closes; with no default set
	// these two stay unlinked.
	for _, at := range []time.Time{dec(1, 9, 0), dec(1, 11, 15)} {
		id, err := x.st.BeginBrew(ctx, at, store.Reported{})
		if err != nil {
			t.Fatal(err)
		}
		sum := brew.Summary{StartedAt: at, EndedAt: at.Add(30 * time.Second), Kind: brew.Shot, Normal: brew.Shot}
		if err := x.st.FinishBrew(ctx, id, sum); err != nil {
			t.Fatal(err)
		}
		if link, err := x.st.LinkBrew(ctx, id, at.Add(time.Minute)); err != nil || link != "" {
			t.Fatalf("LinkBrew = %q, %v, want unlinked", link, err)
		}
	}

	since, until := dec(1, 11, 0), dec(1, 12, 0)
	doc := x.export(exportFilter{Since: &since, Until: &until})
	if len(doc.Coffees) != 1 || doc.Coffees[0].ID != coffees[0] || len(doc.Coffees[0].Batches) != 2 {
		t.Fatalf("coffees = %s, want only coffee A with both batches", marshalled(t, doc.Coffees))
	}
	r0 := doc.Coffees[0].Batches[0].Recipes[0]
	// Since is inclusive, until exclusive: the shot of 12:00 is out.
	if r0.ID != recipes[0] || len(r0.Versions) != 1 || len(r0.Versions[0].Shots) != 1 ||
		!r0.Versions[0].Shots[0].StartedAt.Equal(since) {
		t.Errorf("recipe 0 = %s, want the shot of 11:00 only", marshalled(t, r0))
	}
	r1 := doc.Coffees[0].Batches[1].Recipes[0]
	if r1.ID != recipes[1] || len(r1.Versions) != 2 {
		t.Errorf("recipe 1 = %s, want both versions", marshalled(t, r1))
	}
	if js := marshalled(t, r1); strings.Count(js, `"shots":[]`) != 2 {
		t.Errorf("recipe 1 = %s, want no shots", js)
	}
	if doc.ShotsNotLinked != 1 {
		t.Errorf("shots_not_linked = %d, want the one of 11:15", doc.ShotsNotLinked)
	}
	if n := x.export(exportFilter{}).ShotsNotLinked; n != 2 {
		t.Errorf("shots_not_linked without a range = %d, want 2", n)
	}
}

func TestExportCurves(t *testing.T) {
	t.Parallel()
	x := newExportFixture(t)
	b := x.batch(x.coffee(store.Coffee{Name: "medium roast A"}), true)
	r := x.recipe(b, "espresso", simple(), dec(1, 8, 0))
	start := dec(1, 10, 0)
	id := x.shot(r, start, store.Reported{}, false)
	pts := []brew.Sample{
		{At: start, Temp: f64(92.1), Setpoint: f64(92), Pressure: f64(0.4), Flow: f64(0), Heat: f64(12), PressureSP: f64(2), Volume: f64(1), Ticks: f64(2)},
		{At: start.Add(250 * time.Millisecond), Temp: f64(92), Setpoint: f64(92), Flow: f64(1.5), Heat: f64(20)},
	}
	if err := x.st.AddPoints(t.Context(), id, start, pts); err != nil {
		t.Fatal(err)
	}
	doc := x.export(exportFilter{Curves: true})
	cv := doc.Coffees[0].Batches[0].Recipes[0].Versions[0].Shots[0].Curve
	if cv == nil {
		t.Fatal("no curve")
	}
	if got := strings.Join(cv.Columns, ","); got != "t_ms,temperature_c,setpoint_c,pressure_bar,flow_ml_per_s,heater_percent,pressure_setpoint_bar,volume_ml,flow_meter_ticks" {
		t.Errorf("columns = %s", got)
	}
	if js := marshalled(t, cv.Rows); js != `[[0,92.1,92,0.4,0,12,2,1,2],[250,92,92,null,1.5,20,null,null,null]]` {
		t.Errorf("rows = %s", js)
	}
	if !doc.Filter.Curves {
		t.Error("filter.curves is not echoed")
	}
}
