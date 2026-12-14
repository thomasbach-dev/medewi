package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/thomasbach-dev/medewi/brew"
	"github.com/thomasbach-dev/medewi/store"
)

// exportFormat marks the document's shape; a change that breaks a reader
// gets a new number.
const exportFormat = "medewi-export/1"

// exportAbout explains the document to a reader without the schema.
const exportAbout = "One coffee is one bag. A batch is one portioning of it into frozen doses. " +
	"A recipe is one drink from one batch; a change after tasting adds a version, and no version is ever edited. " +
	"A recipe's description is the barista's one line on how the drink tastes; it may be empty. " +
	"Each shot sits under the version it is linked to. Field names carry their units. null means not known. " +
	"A profile is referred to by profile_id and listed once under profiles; its fields are what the machine held in the slot. " +
	"deviation compares what the machine reported at pump start with the version: same, differs or unknown."

// exportColumns names the values of a curve row, in order.
// The last three came later and are null for older shots.
var exportColumns = []string{
	"t_ms", "temperature_c", "setpoint_c", "pressure_bar", "flow_ml_per_s", "heater_percent",
	"pressure_setpoint_bar", "volume_ml", "flow_meter_ticks",
}

// exportFilter limits an export. At most one of the ids is set. Since is
// inclusive, Until exclusive; they limit the shots, and a recipe with neither a
// shot nor a new version in the range is left out.
type exportFilter struct {
	CoffeeID *int64     `json:"coffee_id"`
	BatchID  *int64     `json:"batch_id"`
	RecipeID *int64     `json:"recipe_id"`
	Since    *time.Time `json:"since"`
	Until    *time.Time `json:"until"`
	Curves   bool       `json:"curves"`
}

func (f exportFilter) ranged() bool { return f.Since != nil || f.Until != nil }

func (f exportFilter) inRange(t time.Time) bool {
	return (f.Since == nil || !t.Before(*f.Since)) && (f.Until == nil || t.Before(*f.Until))
}

// unknownIDError says the filter names a record that does not exist.
type unknownIDError struct{ Field string }

func (e *unknownIDError) Error() string { return fmt.Sprintf("%s: no such %s", e.Field, e.Field) }

type exportDoc struct {
	Format         string          `json:"format"`
	ExportedAt     time.Time       `json:"exported_at"`
	About          string          `json:"about"`
	Filter         exportFilter    `json:"filter"`
	ShotsNotLinked int             `json:"shots_not_linked"`
	Coffees        []exportCoffee  `json:"coffees"`
	Profiles       []exportProfile `json:"profiles"`
}

type exportRoaster struct {
	Name     string `json:"name"`
	Location string `json:"location"`
	Website  string `json:"website"`
	Notes    string `json:"notes"`
}

type exportCoffee struct {
	ID                int64          `json:"id"`
	Name              string         `json:"name"`
	Roaster           *exportRoaster `json:"roaster"`
	RoastedOn         *store.Date    `json:"roasted_on"`
	FirstFrozenOn     *store.Date    `json:"first_frozen_on"`
	AgeAtFreezingDays *int           `json:"age_at_freezing_days"`
	Notes             string         `json:"notes"`
	Batches           []exportBatch  `json:"batches"`
}

type exportBatch struct {
	ID              int64          `json:"id"`
	OpenedOn        store.Date     `json:"opened_on"`
	FrozenOn        *store.Date    `json:"frozen_on"`
	PortionedAt     *time.Time     `json:"portioned_at"`
	GramsInG        *float64       `json:"grams_in_g"`
	Basket          string         `json:"basket"`
	DosesFrozen     *int           `json:"doses_frozen"`
	DosesCorrection int            `json:"doses_correction"`
	DosesLeft       *int           `json:"doses_left"`
	FinishedAt      *time.Time     `json:"finished_at"`
	Recipes         []exportRecipe `json:"recipes"`
}

type exportRecipe struct {
	ID    int64  `json:"id"`
	Drink string `json:"drink"`
	// Description is the barista's line on the drink; "" when not given.
	Description string          `json:"description"`
	CreatedAt   time.Time       `json:"created_at"`
	IsDefault   bool            `json:"is_default"`
	Versions    []exportVersion `json:"versions"`
}

