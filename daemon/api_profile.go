package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/thomasbach-dev/medewi/store"
)

func (a *api) profileRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/profiles", a.listProfiles)
	mux.HandleFunc("GET /api/profiles/{id}", a.getProfile)
	mux.HandleFunc("PUT /api/profiles/{id}", a.putProfile)
	mux.HandleFunc("POST /api/profiles/{id}/archive", a.archiveProfile)
	mux.HandleFunc("POST /api/profiles/{id}/unarchive", a.unarchiveProfile)
}

type profileJSON struct {
	ID         int64           `json:"id"`
	Name       string          `json:"name"`
	Label      string          `json:"label"`
	Origin     string          `json:"origin"`
	CreatedAt  time.Time       `json:"created_at"`
	ArchivedAt *time.Time      `json:"archived_at"`
	MadeFromID *int64          `json:"made_from_id"`
	Fields     json.RawMessage `json:"fields"`
}

func toProfileJSON(p store.Profile) profileJSON {
	return profileJSON{p.ID, p.Name, p.Label, p.Origin, p.CreatedAt, p.ArchivedAt, p.MadeFromID, json.RawMessage(p.Fields)}
}

type lineageJSON struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Label     string    `json:"label"`
	CreatedAt time.Time `json:"created_at"`
}

// profileDetail is a profile with its lineage and the slots of the last
// machine read that hold it.
type profileDetail struct {
	profileJSON
	Lineage []lineageJSON `json:"lineage"`
	InSlots []int         `json:"in_slots"`
}

func (a *api) listProfiles(w http.ResponseWriter, r *http.Request) {
	ps, err := a.d.Store().Profiles(r.URL.Query().Get("all") == "1")
	if err != nil {
		storeFail(w, "profile", "", err)
		return
	}
	out := make([]profileJSON, 0, len(ps))
	for _, p := range ps {
		out = append(out, toProfileJSON(p))
	}
	writeJSON(w, http.StatusOK, map[string]any{"profiles": out})
}

// sendProfile answers with the profile id in full.
func (a *api) sendProfile(w http.ResponseWriter, id int64) {
	st := a.d.Store()
	p, err := st.Profile(id)
	if err != nil {
		storeFail(w, "profile", "", err)
		return
	}
	chain, err := st.ProfileLineage(id)
	if err != nil {
		storeFail(w, "profile", "", err)
		return
	}
	_, slots, err := st.ProfileInUse(id)
	if err != nil {
		storeFail(w, "profile", "", err)
		return
	}
	out := profileDetail{toProfileJSON(p), make([]lineageJSON, 0, len(chain)), append([]int{}, slots...)}
	for _, c := range chain {
		out.Lineage = append(out.Lineage, lineageJSON{c.ID, c.Name, c.Label, c.CreatedAt})
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *api) getProfile(w http.ResponseWriter, r *http.Request) {
	if id, ok := pathID(w, r); ok {
		a.sendProfile(w, id)
	}
}

func (a *api) putProfile(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		Name       string `json:"name"`
		MadeFromID *int64 `json:"made_from_id"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	name, ok := nameField(w, body.Name)
	if !ok {
		return
	}
	if body.MadeFromID != nil && *body.MadeFromID <= 0 {
		fieldErr(w, "made_from_id", "want a profile id or null")
		return
	}
	err := a.d.Store().UpdateProfile(id, name, body.MadeFromID)
	switch {
	case errors.Is(err, store.ErrNotFound) && strings.HasPrefix(err.Error(), "made_from_id:"):
		writeErr(w, http.StatusNotFound, errors.New("made_from_id: no such profile"))
	case errors.Is(err, store.ErrConflict):
		writeErr(w, http.StatusConflict, errors.New("made_from_id: a profile cannot descend from itself"))
	case err != nil:
		storeFail(w, "profile", "", err)
	default:
		a.sendProfile(w, id)
	}
}

func (a *api) archiveProfile(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	st := a.d.Store()
	p, err := st.Profile(id)
	if err != nil {
		storeFail(w, "profile", "", err)
		return
	}
	if p.ArchivedAt == nil {
		recipe, slots, err := st.ProfileInUse(id)
		if err != nil {
			storeFail(w, "profile", "", err)
			return
		}
		if len(slots) > 0 {
			writeErr(w, http.StatusConflict, fmt.Errorf("in slot %d of the last machine read", slots[0]))
			return
		}
		if recipe != 0 {
			writeErr(w, http.StatusConflict, fmt.Errorf("in the current version of recipe #%d", recipe))
			return
		}
		now := a.d.tn.now()
		if err := st.SetProfileArchived(id, &now); err != nil {
			storeFail(w, "profile", "", err)
			return
		}
	}
	a.sendProfile(w, id)
}

func (a *api) unarchiveProfile(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := a.d.Store().SetProfileArchived(id, nil); err != nil {
		storeFail(w, "profile", "", err)
		return
	}
	a.sendProfile(w, id)
}
