package daemon

import (
	"context"
	"errors"
	"net/http"

	"github.com/thomasbach-dev/medewi/store"
)

func (a *api) panelRecipeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /panel/recipes", a.panelRecipes)
	mux.HandleFunc("POST /panel/default", a.panelDefault)
	mux.HandleFunc("POST /panel/recipes/{id}/description", a.panelDescribe)
}

// recipesData is the barista's recipes part. Said is what the last action
// did, Msg why it was refused; both "" otherwise.
type recipesData struct {
	Cards     []recipeCard
	Said, Msg string
}

func (a *api) recipesPart(ctx context.Context, msg string) (recipesData, error) {
	st, now := a.d.Store(), a.d.tn.now()
	out := recipesData{Msg: msg}
	recipes, err := st.Recipes(ctx, false)
	if err != nil {
		return out, err
	}
	c, err := st.Choice(ctx, now)
	if err != nil {
		return out, err
	}
	out.Cards = recipeCards(recipes, c, a.d.SelectedReported(), now)
	return out, nil
}

func (a *api) renderRecipes(w http.ResponseWriter, r *http.Request, msg string) {
	p, err := a.recipesPart(r.Context(), msg)
	if err != nil {
		panelFail(w, err)
		return
	}
	a.render(w, "recipes", p)
}

func (a *api) panelRecipes(w http.ResponseWriter, r *http.Request) { a.renderRecipes(w, r, "") }

// panelDefault makes a recipe the default (form recipe_id).
func (a *api) panelDefault(w http.ResponseWriter, r *http.Request) {
	if !panelForm(w, r) {
		return
	}
	id, ok := formID(r.PostForm.Get("recipe_id"))
	if !ok {
		http.Error(w, "recipe_id: want a recipe's id", http.StatusBadRequest)
		return
	}
	var msg string
	switch err := a.d.Store().SetDefault(r.Context(), &id); {
	case errors.Is(err, store.ErrConflict):
		msg = msgFinished
	case err != nil:
		panelFail(w, err)
		return
	}
	a.renderRecipes(w, r, msg)
}

// panelDescribe replaces a recipe's description (form description; empty
// clears it).
func (a *api) panelDescribe(w http.ResponseWriter, r *http.Request) {
	id, ok := formID(r.PathValue("id"))
	if !ok {
		http.Error(w, "want a recipe's id", http.StatusBadRequest)
		return
	}
	if !panelForm(w, r) {
		return
	}
	text, ok := cleanDescription(r.PostForm.Get("description"))
	if !ok {
		// The recipe must exist for the message to make sense.
		if _, err := a.d.Store().Recipe(r.Context(), id); err != nil {
			panelFail(w, err)
			return
		}
		a.renderRecipes(w, r, "Not saved: a description is at most 80 characters on one line.")
		return
	}
	if err := a.d.Store().SetRecipeDescription(r.Context(), id, text); err != nil {
		panelFail(w, err)
		return
	}
	a.renderRecipes(w, r, "")
}
