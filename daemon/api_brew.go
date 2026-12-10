package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/thomasbach-dev/medewi/apijson"
	"github.com/thomasbach-dev/medewi/store"
)

const (
	minGramsOut, maxGramsOut = 1, 200
	msgNoSuchBrew            = "no such brew"
)

func (a *api) brewRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/brews", a.brews)
	mux.HandleFunc("GET /api/brews/{id}", a.brewByID)
	mux.HandleFunc("GET /api/brews/{id}/points", a.points)
	mux.HandleFunc("POST /api/brews/{id}/note", a.note)
	mux.HandleFunc("POST /api/brews/{id}/move", a.moveBrew)
	mux.HandleFunc("PUT /api/brews/{id}/weights", a.brewWeights)
	mux.HandleFunc("DELETE /api/brews/{id}/suggestion", a.dropSuggestion)
}

func matchJSON(m store.Match) string {
	switch m {
	case store.Same:
		return "same"
	case store.Differs:
		return "differs"
	}
	return "unknown"
}

// brewView builds the JSON of brews. It reads what a brew links to from
// the store and keeps it for the next brew: one view serves one request.
type brewView struct {
	ctx      context.Context
	st       *store.Store
	versions map[int64][]store.RecipeVersion // by recipe id
	profiles map[int64]string                // names by profile id
	recipes  map[int64]store.Recipe
}

func newBrewView(ctx context.Context, st *store.Store) *brewView {
	return &brewView{ctx, st, map[int64][]store.RecipeVersion{}, map[int64]string{}, map[int64]store.Recipe{}}
}

// brew returns the JSON of b. On a store error it returns what it built so
// far (the brew's own fields always) and the error.
func (v *brewView) brew(b store.Brew) (apijson.Brew, error) {
	out := apijson.Brew{
		ID: b.ID, StartedAt: b.StartedAt, EndedAt: b.EndedAt, Kind: b.Kind, DurationS: b.DurationS,
		PeakBar: b.PeakBar, VolumeML: b.VolumeML, Notes: b.Notes, Link: b.Link,
		Reported:  apijson.Reported{Label: b.Reported.Label, SetpointC: b.Reported.SetpointC, ProfileID: b.Reported.ProfileID},
		GramsInG:  b.GramsInG,
		GramsOutG: b.GramsOutG,
	}
	if id := b.Reported.ProfileID; id != nil {
		name, err := v.profileName(*id)
		if err != nil {
			return out, err
		}
		out.Reported.ProfileName = name
	}
	if b.VersionID != nil && b.RecipeID != nil {
		out.Recipe = &apijson.BrewRecipe{
			RecipeID: *b.RecipeID, VersionID: *b.VersionID, VersionSeq: b.VersionSeq,
			CoffeeName: b.CoffeeName, DrinkName: b.DrinkName, BatchGramsInG: b.BatchGramsInG,
		}
		ver, err := v.version(*b.RecipeID, *b.VersionID)
		if err != nil {
			return out, err
		}
		d := store.Compare(b.Reported, ver)
		out.Deviation = &apijson.Deviation{
			Profile: matchJSON(d.Profile), Temperature: matchJSON(d.Temperature),
			Says: apijson.Says{
				ProfileID: ver.ProfileID, ProfileName: ver.ProfileName, ProfileLabel: ver.ProfileLabel,
				TemperatureC: ver.TemperatureC, Dose: ver.Dose, DoseVolumeML: ver.DoseVolumeML,
			},
		}
	}
	if id := b.SuggestedRecipeID; id != nil {
		r, err := v.recipe(*id)
		if err != nil {
			return out, err
		}
		out.Suggestion = &apijson.Suggestion{RecipeID: r.ID, CoffeeName: r.CoffeeName, DrinkName: r.DrinkName}
	}
	return out, nil
}

func (v *brewView) profileName(id int64) (string, error) {
	if n, ok := v.profiles[id]; ok {
		return n, nil
	}
	p, err := v.st.Profile(id)
	if err != nil {
		return "", err
	}
	v.profiles[id] = p.Name
	return p.Name, nil
}

func (v *brewView) version(recipeID, versionID int64) (store.RecipeVersion, error) {
	vs, ok := v.versions[recipeID]
	if !ok {
		var err error
		if vs, err = v.st.RecipeVersions(v.ctx, recipeID); err != nil {
			return store.RecipeVersion{}, err
		}
		v.versions[recipeID] = vs
	}
	for _, x := range vs {
		if x.ID == versionID {
			return x, nil
		}
	}
	return store.RecipeVersion{}, store.ErrNotFound
}

func (v *brewView) recipe(id int64) (store.Recipe, error) {
	if r, ok := v.recipes[id]; ok {
		return r, nil
	}
	r, err := v.st.Recipe(v.ctx, id)
	if err != nil {
		return store.Recipe{}, err
	}
	v.recipes[id] = r
	return r, nil
}

// timeParam parses an optional RFC 3339 query parameter.
func timeParam(w http.ResponseWriter, r *http.Request, name string) (*time.Time, bool) {
	s := r.URL.Query().Get(name)
	if s == "" {
		return nil, true
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		writeErr(w, http.StatusBadRequest, errors.New(name+": want an RFC 3339 time"))
		return nil, false
	}
	return &t, true
}

