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

// overviewAttention is the number of problems the overview points at.
// Task 6 (GET /api/check) sets it to len(problems) here, in one place.
func (a *api) overviewAttention(*http.Request) int { return 0 }

func (a *api) getOverview(_ http.ResponseWriter, r *http.Request) (any, error) {
	st := a.d.Store()
	shots, coffees, open, last, err := st.Counts(r.Context())
	if err != nil {
		return nil, storeError("overview", "", err)
	}
	out := apijson.Overview{
		Counts:    apijson.Counts{Shots: shots, Coffees: coffees, OpenBatches: open},
		LastShot:  last,
		Attention: a.overviewAttention(r),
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
