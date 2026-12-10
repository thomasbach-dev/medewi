package daemon

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/thomasbach-dev/medewi/apijson"
	"github.com/thomasbach-dev/medewi/store"
)

func (a *api) choiceRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/choice", serve(a.getChoice))
	mux.HandleFunc("PUT /api/choice/default", serve(func(w http.ResponseWriter, r *http.Request) (any, error) {
		return a.setChoice(w, r, func(id *int64) error { return a.d.Store().SetDefault(r.Context(), id) })
	}))
	mux.HandleFunc("PUT /api/choice/next", serve(func(w http.ResponseWriter, r *http.Request) (any, error) {
		return a.setChoice(w, r, func(id *int64) error { return a.d.Store().SetNext(r.Context(), id, a.d.tn.now()) })
	}))
}

// choice reads the default and the next by the daemon's clock; a next that
// ran out is left out.
func (a *api) choice(r *http.Request) (store.Choice, error) {
	c, err := a.d.Store().Choice(r.Context(), a.d.tn.now())
	if err != nil {
		return store.Choice{}, storeError("choice", "", err)
	}
	return c, nil
}

func (a *api) getChoice(_ http.ResponseWriter, r *http.Request) (any, error) {
	c, err := a.choice(r)
	if err != nil {
		return nil, err
	}
	return apijson.Choice{
		DefaultRecipeID: c.DefaultRecipeID, NextRecipeID: c.NextRecipeID, NextUntil: c.NextUntil(),
	}, nil
}

// recipeIDField parses a recipe_id that was given: a positive id, or null
// (nil).
func recipeIDField(raw json.RawMessage) (*int64, error) {
	var id *int64
	if err := json.Unmarshal(raw, &id); err != nil || (id != nil && *id <= 0) {
		return nil, fieldError("recipe_id", "want a recipe id or null")
	}
	return id, nil
}

// setChoice reads {"recipe_id": n|null} (the key is required; null clears)
// and stores it with set.
func (a *api) setChoice(w http.ResponseWriter, r *http.Request, set func(*int64) error) (any, error) {
	var body struct {
		RecipeID json.RawMessage `json:"recipe_id"` // nil when left out
	}
	if err := decodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	if body.RecipeID == nil {
		return nil, fieldError("recipe_id", "required (null clears)")
	}
	id, err := recipeIDField(body.RecipeID)
	if err != nil {
		return nil, err
	}
	switch err := set(id); {
	case err == nil:
		return a.getChoice(w, r)
	case errors.Is(err, store.ErrNotFound):
		return nil, refuse(http.StatusNotFound, "recipe_id: no such recipe")
	case errors.Is(err, store.ErrConflict):
		return nil, refuse(http.StatusConflict, "recipe_id: the batch of recipe #%d is finished", *id)
	default:
		return nil, storeError("choice", "", err)
	}
}