func (a *api) brews(w http.ResponseWriter, r *http.Request) {
	limit := defaultBrewLimit
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxBrewLimit {
			writeErr(w, http.StatusBadRequest, errors.New("limit must be an integer from 1 to 500"))
			return
		}
		limit = n
	}
	since, ok := timeParam(w, r, "since")
	if !ok {
		return
	}
	until, ok := timeParam(w, r, "until")
	if !ok {
		return
	}
	bs, err := a.d.Store().BrewsBetween(r.Context(), since, until, limit)
	if err != nil {
		slog.Warn("api: list brews", "err", err)
		writeErr(w, http.StatusInternalServerError, errors.New("store error"))
		return
	}
	view := newBrewView(r.Context(), a.d.Store())
	out := make([]apijson.Brew, len(bs))
	for i, b := range bs {
		if out[i], err = view.brew(b); err != nil {
			storeFail(w, "brew", "", err)
			return
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// brewPathID reads the {id} of a brew route. Like the older brew routes, an
// id that is not a positive number is an unknown brew.
func brewPathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusNotFound, errors.New(msgNoSuchBrew))
		return 0, false
	}
	return id, true
}

// brewByID answers one brew.
func (a *api) brewByID(w http.ResponseWriter, r *http.Request) {
	if id, ok := brewPathID(w, r); ok {
		a.sendBrew(w, r, id)
	}
}

// changed answers a brew the barista has just changed. If it is the last
// brew, the status follows the change.
func (a *api) changed(w http.ResponseWriter, r *http.Request, id int64) {
	a.d.refreshLastBrew(r.Context())
	a.sendBrew(w, r, id)
}

// sendBrew answers with the stored brew id.
func (a *api) sendBrew(w http.ResponseWriter, r *http.Request, id int64) {
	b, err := a.d.Store().Brew(r.Context(), id)
	if err != nil {
		storeFail(w, "brew", "", err)
		return
	}
	out, err := newBrewView(r.Context(), a.d.Store()).brew(b)
	if err != nil {
		storeFail(w, "brew", "", err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// moveBrew links a brew to a recipe, unlinks it, or moves it to its
// suggestion. The body is {"recipe_id": n}, {"recipe_id": null} or
// {"suggested": true}.
func (a *api) moveBrew(w http.ResponseWriter, r *http.Request) {
	id, ok := brewPathID(w, r)
	if !ok {
		return
	}
	var body struct {
		RecipeID  json.RawMessage `json:"recipe_id"` // nil when left out
		Suggested bool            `json:"suggested"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	ctx, st := r.Context(), a.d.Store()
	var target *int64
	switch {
	case body.Suggested && body.RecipeID != nil:
		fieldErr(w, "suggested", "give either suggested or recipe_id")
		return
	case body.Suggested:
		b, err := st.Brew(ctx, id)
		if err != nil {
			storeFail(w, "brew", "", err)
			return
		}
		if b.SuggestedRecipeID == nil {
			writeErr(w, http.StatusConflict, errors.New("the brew has no suggestion"))
			return
		}
		target = b.SuggestedRecipeID
	case body.RecipeID == nil:
		fieldErr(w, "recipe_id", "required (null unlinks), or give \"suggested\": true")
		return
	default:
		if target, ok = recipeIDField(w, body.RecipeID); !ok {
			return
		}
	}
	err := st.MoveBrew(ctx, id, target)
	switch {
	case err == nil:
		a.changed(w, r, id)
	case errors.Is(err, store.ErrNotFound) && strings.HasPrefix(err.Error(), "recipe_id:"):
		writeErr(w, http.StatusNotFound, errors.New("recipe_id: no such recipe"))
	case errors.Is(err, store.ErrConflict):
		brewConflict(w, r, st, id)
	default:
		storeFail(w, "brew", "", err)
	}
}

// brewConflict answers the ErrConflict of MoveBrew and SetBrewWeights,
// which refuse an open brew and a flush.
func brewConflict(w http.ResponseWriter, r *http.Request, st *store.Store, id int64) {
	msg := "a flush belongs to no recipe"
	if b, err := st.Brew(r.Context(), id); err == nil && b.EndedAt == nil {
		msg = "the brew is still open"
	}
	writeErr(w, http.StatusConflict, errors.New(msg))
}

// brewWeights replaces a brew's grams in and out; a left-out or null
// weight is cleared.
func (a *api) brewWeights(w http.ResponseWriter, r *http.Request) {
	id, ok := brewPathID(w, r)
	if !ok {
		return
	}
	var body struct {
		GramsInG  *float64 `json:"grams_in_g"`
		GramsOutG *float64 `json:"grams_out_g"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.GramsInG != nil && !inRange(*body.GramsInG, minGrams, maxGrams) {
		fieldErr(w, "grams_in_g", "want 1 to 40 or null")
		return
	}
	if body.GramsOutG != nil && !inRange(*body.GramsOutG, minGramsOut, maxGramsOut) {
		fieldErr(w, "grams_out_g", "want 1 to 200 or null")
		return
	}
	err := a.d.Store().SetBrewWeights(r.Context(), id, body.GramsInG, body.GramsOutG)
	if errors.Is(err, store.ErrConflict) {
		brewConflict(w, r, a.d.Store(), id)
		return
	}
	if err != nil {
		storeFail(w, "brew", "", err)
		return
	}
	a.changed(w, r, id)
}

// dropSuggestion clears a brew's suggestion; a brew without one is fine.
func (a *api) dropSuggestion(w http.ResponseWriter, r *http.Request) {
	id, ok := brewPathID(w, r)
	if !ok {
		return
	}
	if err := a.d.Store().DropSuggestion(r.Context(), id); err != nil {
		storeFail(w, "brew", "", err)
		return
	}
	a.changed(w, r, id)
}
