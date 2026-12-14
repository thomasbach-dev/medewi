package daemon

import (
	"net/http"
	"strconv"
	"time"

	"github.com/thomasbach-dev/medewi/apijson"
	"github.com/thomasbach-dev/medewi/maintenance"
	"github.com/thomasbach-dev/medewi/store"
)

// The maintenance log is the store alone: no handler here touches the
// machine connection.
func (a *api) maintenanceRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/maintenance", serve(a.listMaintenance))
	mux.HandleFunc("GET /api/maintenance/last", serve(a.lastMaintenance))
	mux.HandleFunc("GET /api/maintenance/{id}", serve(a.getMaintenance))
	mux.HandleFunc("POST /api/maintenance", serve(a.saveMaintenance))
	mux.HandleFunc("PUT /api/maintenance/{id}", serve(a.saveMaintenance))
	mux.HandleFunc("DELETE /api/maintenance/{id}", serve(a.deleteMaintenance))
}

func toMaintenanceJSON(e store.MaintenanceEntry) apijson.Maintenance {
	return apijson.Maintenance{ID: e.ID, Kind: string(e.Kind), DoneAt: e.DoneAt, Note: e.Note, CreatedAt: e.CreatedAt}
}

// kindField parses a kind that must be given.
func kindField(s string) (maintenance.Kind, error) {
	k, err := maintenance.Parse(s)
	if err != nil {
		return "", fieldError("kind", err.Error())
	}
	return k, nil
}

func (a *api) listMaintenance(_ http.ResponseWriter, r *http.Request) (any, error) {
	f := store.MaintenanceFilter{Limit: defaultBrewLimit}
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxBrewLimit {
			return nil, refuse(http.StatusBadRequest, "limit must be an integer from 1 to 500")
		}
		f.Limit = n
	}
	var err error
	if v := r.URL.Query().Get("kind"); v != "" {
		if f.Kind, err = kindField(v); err != nil {
			return nil, err
		}
	}
	if f.Since, err = timeParam(r, "since"); err != nil {
		return nil, err
	}
	if f.Until, err = timeParam(r, "until"); err != nil {
		return nil, err
	}
	es, err := a.d.Store().Maintenance(r.Context(), f)
	if err != nil {
		return nil, storeError("maintenance entry", "", err)
	}
	out := make([]apijson.Maintenance, 0, len(es))
	for _, e := range es {
		out = append(out, toMaintenanceJSON(e))
	}
	return out, nil
}

// lastMaintenance answers one element per kind, in the fixed order of the
// kinds; last is null for a kind without an entry.
func (a *api) lastMaintenance(_ http.ResponseWriter, r *http.Request) (any, error) {
	last, err := a.d.Store().MaintenanceLast(r.Context())
	if err != nil {
		return nil, storeError("maintenance entry", "", err)
	}
	out := []apijson.MaintenanceLast{}
	for _, k := range maintenance.Kinds() {
		item := apijson.MaintenanceLast{Kind: string(k)}
		if e, ok := last[k]; ok {
			m := toMaintenanceJSON(e)
			item.Last = &m
		}
		out = append(out, item)
	}
	return out, nil
}

func (a *api) getMaintenance(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	return a.maintenanceEntry(r, id)
}

func (a *api) maintenanceEntry(r *http.Request, id int64) (any, error) {
	e, err := a.d.Store().MaintenanceEntry(r.Context(), id)
	if err != nil {
		return nil, storeError("maintenance entry", "", err)
	}
	return toMaintenanceJSON(e), nil
}

// saveMaintenance adds an entry (POST; done_at defaults to now) or
// replaces kind, done_at and note of one (PUT; done_at is required).
func (a *api) saveMaintenance(w http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var body struct {
		Kind   string  `json:"kind"`
		DoneAt *string `json:"done_at"`
		Note   string  `json:"note"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	var rec store.MaintenanceEntry
	if rec.Kind, err = kindField(body.Kind); err != nil {
		return nil, err
	}
	now := a.d.tn.now()
	switch {
	case body.DoneAt != nil:
		if rec.DoneAt, err = time.Parse(time.RFC3339Nano, *body.DoneAt); err != nil {
			return nil, fieldError("done_at", "want an RFC 3339 time")
		}
	case id == 0:
		rec.DoneAt = now
	default:
		return nil, fieldError("done_at", "required")
	}
	if rec.Note, err = textField("note", body.Note); err != nil {
		return nil, err
	}
	ctx, st := r.Context(), a.d.Store()
	if id == 0 {
		id, err = st.AddMaintenance(ctx, rec.Kind, rec.DoneAt, rec.Note, now)
	} else {
		rec.ID = id
		err = st.UpdateMaintenance(ctx, rec)
	}
	if err != nil {
		return nil, storeError("maintenance entry", "", err)
	}
	return a.maintenanceEntry(r, id)
}

// deleteMaintenance removes the entry and answers with it.
func (a *api) deleteMaintenance(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	out, err := a.maintenanceEntry(r, id)
	if err != nil {
		return nil, err
	}
	if err := a.d.Store().DeleteMaintenance(r.Context(), id); err != nil {
		return nil, storeError("maintenance entry", "", err)
	}
	return out, nil
}