type exportVersion struct {
	ID                  int64        `json:"id"`
	Seq                 int          `json:"seq"`
	CreatedAt           time.Time    `json:"created_at"`
	IsCurrent           bool         `json:"is_current"`
	ProfileID           *int64       `json:"profile_id"`
	ProfileName         *string      `json:"profile_name"`
	TemperatureC        float64      `json:"temperature_c"`
	Grind               string       `json:"grind"`
	TargetOutG          float64      `json:"target_out_g"`
	RatioOutPerIn       *float64     `json:"ratio_out_per_in"`
	MachineDose         *string      `json:"machine_dose"`
	MachineDoseVolumeML *float64     `json:"machine_dose_volume_ml"`
	Note                string       `json:"note"`
	Shots               []exportShot `json:"shots"`
}

type exportShot struct {
	ID              int64           `json:"id"`
	StartedAt       time.Time       `json:"started_at"`
	Kind            string          `json:"kind"`
	DurationS       *float64        `json:"duration_s"` // null for a brew a crash closed
	VolumeML        *float64        `json:"volume_ml"`
	PeakPressureBar *float64        `json:"peak_pressure_bar"`
	GramsInG        *float64        `json:"grams_in_g"`
	GramsInSource   *string         `json:"grams_in_source"` // "shot", "batch" or null
	GramsOutG       *float64        `json:"grams_out_g"`
	RatioOutPerIn   *float64        `json:"ratio_out_per_in"`
	Note            string          `json:"note"`
	Link            string          `json:"link"`
	Reported        exportReported  `json:"reported"`
	Deviation       exportDeviation `json:"deviation"`
	Curve           *exportCurve    `json:"curve,omitempty"`
}

type exportReported struct {
	ProfileLabel *string  `json:"profile_label"`
	SetpointC    *float64 `json:"setpoint_c"`
	ProfileID    *int64   `json:"profile_id"`
}

type exportDeviation struct {
	Profile     string `json:"profile"`
	Temperature string `json:"temperature"`
}

type exportCurve struct {
	Columns []string     `json:"columns"`
	Rows    [][]*float64 `json:"rows"`
}

type exportProfile struct {
	ID         int64           `json:"id"`
	Name       string          `json:"name"`
	Label      string          `json:"label"`
	Origin     string          `json:"origin"`
	CreatedAt  time.Time       `json:"created_at"`
	ArchivedAt *time.Time      `json:"archived_at"`
	MadeFromID *int64          `json:"made_from_id"`
	Fields     json.RawMessage `json:"fields"`
}

