package daemon

import (
	"context"
	"net/http"
	"time"

	"github.com/thomasbach-dev/medewi/apijson"
)

// checkWindow is how far back check looks at shots by default.
const checkWindow = 14 * 24 * time.Hour

func (a *api) checkRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/check", serve(a.getCheck))
}

// problems is the one list of what is not in order: the store's rules
// and the daemon's own (status). The check endpoint and the overview's
// attention count both use it, so they cannot disagree.
func (a *api) problems(ctx context.Context, since time.Time) ([]apijson.Problem, error) {
	found, err := a.d.Store().CheckInventory(ctx, since, a.d.tn.now())
	if err != nil {
		return nil, storeError("check", "", err)
	}
	out := make([]apijson.Problem, 0, len(found)+3)
	for _, p := range found {
		out = append(out, apijson.Problem(p))
	}
	s := a.d.Status()
	if s.Connected && !s.SpecOK {
		out = append(out, apijson.Problem{
			Kind:   "spec-not-ok",
			Reason: "the machine does not answer to the loaded spec; reports are off",
		})
	}
	if s.Apply != nil && s.Apply.State == ApplyOpen {
		out = append(out, apijson.Problem{
			Kind:   "apply-open",
			Reason: "an apply is left open: " + s.Apply.Message,
		})
	}
	if s.MachineReadStale {
		out = append(out, apijson.Problem{
			Kind:   "read-stale",
			Reason: "the machine's profile " + s.StaleLabel + " changed since it was read",
		})
	}
	return out, nil
}

func (a *api) getCheck(_ http.ResponseWriter, r *http.Request) (any, error) {
	since, err := timeParam(r, "since")
	if err != nil {
		return nil, err
	}
	from := a.d.tn.now().Add(-checkWindow)
	if since != nil {
		from = *since
	}
	ps, err := a.problems(r.Context(), from)
	if err != nil {
		return nil, err
	}
	return apijson.Check{Since: from, Problems: ps}, nil
}
