package daemon

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/thomasbach-dev/medewi/apijson"
	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/store"
)

func (a *api) profileRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/profiles", serve(a.listProfiles))
	mux.HandleFunc("POST /api/profiles", serve(a.importProfile))
	mux.HandleFunc("GET /api/profiles/{id}", serve(a.getProfile))
	mux.HandleFunc("PUT /api/profiles/{id}", serve(a.putProfile))
	mux.HandleFunc("POST /api/profiles/{id}/archive", serve(a.archiveProfile))
	mux.HandleFunc("POST /api/profiles/{id}/unarchive", serve(a.unarchiveProfile))
}

func toProfileJSON(p store.Profile) apijson.Profile {
	return apijson.Profile{
		ID: p.ID, Name: p.Name, Label: p.Label, Origin: p.Origin, CreatedAt: p.CreatedAt,
		ArchivedAt: p.ArchivedAt, MadeFromID: p.MadeFromID, Fields: json.RawMessage(p.Fields),
	}
}

func (a *api) listProfiles(_ http.ResponseWriter, r *http.Request) (any, error) {
	ps, err := a.d.Store().Profiles(r.URL.Query().Get("all") == "1")
	if err != nil {
		return nil, storeError("profile", "", err)
	}
	out := make([]apijson.Profile, 0, len(ps))
	for _, p := range ps {
		out = append(out, toProfileJSON(p))
	}
	return map[string]any{"profiles": out}, nil
}

// profile is the profile id in full.
func (a *api) profile(id int64) (apijson.ProfileDetail, error) {
	st := a.d.Store()
	p, err := st.Profile(id)
	if err != nil {
		return apijson.ProfileDetail{}, storeError("profile", "", err)
	}
	chain, err := st.ProfileLineage(id)
	if err != nil {
		return apijson.ProfileDetail{}, storeError("profile", "", err)
	}
	_, slots, err := st.ProfileInUse(id)
	if err != nil {
		return apijson.ProfileDetail{}, storeError("profile", "", err)
	}
	out := apijson.ProfileDetail{
		Profile: toProfileJSON(p), Lineage: make([]apijson.Lineage, 0, len(chain)),
		InSlots: append([]int{}, slots...),
	}
	for _, c := range chain {
		out.Lineage = append(out.Lineage, apijson.Lineage{ID: c.ID, Name: c.Name, Label: c.Label, CreatedAt: c.CreatedAt})
	}
	return out, nil
}

// importProfile stores a profile from its fields (#180): the library
// only, nothing goes to the machine. Fields the library holds find that
// profile, unchanged (decision 0010); created says which.
func (a *api) importProfile(w http.ResponseWriter, r *http.Request) (any, error) {
	var body struct {
		Fields json.RawMessage `json:"fields"`
		Label  string          `json:"label"`
		Name   *string         `json:"name"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	if len(body.Fields) == 0 || string(body.Fields) == "null" {
		return nil, fieldError("fields", "required: the profile's fields, as profile show gives them")
	}
	p, err := backup.ParseProfile(body.Fields)
	if err != nil {
		return nil, fieldError("fields", err.Error())
	}
	label, err := backup.CheckLabel(body.Label)
	if err != nil {
		return nil, fieldError("label", err.Error())
	}
	name := ""
	if body.Name != nil && strings.TrimSpace(*body.Name) != "" { // blank: the label names it
		if name, err = nameField(*body.Name); err != nil {
			return nil, err
		}
	}
	id, created, err := a.d.Store().ImportProfile(p.Fields(), label, name, a.d.tn.now())
	if err != nil {
		return nil, storeError("profile", "", err)
	}
	out, err := a.profile(id)
	if err != nil {
		return nil, err
	}
	return apijson.ProfileImport{ProfileDetail: out, Created: created}, nil
}

func (a *api) getProfile(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	return a.profile(id)
}

func (a *api) putProfile(w http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var body struct {
		Name       string `json:"name"`
		MadeFromID *int64 `json:"made_from_id"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	name, err := nameField(body.Name)
	if err != nil {
		return nil, err
	}
	if body.MadeFromID != nil && *body.MadeFromID <= 0 {
		return nil, fieldError("made_from_id", "want a profile id or null")
	}
	err = a.d.Store().UpdateProfile(id, name, body.MadeFromID)
	switch {
	case errors.Is(err, store.ErrNotFound) && strings.HasPrefix(err.Error(), "made_from_id:"):
		return nil, refuse(http.StatusNotFound, "made_from_id: no such profile")
	case errors.Is(err, store.ErrConflict):
		return nil, refuse(http.StatusConflict, "made_from_id: a profile cannot descend from itself")
	case err != nil:
		return nil, storeError("profile", "", err)
	}
	return a.profile(id)
}

func (a *api) archiveProfile(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	st := a.d.Store()
	p, err := st.Profile(id)
	if err != nil {
		return nil, storeError("profile", "", err)
	}
	if p.ArchivedAt == nil {
		recipe, slots, err := st.ProfileInUse(id)
		if err != nil {
			return nil, storeError("profile", "", err)
		}
		if len(slots) > 0 {
			return nil, refuse(http.StatusConflict, "in slot %d of the last machine read", slots[0])
		}
		if recipe != 0 {
			return nil, refuse(http.StatusConflict, "in the current version of recipe #%d", recipe)
		}
		now := a.d.tn.now()
		if err := st.SetProfileArchived(id, &now); err != nil {
			return nil, storeError("profile", "", err)
		}
	}
	return a.profile(id)
}

func (a *api) unarchiveProfile(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	if err := a.d.Store().SetProfileArchived(id, nil); err != nil {
		return nil, storeError("profile", "", err)
	}
	return a.profile(id)
}
