package daemon

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
)

func (a *api) exportRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/export", serve(a.export))
}

// exportFilterFrom reads the filter from the query: coffee, batch or
// recipe (at most one id), since, until (RFC 3339), curve (1 or true).
func exportFilterFrom(r *http.Request) (f exportFilter, err error) {
	q := r.URL.Query()
	given := ""
	for _, p := range []struct {
		name string
		dst  **int64
	}{{"coffee", &f.CoffeeID}, {"batch", &f.BatchID}, {"recipe", &f.RecipeID}} {
		s := q.Get(p.name)
		if s == "" {
			continue
		}
		id, err := strconv.ParseInt(s, 10, 64)
		if err != nil || id <= 0 {
			return f, fieldError(p.name, "want a positive number")
		}
		if given != "" {
			return f, fieldError(p.name, "give only one of coffee, batch and recipe; "+given+" is set already")
		}
		given, *p.dst = p.name, &id
	}
	if f.Since, err = timeParam(r, "since"); err != nil {
		return f, err
	}
	if f.Until, err = timeParam(r, "until"); err != nil {
		return f, err
	}
	if f.Since != nil && f.Until != nil && f.Since.After(*f.Until) {
		return f, fieldError("since", "is after until")
	}
	switch q.Get("curve") {
	case "1", "true":
		f.Curves = true
	case "", "0", "false":
	default:
		return f, fieldError("curve", "want 1, true, 0 or false")
	}
	return f, nil
}

// export answers with the export document for the query's filter.
func (a *api) export(_ http.ResponseWriter, r *http.Request) (any, error) {
	f, err := exportFilterFrom(r)
	if err != nil {
		return nil, err
	}
	doc, err := buildExport(r.Context(), a.d.Store(), f, a.d.tn.now())
	var unknown *unknownIDError
	switch {
	case errors.As(err, &unknown):
		return nil, refuse(http.StatusNotFound, "%s", err.Error())
	case err != nil:
		slog.Warn("api: export", "err", err)
		return nil, refuse(http.StatusInternalServerError, "store error")
	}
	return doc, nil
}
