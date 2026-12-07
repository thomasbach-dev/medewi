package daemon

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/store"
)

const (
	defaultReadLimit = 20
	maxReadLimit     = 200
)

func (a *api) machineRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/machine/read", a.machineRead)
	mux.HandleFunc("GET /api/machine", a.machine)
	mux.HandleFunc("GET /api/machine/reads", a.machineReads)
}

type readSlotJSON struct {
	Slot        int    `json:"slot"`
	Label       string `json:"label"`
	ProfileID   *int64 `json:"profile_id"`
	ProfileName string `json:"profile_name"` // "" for an empty slot
	Archived    bool   `json:"profile_archived"`
}

type readJSON struct {
	ID         int64          `json:"id"`
	ReadAt     time.Time      `json:"read_at"`
	LastSeenAt time.Time      `json:"last_seen_at"`
	Origin     string         `json:"origin"`
	Firmware   string         `json:"firmware"`
	InUse      int            `json:"in_use"`
	SetpointC  *float64       `json:"setpoint_c"`
	Slots      []readSlotJSON `json:"slots"`
	Shared     backup.Shared  `json:"shared"`
	Doses      []backup.Dose  `json:"doses"`
}

type refusalJSON struct {
	At      time.Time `json:"at"`
	Message string    `json:"message"`
}

// toReadJSON gives r with the library name and archive mark of each
// slot's profile.
func (a *api) toReadJSON(r store.MachineRead) (readJSON, error) {
	slots := make([]readSlotJSON, len(r.Slots))
	for i, sl := range r.Slots {
		slots[i] = readSlotJSON{Slot: sl.Slot, Label: sl.Label, ProfileID: sl.ProfileID}
		if sl.ProfileID == nil {
			continue
		}
		p, err := a.d.Store().Profile(*sl.ProfileID)
		if err != nil {
			return readJSON{}, err
		}
		slots[i].ProfileName = p.Name
		slots[i].Archived = p.ArchivedAt != nil
	}
	doses := r.Doses
	if doses == nil {
		doses = []backup.Dose{}
	}
	return readJSON{
		r.ID, r.ReadAt, r.LastSeenAt, r.Origin, r.Firmware, r.InUse, r.SetpointC,
		slots, r.Shared, doses,
	}, nil
}

// machineRead makes a machine read on request.
func (a *api) machineRead(w http.ResponseWriter, r *http.Request) {
	var body struct{}
	if !decodeJSON(w, r, &body) {
		return
	}
	mr, changed, err := a.d.MachineRead(r.Context())
	if err != nil {
		if statusFor(err) == http.StatusInternalServerError {
			slog.Warn("api: machine read", "err", err)
		}
		writeErr(w, statusFor(err), err)
		return
	}
	out, err := a.toReadJSON(mr)
	if err != nil {
		storeFail(w, "machine read", "", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"read": out, "changed": changed})
}

// machine answers the last read, whether it is stale, and the last
// refusal. Without a read it is 404, naming the last refusal if any.
func (a *api) machine(w http.ResponseWriter, _ *http.Request) {
	var refusal *refusalJSON
	if rr := a.d.Status().ReadRefusal; rr != nil {
		refusal = &refusalJSON{rr.At, rr.Message}
	}
	mr, err := a.d.Store().LastMachineRead()
	if errors.Is(err, store.ErrNotFound) {
		msg := "no machine read yet"
		if refusal != nil {
			msg += "; the last one was refused: " + refusal.Message
		}
		writeErr(w, http.StatusNotFound, errors.New(msg))
		return
	}
	if err != nil {
		storeFail(w, "last machine read", "", err)
		return
	}
	out, err := a.toReadJSON(mr)
	if err != nil {
		storeFail(w, "last machine read", "", err)
		return
	}
	st := a.d.Status()
	writeJSON(w, http.StatusOK, struct {
		Read        readJSON     `json:"read"`
		Stale       bool         `json:"stale"`
		StaleLabel  string       `json:"stale_label"`
		LastRefusal *refusalJSON `json:"last_refusal"`
	}{out, st.MachineReadStale, st.StaleLabel, refusal})
}

// machineReads lists the newest reads, up to limit (default 20, 1-200).
func (a *api) machineReads(w http.ResponseWriter, r *http.Request) {
	limit := defaultReadLimit
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || !inRange(float64(n), 1, maxReadLimit) {
			fieldErr(w, "limit", "want an integer from 1 to 200")
			return
		}
		limit = n
	}
	rs, err := a.d.Store().MachineReads(limit)
	if err != nil {
		storeFail(w, "machine reads", "", err)
		return
	}
	out := make([]readJSON, len(rs))
	for i, mr := range rs {
		if out[i], err = a.toReadJSON(mr); err != nil {
			storeFail(w, "machine reads", "", err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"reads": out})
}