// textOrNull is nil for "": a name that was not given.
func textOrNull(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// ratio is out per in, rounded to 2 decimals; nil without both.
func ratio(out, in *float64) *float64 {
	if out == nil || in == nil || *in == 0 {
		return nil
	}
	x := math.Round(*out / *in * 100) / 100
	return &x
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// exportBuild holds what one export read from the store.
type exportBuild struct {
	ctx      context.Context
	st       *store.Store
	f        exportFilter
	shots    map[int64][]store.Brew // linked brews of the range by version id
	profiles map[int64]bool         // ids that a listed version or shot names
}

// buildExport reads the store and returns the document for f. An id in f
// that does not exist gives an *unknownIDError. It writes nothing.
func buildExport(ctx context.Context, st *store.Store, f exportFilter, now time.Time) (exportDoc, error) {
	f.Since, f.Until = utcPtr(f.Since), utcPtr(f.Until)
	doc := exportDoc{
		Format: exportFormat, ExportedAt: now.UTC(), About: exportAbout, Filter: f,
		Coffees: []exportCoffee{}, Profiles: []exportProfile{},
	}
	coffees, err := st.Coffees(ctx)
	if err != nil {
		return doc, err
	}
	roasters, err := st.Roasters(ctx)
	if err != nil {
		return doc, err
	}
	batches, err := st.Batches(ctx, true)
	if err != nil {
		return doc, err
	}
	recipes, err := st.Recipes(ctx, true)
	if err != nil {
		return doc, err
	}
	choice, err := st.Choice(ctx, now)
	if err != nil {
		return doc, err
	}
	brews, err := st.LinkedBrews(ctx, f.Since, f.Until)
	if err != nil {
		return doc, err
	}
	if doc.ShotsNotLinked, err = st.CountUnlinkedShots(ctx, f.Since, f.Until); err != nil {
		return doc, err
	}

	batchByID := map[int64]store.Batch{}
	for _, b := range batches {
		batchByID[b.ID] = b
	}
	if err := f.checkIDs(coffees, batchByID, recipes); err != nil {
		return doc, err
	}
	x := &exportBuild{ctx: ctx, st: st, f: f, shots: map[int64][]store.Brew{}, profiles: map[int64]bool{}}
	for _, b := range brews {
		x.shots[*b.VersionID] = append(x.shots[*b.VersionID], b)
	}

	// Recipes come by coffee name, then drink name: the order inside a
	// batch is the drink's.
	recipesOf := map[int64][]exportRecipe{}
	for _, r := range recipes {
		batch := batchByID[r.BatchID]
		if (f.RecipeID != nil && *f.RecipeID != r.ID) || (f.BatchID != nil && *f.BatchID != r.BatchID) ||
			(f.CoffeeID != nil && *f.CoffeeID != batch.CoffeeID) {
			continue
		}
		er, keep, err := x.recipe(r, batch)
		if err != nil {
			return doc, err
		}
		if !keep {
			continue
		}
		er.IsDefault = choice.DefaultRecipeID != nil && *choice.DefaultRecipeID == r.ID
		recipesOf[r.BatchID] = append(recipesOf[r.BatchID], er)
	}

	// A filter by id keeps only its chain; a range drops what is empty.
	dropEmpty := f.ranged() || f.RecipeID != nil
	sort.SliceStable(batches, func(i, j int) bool {
		if batches[i].OpenedOn != batches[j].OpenedOn {
			return batches[i].OpenedOn < batches[j].OpenedOn
		}
		return batches[i].ID < batches[j].ID
	})
	batchesOf := map[int64][]exportBatch{}
	for _, b := range batches {
		rs := recipesOf[b.ID]
		if (f.BatchID != nil && *f.BatchID != b.ID) || (dropEmpty && len(rs) == 0) {
			continue
		}
		if rs == nil {
			rs = []exportRecipe{}
		}
		batchesOf[b.CoffeeID] = append(batchesOf[b.CoffeeID], exportBatch{
			ID: b.ID, OpenedOn: b.OpenedOn, FrozenOn: b.FrozenOn, PortionedAt: utcPtr(b.PortionedAt),
			GramsInG: b.GramsIn, Basket: b.Basket, DosesFrozen: b.DosesFrozen, DosesCorrection: b.Correction,
			DosesLeft: b.DosesLeft(), FinishedAt: utcPtr(b.FinishedAt), Recipes: rs,
		})
	}

	roasterByID := map[int64]store.Roaster{}
	for _, r := range roasters {
		roasterByID[r.ID] = r
	}
	sort.SliceStable(coffees, func(i, j int) bool { return coffees[i].Name < coffees[j].Name })
	dropEmpty = dropEmpty || f.BatchID != nil
	for _, c := range coffees {
		bs := batchesOf[c.ID]
		if (f.CoffeeID != nil && *f.CoffeeID != c.ID) || (dropEmpty && len(bs) == 0) {
			continue
		}
		if bs == nil {
			bs = []exportBatch{}
		}
		ec := exportCoffee{
			ID: c.ID, Name: c.Name, RoastedOn: c.RoastedOn, FirstFrozenOn: c.FirstFrozenOn,
			AgeAtFreezingDays: c.AgeAtFreezingDays(), Notes: c.Notes, Batches: bs,
		}
		if c.RoasterID != nil {
			r := roasterByID[*c.RoasterID]
			ec.Roaster = &exportRoaster{r.Name, r.Location, r.Website, r.Notes}
		}
		doc.Coffees = append(doc.Coffees, ec)
	}

	// Only the profiles of what is listed: a dropped batch's are not.
	listed := map[int64]bool{}
	for _, c := range doc.Coffees {
		for _, b := range c.Batches {
			for _, r := range b.Recipes {
				for _, v := range r.Versions {
					if v.ProfileID != nil {
						listed[*v.ProfileID] = true
					}
					for _, s := range v.Shots {
						if s.Reported.ProfileID != nil {
							listed[*s.Reported.ProfileID] = true
						}
					}
				}
			}
		}
	}
	ids := make([]int64, 0, len(listed))
	for id := range listed {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		p, err := st.Profile(id)
		if err != nil {
			return doc, fmt.Errorf("profile %d: %w", id, err)
		}
		doc.Profiles = append(doc.Profiles, exportProfile{
			p.ID, p.Name, p.Label, p.Origin, p.CreatedAt.UTC(), utcPtr(p.ArchivedAt), p.MadeFromID, json.RawMessage(p.Fields),
		})
	}
	return doc, nil
}

// checkIDs returns an *unknownIDError for an id of f that does not exist.
func (f exportFilter) checkIDs(coffees []store.Coffee, batches map[int64]store.Batch, recipes []store.Recipe) error {
	if f.CoffeeID != nil {
		found := false
		for _, c := range coffees {
			found = found || c.ID == *f.CoffeeID
		}
		if !found {
			return &unknownIDError{"coffee"}
		}
	}
	if f.BatchID != nil {
		if _, ok := batches[*f.BatchID]; !ok {
			return &unknownIDError{"batch"}
		}
	}
	if f.RecipeID != nil {
		found := false
		for _, r := range recipes {
			found = found || r.ID == *f.RecipeID
		}
		if !found {
			return &unknownIDError{"recipe"}
		}
	}
	return nil
}

// recipe builds r with all its versions, oldest first, and the shots of
// the range under them. keep is false when the filter has a range and
// neither a shot nor a new version of r falls into it.
func (x *exportBuild) recipe(r store.Recipe, batch store.Batch) (out exportRecipe, keep bool, err error) {
	versions, err := x.st.RecipeVersions(x.ctx, r.ID)
	if err != nil {
		return out, false, fmt.Errorf("versions of recipe %d: %w", r.ID, err)
	}
	out = exportRecipe{
		ID: r.ID, Drink: r.DrinkName, Description: r.Description, CreatedAt: r.CreatedAt.UTC(),
		Versions: []exportVersion{},
	}
	keep = !x.f.ranged()
	for i := len(versions) - 1; i >= 0; i-- { // the store lists newest first
		v := versions[i]
		ev := exportVersion{
			ID: v.ID, Seq: v.Seq, CreatedAt: v.CreatedAt.UTC(), IsCurrent: v.ID == r.Current.ID,
			ProfileID: v.ProfileID, ProfileName: textOrNull(v.ProfileName),
			TemperatureC: v.TemperatureC, Grind: v.Grind, TargetOutG: v.TargetOutG,
			RatioOutPerIn: ratio(&v.TargetOutG, batch.GramsIn),
			MachineDose:   textOrNull(v.Dose), MachineDoseVolumeML: v.DoseVolumeML, Note: v.Note,
			Shots: []exportShot{},
		}
		for _, b := range x.shots[v.ID] {
			s, err := x.shot(b, v, batch)
			if err != nil {
				return out, false, err
			}
			ev.Shots = append(ev.Shots, s)
		}
		keep = keep || len(ev.Shots) > 0 || x.f.inRange(v.CreatedAt)
		out.Versions = append(out.Versions, ev)
	}
	return out, keep, nil
}

// shot builds brew b, which is linked to version v of a recipe of batch.
func (x *exportBuild) shot(b store.Brew, v store.RecipeVersion, batch store.Batch) (exportShot, error) {
	d := store.Compare(b.Reported, v)
	s := exportShot{
		ID: b.ID, StartedAt: b.StartedAt.UTC(), Kind: b.Kind, VolumeML: b.VolumeML,
		GramsOutG: b.GramsOutG, Note: b.Notes, Link: b.Link,
		Reported:  exportReported{textOrNull(b.Reported.Label), b.Reported.SetpointC, b.Reported.ProfileID},
		Deviation: exportDeviation{matchJSON(d.Profile), matchJSON(d.Temperature)},
	}
	// A brew that a crash left open was closed without a summary: the
	// store reads its duration and peak as 0, but they are not known.
	if b.Kind != string(brew.TruncatedCrash) {
		s.DurationS, s.PeakPressureBar = &b.DurationS, &b.PeakBar
	}
	switch {
	case b.GramsInG != nil:
		s.GramsInG, s.GramsInSource = b.GramsInG, textOrNull("shot")
	case batch.GramsIn != nil:
		s.GramsInG, s.GramsInSource = batch.GramsIn, textOrNull("batch")
	}
	s.RatioOutPerIn = ratio(s.GramsOutG, s.GramsInG)
	if !x.f.Curves {
		return s, nil
	}
	pts, err := x.st.Points(x.ctx, b.ID)
	if err != nil {
		return s, fmt.Errorf("curve of brew %d: %w", b.ID, err)
	}
	s.Curve = &exportCurve{Columns: exportColumns, Rows: make([][]*float64, len(pts))}
	for i, p := range pts {
		t := float64(p.TMs)
		s.Curve.Rows[i] = []*float64{&t, p.Temp, p.Setpoint, p.Pressure, p.Flow, p.Heat, p.PressureSP, p.Volume, intFloat(p.Ticks)}
	}
	return s, nil
}
