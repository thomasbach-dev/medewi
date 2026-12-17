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
	mux.HandleFunc("GET /api/brews", serve(a.brews))
	mux.HandleFunc("GET /api/brews/{id}", serve(a.brewByID))
	mux.HandleFunc("GET /api/brews/{id}/points", a.points)
	mux.HandleFunc("POST /api/brews/{id}/note", serve(a.note))
	mux.HandleFunc("POST /api/brews/{id}/move", serve(a.moveBrew))
	mux.HandleFunc("PUT /api/brews/{id}/weights", serve(a.brewWeights))
	mux.HandleFunc("DELETE /api/brews/{id}/suggestion", serve(a.dropSuggestion))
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
func timeParam(r *http.Request, name string) (*time.Time, error) {
	s := r.URL.Query().Get(name)
	if s == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return nil, refuse(http.StatusBadRequest, "%s: want an RFC 3339 time", name)
	}
	return &t, nil
}

func (a *api) brews(_ http.ResponseWriter, r *http.Request) (any, error) {
	limit := defaultBrewLimit
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxBrewLimit {
			return nil, refuse(http.StatusBadRequest, "limit must be an integer from 1 to 500")
		}
		limit = n
	}
	since, err := timeParam(r, "since")
	if err != nil {
		return nil, err
	}
	until, err := timeParam(r, "until")
	if err != nil {
		return nil, err
	}
	noFlush := false
	switch v := r.URL.Query().Get("exclude"); v {
	case "":
	case "flush":
		noFlush = true
	default:
		return nil, refuse(http.StatusBadRequest, "exclude must be flush")
	}
	bs, err := a.d.Store().BrewsListed(r.Context(), since, until, limit, noFlush)
	if err != nil {
		slog.Warn("api: list brews", "err", err)
		return nil, refuse(http.StatusInternalServerError, "store error")
	}
	view := newBrewView(r.Context(), a.d.Store())
	out := make([]apijson.Brew, len(bs))
	for i, b := range bs {
		if out[i], err = view.brew(b); err != nil {
			return nil, storeError("brew", "", err)
		}
	}
	return out, nil
}

// brewPathID reads the {id} of a brew route. Like the older brew routes, an
// id that is not a positive number is an unknown brew.
func brewPathID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, refuse(http.StatusNotFound, msgNoSuchBrew)
	}
	return id, nil
}

// brewByID answers one brew.
func (a *api) brewByID(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := brewPathID(r)
	if err != nil {
		return nil, err
	}
	return a.brew(r, id)
}

// changed is a brew the barista has just changed. If it is the last brew,
// the status follows the change.
func (a *api) changed(r *http.Request, id int64) (any, error) {
	a.d.refreshLastBrew(r.Context())
	return a.brew(r, id)
}

// brew is the stored brew id, as the API sends it.
func (a *api) brew(r *http.Request, id int64) (any, error) {
	b, err := a.d.Store().Brew(r.Context(), id)
	if err != nil {
		return nil, storeError("brew", "", err)
	}
	out, err := newBrewView(r.Context(), a.d.Store()).brew(b)
	if err != nil {
		return nil, storeError("brew", "", err)
	}
	return out, nil
}

// moveBrew links a brew to a recipe, unlinks it, or moves it to its
// suggestion. The body is {"recipe_id": n}, {"recipe_id": null} or
// {"suggested": true}.
func (a *api) moveBrew(w http.ResponseWriter, r *http.Request) (any, error) {
	id, err := brewPathID(r)
	if err != nil {
		return nil, err
	}
	var body struct {
		RecipeID  json.RawMessage `json:"recipe_id"` // nil when left out
		Suggested bool            `json:"suggested"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	ctx, st := r.Context(), a.d.Store()
	var target *int64
	switch {
	case body.Suggested && body.RecipeID != nil:
		return nil, fieldError("suggested", "give either suggested or recipe_id")
	case body.Suggested:
		b, err := st.Brew(ctx, id)
		if err != nil {
			return nil, storeError("brew", "", err)
		}
		if b.SuggestedRecipeID == nil {
			return nil, refuse(http.StatusConflict, "the brew has no suggestion")
		}
		target = b.SuggestedRecipeID
	case body.RecipeID == nil:
		return nil, fieldError("recipe_id", "required (null unlinks), or give \"suggested\": true")
	default:
		if target, err = recipeIDField(body.RecipeID); err != nil {
			return nil, err
		}
	}
	err = st.MoveBrew(ctx, id, target)
	switch {
	case err == nil:
		return a.changed(r, id)
	case errors.Is(err, store.ErrNotFound) && strings.HasPrefix(err.Error(), "recipe_id:"):
		return nil, refuse(http.StatusNotFound, "recipe_id: no such recipe")
	case errors.Is(err, store.ErrConflict):
		return nil, brewConflict(r, st, id)
	default:
		return nil, storeError("brew", "", err)
	}
}

// brewConflict is the refusal for the ErrConflict of MoveBrew and
// SetBrewWeights, which refuse an open brew and a flush.
func brewConflict(r *http.Request, st *store.Store, id int64) error {
	msg := "a flush belongs to no recipe"
	if b, err := st.Brew(r.Context(), id); err == nil && b.EndedAt == nil {
		msg = "the brew is still open"
	}
	return refuse(http.StatusConflict, "%s", msg)
}

// brewWeights replaces a brew's grams in and out; a left-out or null
// weight is cleared.
func (a *api) brewWeights(w http.ResponseWriter, r *http.Request) (any, error) {
	id, err := brewPathID(r)
	if err != nil {
		return nil, err
	}
	var body struct {
		GramsInG  *float64 `json:"grams_in_g"`
		GramsOutG *float64 `json:"grams_out_g"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	if body.GramsInG != nil && !inRange(*body.GramsInG, minGrams, maxGrams) {
		return nil, fieldError("grams_in_g", "want 1 to 40 or null")
	}
	if body.GramsOutG != nil && !inRange(*body.GramsOutG, minGramsOut, maxGramsOut) {
		return nil, fieldError("grams_out_g", "want 1 to 200 or null")
	}
	err = a.d.Store().SetBrewWeights(r.Context(), id, body.GramsInG, body.GramsOutG)
	if errors.Is(err, store.ErrConflict) {
		return nil, brewConflict(r, a.d.Store(), id)
	}
	if err != nil {
		return nil, storeError("brew", "", err)
	}
	return a.changed(r, id)
}

// dropSuggestion clears a brew's suggestion; a brew without one is fine.
func (a *api) dropSuggestion(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := brewPathID(r)
	if err != nil {
		return nil, err
	}
	if err := a.d.Store().DropSuggestion(r.Context(), id); err != nil {
		return nil, storeError("brew", "", err)
	}
	return a.changed(r, id)
}
