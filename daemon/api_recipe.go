package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strings"

	"github.com/thomasbach-dev/medewi/apijson"
	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/store"
)

func (a *api) recipeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/recipes", serve(a.listRecipes))
	mux.HandleFunc("POST /api/recipes", serve(a.addRecipe))
	mux.HandleFunc("GET /api/recipes/{id}", serve(a.getRecipe))
	mux.HandleFunc("PUT /api/recipes/{id}", serve(a.describeRecipe))
	mux.HandleFunc("POST /api/recipes/{id}/versions", serve(a.addRecipeVersion))
}

// cleanDescription trims a recipe's description and reports whether it may
// be stored: at most maxDescription bytes of text on one line.
func cleanDescription(s string) (string, bool) {
	s = strings.TrimSpace(s)
	return s, validText(s, maxDescription)
}

// describeRecipe replaces the recipe's description ({"description": text};
// the key is required, "" clears) and answers with the recipe.
func (a *api) describeRecipe(w http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var body struct {
		Description *string `json:"description"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	if body.Description == nil {
		return nil, fieldError("description", "required (\"\" clears)")
	}
	text, ok := cleanDescription(*body.Description)
	if !ok {
		return nil, fieldError("description", "at most 80 bytes of text on one line, without control characters")
	}
	ctx, st := r.Context(), a.d.Store()
	if err := st.SetRecipeDescription(ctx, id, text); err != nil {
		return nil, storeError("recipe", "", err)
	}
	rec, err := st.Recipe(ctx, id)
	if err != nil {
		return nil, storeError("recipe", "", err)
	}
	c, err := a.choice(r)
	if err != nil {
		return nil, err
	}
	return toRecipeJSON(rec, c), nil
}

func toVersionJSON(v store.RecipeVersion) apijson.Version {
	return apijson.Version(v)
}

// toRecipeJSON is r with its marks from c.
func toRecipeJSON(r store.Recipe, c store.Choice) apijson.Recipe {
	var ratio *float64
	if x := r.Ratio(); x != nil {
		y := math.Round(*x*100) / 100
		ratio = &y
	}
	out := apijson.Recipe{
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

// check validates b; the error names the first bad field. It does not
// look the profile up: see usableProfile.
func (b versionBody) check() (store.RecipeVersion, error) {
	var v store.RecipeVersion
	if b.TemperatureC == nil || !inRange(*b.TemperatureC, 80, 105) {
		return v, fieldError("temperature_c", "required, want 80 to 105")
	}
	v.TemperatureC = *b.TemperatureC
	var ok bool
	if v.Grind, ok = cleanName(b.Grind); !ok {
		return v, fieldError("grind", "required, at most 100 bytes of text on one line, without control characters")
	}
	if b.TargetOutG == nil || !inRange(*b.TargetOutG, 1, 200) {
		return v, fieldError("target_out_g", "required, want 1 to 200")
	}
	v.TargetOutG = *b.TargetOutG
	if b.DoseVolumeML != nil {
		if !inRange(*b.DoseVolumeML, 1, 999) {
			return v, fieldError("dose_volume_ml", "want 1 to 999")
		}
		v.DoseVolumeML = b.DoseVolumeML
	}
	v.Dose = strings.TrimSpace(b.Dose)
	if !validText(v.Dose, maxName) {
		return v, fieldError("dose", "at most 100 bytes of text on one line, without control characters")
	}
	v.Note = strings.TrimSpace(b.Note)
	if !validText(v.Note, maxText) {
		return v, fieldError("note", "at most 200 bytes of text on one line, without control characters")
	}
	if b.ProfileID == nil || *b.ProfileID <= 0 {
		return v, fieldError("profile_id", "required")
	}
	v.ProfileID = b.ProfileID
	return v, nil
}

// usableProfile returns the profile id; a new version may not name an
// unknown one (404) or an archived one (409).
func (a *api) usableProfile(id int64) (store.Profile, error) {
	p, err := a.d.Store().Profile(id)
	if errors.Is(err, store.ErrNotFound) {
		return p, refuse(http.StatusNotFound, "profile_id: no such profile")
	}
	if err != nil {
		return p, storeError("profile", "", err)
	}
	if p.ArchivedAt != nil {
		return p, refuse(http.StatusConflict, "profile_id: profile #%d is archived", id)
	}
	return p, nil
}

func (a *api) listRecipes(_ http.ResponseWriter, r *http.Request) (any, error) {
	rs, err := a.d.Store().Recipes(r.Context(), r.URL.Query().Get("all") == "1")
	if err != nil {
		return nil, storeError("recipe", "", err)
	}
	c, err := a.choice(r)
	if err != nil {
		return nil, err
	}
	out := make([]apijson.Recipe, 0, len(rs))
	for _, x := range rs {
		out = append(out, toRecipeJSON(x, c))
	}
	return out, nil
}

func (a *api) getRecipe(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	ctx, st := r.Context(), a.d.Store()
	rec, err := st.Recipe(ctx, id)
	if err != nil {
		return nil, storeError("recipe", "", err)
	}
	vs, err := st.RecipeVersions(ctx, id)
	if err != nil {
		return nil, storeError("recipe", "", err)
	}
	c, err := a.choice(r)
	if err != nil {
		return nil, err
	}
	out := apijson.RecipeDetail{Recipe: toRecipeJSON(rec, c), Versions: make([]apijson.Version, 0, len(vs))}
	for _, v := range vs {
		out.Versions = append(out.Versions, toVersionJSON(v))
	}
	return out, nil
}

func (a *api) addRecipe(w http.ResponseWriter, r *http.Request) (any, error) {
	var body struct {
		BatchID int64        `json:"batch_id"`
		DrinkID int64        `json:"drink_id"`
		Version *versionBody `json:"version"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	if body.BatchID <= 0 {
		return nil, fieldError("batch_id", "required")
	}
	if body.DrinkID <= 0 {
		return nil, fieldError("drink_id", "required")
	}
	if body.Version == nil {
		return nil, fieldError("version", "required")
	}
	v, err := body.Version.check()
	if err != nil {
		return nil, err
	}
	ctx, st := r.Context(), a.d.Store()
	b, err := st.Batch(ctx, body.BatchID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, refuse(http.StatusNotFound, "batch_id: no such batch")
	}
	if err != nil {
		return nil, storeError("batch", "", err)
	}
	ds, err := st.Drinks(ctx)
	if err != nil {
		return nil, storeError("drink", "", err)
	}
	found := false
	for _, d := range ds {
		found = found || d.ID == body.DrinkID
	}
	if !found {
		return nil, refuse(http.StatusNotFound, "drink_id: no such drink")
	}
	p, err := a.usableProfile(*v.ProfileID)
	if err != nil {
		return nil, err
	}
	if b.FinishedAt != nil {
		return nil, refuse(http.StatusConflict, msgBatchFinished)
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
		return nil, storeError("recipe", dup, err)
	}
	rec, err := st.Recipe(ctx, id)
	if err != nil {
		return nil, storeError("recipe", "", err)
	}
	c, err := a.choice(r)
	if err != nil {
		return nil, err
	}
	return struct {
		apijson.Recipe
		Warnings []string `json:"warnings,omitempty"`
	}{toRecipeJSON(rec, c), temperatureWarnings(v.TemperatureC, p)}, nil
}

func (a *api) addRecipeVersion(w http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var body versionBody
	if err := decodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	v, err := body.check()
	if err != nil {
		return nil, err
	}
	// The recipe first: an unknown recipe is a 404 whatever the profile.
	if _, err := a.d.Store().Recipe(r.Context(), id); err != nil {
		return nil, storeError("recipe", "", err)
	}
	p, err := a.usableProfile(*v.ProfileID)
	if err != nil {
		return nil, err
	}
	nv, err := a.d.Store().AddRecipeVersion(r.Context(), id, v, a.d.tn.now())
	if err != nil {
		return nil, storeError("recipe", msgBatchFinished, err)
	}
	return struct {
		apijson.Version
		Warnings []string `json:"warnings,omitempty"`
	}{toVersionJSON(nv), temperatureWarnings(nv.TemperatureC, p)}, nil
}
