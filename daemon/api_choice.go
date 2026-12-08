package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/thomasbach-dev/medewi/store"
)

func (a *api) choiceRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/choice", a.getChoice)
	mux.HandleFunc("PUT /api/choice/default", func(w http.ResponseWriter, r *http.Request) {
		a.setChoice(w, r, func(id *int64) error { return a.d.Store().SetDefault(r.Context(), id) })
	})
	mux.HandleFunc("PUT /api/choice/next", func(w http.ResponseWriter, r *http.Request) {
		a.setChoice(w, r, func(id *int64) error { return a.d.Store().SetNext(r.Context(), id, a.d.tn.now()) })
	})
}

type choiceJSON struct {
	DefaultRecipeID *int64     `json:"default_recipe_id"`
	NextRecipeID    *int64     `json:"next_recipe_id"`
	NextUntil       *time.Time `json:"next_until"` // null without a next
}

// choice reads the default and the next by the daemon's clock; a next that
// ran out is left out. On failure it has written the error.
func (a *api) choice(w http.ResponseWriter, r *http.Request) (store.Choice, bool) {
	c, err := a.d.Store().Choice(r.Context(), a.d.tn.now())
	if err != nil {
		storeFail(w, "choice", "", err)
		return store.Choice{}, false
	}
	return c, true
}

func (a *api) getChoice(w http.ResponseWriter, r *http.Request) {
	c, ok := a.choice(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, choiceJSON{c.DefaultRecipeID, c.NextRecipeID, c.NextUntil()})
}

// recipeIDField parses a recipe_id that was given: a positive id, or null
// (nil).
func recipeIDField(w http.ResponseWriter, raw json.RawMessage) (*int64, bool) {
	var id *int64
	if err := json.Unmarshal(raw, &id); err != nil || (id != nil && *id <= 0) {
		fieldErr(w, "recipe_id", "want a recipe id or null")
		return nil, false
	}
	return id, true
}

// setChoice reads {"recipe_id": n|null} (the key is required; null clears)
// and stores it with set.
func (a *api) setChoice(w http.ResponseWriter, r *http.Request, set func(*int64) error) {
	var body struct {
		RecipeID json.RawMessage `json:"recipe_id"` // nil when left out
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.RecipeID == nil {
		fieldErr(w, "recipe_id", "required (null clears)")
		return
	}
	id, ok := recipeIDField(w, body.RecipeID)
	if !ok {
		return
	}
	switch err := set(id); {
	case err == nil:
		a.getChoice(w, r)
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, errors.New("recipe_id: no such recipe"))
	case errors.Is(err, store.ErrConflict):
		writeErr(w, http.StatusConflict, fmt.Errorf("recipe_id: the batch of recipe #%d is finished", *id))
	default:
		storeFail(w, "choice", "", err)
	}
}
