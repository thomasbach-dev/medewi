package daemon

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/thomasbach-dev/medewi/store"
)

func (a *api) panelRegularRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /panel/regular", a.panelRegular)
	mux.HandleFunc("POST /panel/next", a.panelNext)
}

// msgFinished says that a tap came too late: the batch was finished since
// the screen was drawn.
const msgFinished = "This coffee is finished."

// regularData is the regular's part: the steps of the next recipe while
// one is set, else the drinks to pick from.
type regularData struct {
	Steps   *stepsView
	Buttons []pickButton
	Msg     string
}

// regularPart builds the regular's part from the store and what the
// machine has selected now.
func (a *api) regularPart(ctx context.Context, msg string) (regularData, error) {
	st, now := a.d.Store(), a.d.tn.now()
	out := regularData{Msg: msg}
	recipes, err := st.Recipes(ctx, false)
	if err != nil {
		return out, err
	}
	c, err := st.Choice(ctx, now)
	if err != nil {
		return out, err
	}
	if c.NextRecipeID != nil {
		for _, r := range recipes {
			if r.ID == *c.NextRecipeID {
				s := stepsFor(r, c, a.d.SelectedReported(), now)
				out.Steps = &s
				return out, nil
			}
		}
	}
	out.Buttons = pickButtons(recipes, c)
	return out, nil
}

// panelFail answers an error a part cannot show: 404 for what does not
// exist, else 500.
func panelFail(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	slog.Error("panel", "err", err)
	http.Error(w, "the panel could not read its data", http.StatusInternalServerError)
}

func (a *api) renderRegular(w http.ResponseWriter, r *http.Request, msg string) {
	p, err := a.regularPart(r.Context(), msg)
	if err != nil {
		panelFail(w, err)
		return
	}
	a.render(w, "regular", p)
}

func (a *api) panelRegular(w http.ResponseWriter, r *http.Request) { a.renderRegular(w, r, "") }

// panelNext sets the next recipe (form recipe_id; empty clears it) and
// answers with the part that asked (form from: "recipes" for the
// barista's recipes, else the regular's part).
func (a *api) panelNext(w http.ResponseWriter, r *http.Request) {
	if !panelForm(w, r) {
		return
	}
	var target *int64
	if raw := r.PostForm.Get("recipe_id"); raw != "" {
		id, ok := formID(raw)
		if !ok {
			http.Error(w, "recipe_id: want a recipe's id, or nothing to clear", http.StatusBadRequest)
			return
		}
		target = &id
	}
	var msg string
	switch err := a.d.Store().SetNext(r.Context(), target, a.d.tn.now()); {
	case errors.Is(err, store.ErrConflict):
		msg = msgFinished
	case err != nil:
		panelFail(w, err)
		return
	}
	a.renderChoice(w, r, msg)
}

// renderChoice answers a change of the default or the next recipe with the
// part the form came from.
func (a *api) renderChoice(w http.ResponseWriter, r *http.Request, msg string) {
	if r.PostForm.Get("from") == "recipes" {
		a.renderRecipes(w, r, msg)
		return
	}
	a.renderRegular(w, r, msg)
}
