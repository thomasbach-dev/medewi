package daemon

import (
	"errors"
	"net/http"

	"github.com/thomasbach-dev/medewi/apijson"
	"github.com/thomasbach-dev/medewi/store"
)

func (a *api) overviewRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/overview", serve(a.getOverview))
}

// overviewAttention is the number of problems GET /api/check lists with
// its default window: the same function, so the two cannot disagree.
func (a *api) overviewAttention(r *http.Request) (int, error) {
	ps, err := a.problems(r.Context(), a.d.tn.now().Add(-checkWindow))
	return len(ps), err
}

func (a *api) getOverview(_ http.ResponseWriter, r *http.Request) (any, error) {
	st := a.d.Store()
	shots, coffees, open, last, err := st.Counts(r.Context())
	if err != nil {
		return nil, storeError("overview", "", err)
	}
	attention, err := a.overviewAttention(r)
	if err != nil {
		return nil, err
	}
	out := apijson.Overview{
		Counts:    apijson.Counts{Shots: shots, Coffees: coffees, OpenBatches: open},
		LastShot:  last,
		Attention: attention,
	}
	c, err := a.choice(r)
	if err != nil {
		return nil, err
	}
	if c.DefaultRecipeID != nil {
		rec, err := st.Recipe(r.Context(), *c.DefaultRecipeID)
		switch {
		case err == nil:
			out.DefaultRecipe = &apijson.OverviewRecipe{ID: rec.ID, CoffeeName: rec.CoffeeName, DrinkName: rec.DrinkName}
		case errors.Is(err, store.ErrNotFound): // gone since: none set
		default:
			return nil, storeError("overview", "", err)
		}
	}
	return out, nil
}
