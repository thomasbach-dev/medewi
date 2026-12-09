package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/store"
)

func (a *api) recipeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/recipes", a.listRecipes)
	mux.HandleFunc("POST /api/recipes", a.addRecipe)
	mux.HandleFunc("GET /api/recipes/{id}", a.getRecipe)
	mux.HandleFunc("PUT /api/recipes/{id}", a.describeRecipe)
	mux.HandleFunc("POST /api/recipes/{id}/versions", a.addRecipeVersion)
}

// cleanDescription trims a recipe's description and reports whether it may
// be stored: at most maxDescription bytes of text on one line.
func cleanDescription(s string) (string, bool) {
	s = strings.TrimSpace(s)
	return s, validText(s, maxDescription)
}

// describeRecipe replaces the recipe's description ({"description": text};
// the key is required, "" clears) and answers with the recipe.
func (a *api) describeRecipe(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		Description *string `json:"description"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Description == nil {
		fieldErr(w, "description", "required (\"\" clears)")
		return
	}
	text, ok := cleanDescription(*body.Description)
	if !ok {
		fieldErr(w, "description", "at most 80 bytes of text on one line, without control characters")
		return
	}
	ctx, st := r.Context(), a.d.Store()
	if err := st.SetRecipeDescription(ctx, id, text); err != nil {
		storeFail(w, "recipe", "", err)
		return
	}
	rec, err := st.Recipe(ctx, id)
	if err != nil {
		storeFail(w, "recipe", "", err)
		return
	}
	c, ok := a.choice(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, toRecipeJSON(rec, c))
}

type versionJSON struct {
	ID           int64     `json:"id"`
	Seq          int       `json:"seq"`
	CreatedAt    time.Time `json:"created_at"`
	TemperatureC float64   `json:"temperature_c"`
	Grind        string    `json:"grind"`
	TargetOutG   float64   `json:"target_out_g"`
	Dose         string    `json:"dose"`
	DoseVolumeML *float64  `json:"dose_volume_ml"`
	Note         string    `json:"note"`
	ProfileID    *int64    `json:"profile_id"`
	ProfileName  string    `json:"profile_name"`
	ProfileLabel string    `json:"profile_label"`
}

func toVersionJSON(v store.RecipeVersion) versionJSON {
	return versionJSON(v)
}

type recipeJSON struct {
	ID            int64       `json:"id"`
	BatchID       int64       `json:"batch_id"`
	DrinkID       int64       `json:"drink_id"`
	CoffeeName    string      `json:"coffee_name"`
	DrinkName     string      `json:"drink_name"`
	GramsIn       *float64    `json:"grams_in"`
	DosesLeft     *int        `json:"doses_left"`
	BatchFinished bool        `json:"batch_finished"`
	CreatedAt     time.Time   `json:"created_at"`
	Ratio         *float64    `json:"ratio"`
	Current       versionJSON `json:"current"`
	Default       bool        `json:"default"`
	Next          bool        `json:"next"`
	NextUntil     *time.Time  `json:"next_until"` // null unless next
	// Description is the barista's line on the drink; "" when not given.
	Description string `json:"description"`
}

// toRecipeJSON is r with its marks from c.
func toRecipeJSON(r store.Recipe, c store.Choice) recipeJSON {
	var ratio *float64
	if x := r.Ratio(); x != nil {
		y := math.Round(*x*100) / 100
		ratio = &y
	}
	out := recipeJSON{
		ID: r.ID, BatchID: r.BatchID, DrinkID: r.DrinkID, CoffeeName: r.CoffeeName, DrinkName: r.DrinkName,
		GramsIn: r.GramsIn, DosesLeft: r.DosesLeft, BatchFinished: r.BatchFinished, CreatedAt: r.CreatedAt,
		Ratio: ratio, Current: toVersionJSON(r.Current),
		Default: c.DefaultRecipeID != nil && *c.DefaultRecipeID == r.ID,
		Next:    c.NextRecipeID != nil && *c.NextRecipeID == r.ID,

		Description: r.Description,
	}
	if out.Next {
		out.NextUntil = c.NextUntil()
	}
	return out
}

// temperatureWarnings warns when p sets its own PID 1 setpoint more than
// the tolerance away from tempC; nil when it does not.
func temperatureWarnings(tempC float64, p store.Profile) []string {
	var f backup.Profile
	if err := json.Unmarshal([]byte(p.Fields), &f); err != nil {
		slog.Warn("api: profile fields", "id", p.ID, "err", err)
		return nil
	}
	// The epsilon keeps a gap of exactly the tolerance from float noise,
	// as in store.Compare.
	if f.PID1C == nil || math.Abs(*f.PID1C-tempC) <= store.TemperatureTolerance+1e-9 {
		return nil
	}
	return []string{fmt.Sprintf("temperature_c: %.1f °C, but profile %q sets %.1f °C", tempC, p.Name, *f.PID1C)}
}

// versionBody is a version as sent; the numbers are pointers to tell a
// left-out field from a 0.
type versionBody struct {
	TemperatureC *float64 `json:"temperature_c"`
	Grind        string   `json:"grind"`
	TargetOutG   *float64 `json:"target_out_g"`
	Dose         string   `json:"dose"`
	DoseVolumeML *float64 `json:"dose_volume_ml"`
	Note         string   `json:"note"`
	ProfileID    *int64   `json:"profile_id"`
}

// check validates b and answers a 400 naming the first bad field. It does
// not look the profile up: see profileOK.
func (b versionBody) check(w http.ResponseWriter) (store.RecipeVersion, bool) {
	var v store.RecipeVersion
	if b.TemperatureC == nil || !inRange(*b.TemperatureC, 80, 105) {
		fieldErr(w, "temperature_c", "required, want 80 to 105")
		return v, false
	}
	v.TemperatureC = *b.TemperatureC
	var ok bool
	if v.Grind, ok = cleanName(b.Grind); !ok {
		fieldErr(w, "grind", "required, at most 100 bytes of text on one line, without control characters")
		return v, false
	}
	if b.TargetOutG == nil || !inRange(*b.TargetOutG, 1, 200) {
		fieldErr(w, "target_out_g", "required, want 1 to 200")
		return v, false
	}
	v.TargetOutG = *b.TargetOutG
	if b.DoseVolumeML != nil {
		if !inRange(*b.DoseVolumeML, 1, 999) {
			fieldErr(w, "dose_volume_ml", "want 1 to 999")
			return v, false
		}
		v.DoseVolumeML = b.DoseVolumeML
	}
	v.Dose = strings.TrimSpace(b.Dose)
	if !validText(v.Dose, maxName) {
		fieldErr(w, "dose", "at most 100 bytes of text on one line, without control characters")
		return v, false
	}
	v.Note = strings.TrimSpace(b.Note)
	if !validText(v.Note, maxText) {
		fieldErr(w, "note", "at most 200 bytes of text on one line, without control characters")
		return v, false
	}
	if b.ProfileID == nil || *b.ProfileID <= 0 {
		fieldErr(w, "profile_id", "required")
		return v, false
	}
	v.ProfileID = b.ProfileID
	return v, true
}

// profileOK answers a 404 for an unknown profile and a 409 for an archived
// one; a new version may not name either. It returns the profile.
func (a *api) profileOK(w http.ResponseWriter, id int64) (store.Profile, bool) {
	p, err := a.d.Store().Profile(id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, errors.New("profile_id: no such profile"))
		return p, false
	}
	if err != nil {
		storeFail(w, "profile", "", err)
		return p, false
	}
	if p.ArchivedAt != nil {
		writeErr(w, http.StatusConflict, fmt.Errorf("profile_id: profile #%d is archived", id))
		return p, false
	}
	return p, true
}

func (a *api) listRecipes(w http.ResponseWriter, r *http.Request) {
	rs, err := a.d.Store().Recipes(r.Context(), r.URL.Query().Get("all") == "1")
	if err != nil {
		storeFail(w, "recipe", "", err)
		return
	}
	c, ok := a.choice(w, r)
	if !ok {
		return
	}
	out := make([]recipeJSON, 0, len(rs))
	for _, x := range rs {
		out = append(out, toRecipeJSON(x, c))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *api) getRecipe(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx, st := r.Context(), a.d.Store()
	rec, err := st.Recipe(ctx, id)
	if err != nil {
		storeFail(w, "recipe", "", err)
		return
	}
	vs, err := st.RecipeVersions(ctx, id)
	if err != nil {
		storeFail(w, "recipe", "", err)
		return
	}
	c, ok := a.choice(w, r)
	if !ok {
		return
	}
	out := struct {
		recipeJSON
		Versions []versionJSON `json:"versions"`
	}{toRecipeJSON(rec, c), make([]versionJSON, 0, len(vs))}
	for _, v := range vs {
		out.Versions = append(out.Versions, toVersionJSON(v))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *api) addRecipe(w http.ResponseWriter, r *http.Request) {
	var body struct {
		BatchID int64        `json:"batch_id"`
		DrinkID int64        `json:"drink_id"`
		Version *versionBody `json:"version"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.BatchID <= 0 {
		fieldErr(w, "batch_id", "required")
		return
	}
	if body.DrinkID <= 0 {
		fieldErr(w, "drink_id", "required")
		return
	}
	if body.Version == nil {
		fieldErr(w, "version", "required")
		return
	}
	v, ok := body.Version.check(w)
	if !ok {
		return
	}
	ctx, st := r.Context(), a.d.Store()
	b, err := st.Batch(ctx, body.BatchID)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, errors.New("batch_id: no such batch"))
		return
	}
	if err != nil {
		storeFail(w, "batch", "", err)
		return
	}
	ds, err := st.Drinks(ctx)
	if err != nil {
		storeFail(w, "drink", "", err)
		return
	}
	found := false
	for _, d := range ds {
		found = found || d.ID == body.DrinkID
	}
	if !found {
		writeErr(w, http.StatusNotFound, errors.New("drink_id: no such drink"))
		return
	}
	p, ok := a.profileOK(w, *v.ProfileID)
	if !ok {
		return
	}
	if b.FinishedAt != nil {
		writeErr(w, http.StatusConflict, errors.New(msgBatchFinished))
		return
	}
	id, err := st.AddRecipe(ctx, body.BatchID, body.DrinkID, v, a.d.tn.now())
	if err != nil {
		dup := ""
		if errors.Is(err, store.ErrConflict) {
			if rs, lerr := st.Recipes(ctx, true); lerr == nil {
				for _, x := range rs {
					if x.BatchID == body.BatchID && x.DrinkID == body.DrinkID {
						dup = fmt.Sprintf("this batch has a recipe for this drink already (recipe %d)", x.ID)
					}
				}
			}
		}
		storeFail(w, "recipe", dup, err)
		return
	}
	rec, err := st.Recipe(ctx, id)
	if err != nil {
		storeFail(w, "recipe", "", err)
		return
	}
	c, ok := a.choice(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, struct {
		recipeJSON
		Warnings []string `json:"warnings,omitempty"`
	}{toRecipeJSON(rec, c), temperatureWarnings(v.TemperatureC, p)})
}

func (a *api) addRecipeVersion(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body versionBody
	if !decodeJSON(w, r, &body) {
		return
	}
	v, ok := body.check(w)
	if !ok {
		return
	}
	// The recipe first: an unknown recipe is a 404 whatever the profile.
	if _, err := a.d.Store().Recipe(r.Context(), id); err != nil {
		storeFail(w, "recipe", "", err)
		return
	}
	p, ok := a.profileOK(w, *v.ProfileID)
	if !ok {
		return
	}
	nv, err := a.d.Store().AddRecipeVersion(r.Context(), id, v, a.d.tn.now())
	if err != nil {
		storeFail(w, "recipe", msgBatchFinished, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		versionJSON
		Warnings []string `json:"warnings,omitempty"`
	}{toVersionJSON(nv), temperatureWarnings(nv.TemperatureC, p)})
}
