package daemon

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
)

func (a *api) exportRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/export", a.export)
}

// exportFilterFrom reads the filter from the query: coffee, batch or
// recipe (at most one id), since, until (RFC 3339), curve (1 or true).
func exportFilterFrom(w http.ResponseWriter, r *http.Request) (f exportFilter, ok bool) {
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
			fieldErr(w, p.name, "want a positive number")
			return f, false
		}
		if given != "" {
			fieldErr(w, p.name, "give only one of coffee, batch and recipe; "+given+" is set already")
			return f, false
		}
		given, *p.dst = p.name, &id
	}
	if f.Since, ok = timeParam(w, r, "since"); !ok {
		return f, false
	}
	if f.Until, ok = timeParam(w, r, "until"); !ok {
		return f, false
	}
	if f.Since != nil && f.Until != nil && f.Since.After(*f.Until) {
		fieldErr(w, "since", "is after until")
		return f, false
	}
	switch q.Get("curve") {
	case "1", "true":
		f.Curves = true
	case "", "0", "false":
	default:
		fieldErr(w, "curve", "want 1, true, 0 or false")
		return f, false
	}
	return f, true
}

// export answers with the export document for the query's filter.
func (a *api) export(w http.ResponseWriter, r *http.Request) {
	f, ok := exportFilterFrom(w, r)
	if !ok {
		return
	}
	doc, err := buildExport(r.Context(), a.d.Store(), f, a.d.tn.now())
	var unknown *unknownIDError
	switch {
	case errors.As(err, &unknown):
		writeErr(w, http.StatusNotFound, err)
	case err != nil:
		slog.Warn("api: export", "err", err)
		writeErr(w, http.StatusInternalServerError, errors.New("store error"))
	default:
		writeJSON(w, http.StatusOK, doc)
	}
}
