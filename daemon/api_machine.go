package daemon

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/thomasbach-dev/medewi/apijson"
	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/store"
)

const (
	defaultReadLimit = 20
	maxReadLimit     = 200
)

func (a *api) machineRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/machine/read", serve(a.machineRead))
	mux.HandleFunc("GET /api/machine", serve(a.machine))
	mux.HandleFunc("GET /api/machine/reads", serve(a.machineReads))
}

// toReadJSON gives r with the library name and archive mark of each
// slot's profile.
func (a *api) toReadJSON(r store.MachineRead) (apijson.MachineRead, error) {
	slots := make([]apijson.ReadSlot, len(r.Slots))
	for i, sl := range r.Slots {
		slots[i] = apijson.ReadSlot{Slot: sl.Slot, Label: sl.Label, ProfileID: sl.ProfileID}
		if sl.ProfileID == nil {
			continue
		}
		p, err := a.d.Store().Profile(*sl.ProfileID)
		if err != nil {
			return apijson.MachineRead{}, err
		}
		slots[i].ProfileName = p.Name
		slots[i].Archived = p.ArchivedAt != nil
	}
	doses := r.Doses
	if doses == nil {
		doses = []backup.Dose{}
	}
	return apijson.MachineRead{
		ID: r.ID, ReadAt: r.ReadAt, LastSeenAt: r.LastSeenAt, Origin: r.Origin,
		Firmware: r.Firmware, InUse: r.InUse, SetpointC: r.SetpointC,
		Slots: slots, Shared: r.Shared, Doses: doses,
	}, nil
}

// machineRead makes a machine read on request.
func (a *api) machineRead(w http.ResponseWriter, r *http.Request) (any, error) {
	var body struct{}
	if err := decodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	mr, changed, err := a.d.MachineRead(r.Context())
	if err != nil {
		if statusFor(err) == http.StatusInternalServerError {
			slog.Warn("api: machine read", "err", err)
		}
		return nil, err
	}
	out, err := a.toReadJSON(mr)
	if err != nil {
		return nil, storeError("machine read", "", err)
	}
	return map[string]any{"read": out, "changed": changed}, nil
}

// machine answers the last read, whether it is stale, and the last
// refusal. Without a read it is 404, naming the last refusal if any.
func (a *api) machine(_ http.ResponseWriter, _ *http.Request) (any, error) {
	var refusal *apijson.Refusal
	if rr := a.d.Status().ReadRefusal; rr != nil {
		refusal = &apijson.Refusal{At: rr.At, Message: rr.Message}
	}
	mr, err := a.d.Store().LastMachineRead()
	if errors.Is(err, store.ErrNotFound) {
		msg := "no machine read yet"
		if refusal != nil {
			msg += "; the last one was refused: " + refusal.Message
		}
		return nil, refuse(http.StatusNotFound, "%s", msg)
	}
	if err != nil {
		return nil, storeError("last machine read", "", err)
	}
	out, err := a.toReadJSON(mr)
	if err != nil {
		return nil, storeError("last machine read", "", err)
	}
	st := a.d.Status()
	return apijson.MachineShow{
		Read: out, Stale: st.MachineReadStale, StaleLabel: st.StaleLabel, LastRefusal: refusal,
	}, nil
}

// machineReads lists the newest reads, up to limit (default 20, 1-200).
func (a *api) machineReads(_ http.ResponseWriter, r *http.Request) (any, error) {
	limit := defaultReadLimit
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || !inRange(float64(n), 1, maxReadLimit) {
			return nil, fieldError("limit", "want an integer from 1 to 200")
		}
		limit = n
	}
	rs, err := a.d.Store().MachineReads(limit)
	if err != nil {
		return nil, storeError("machine reads", "", err)
	}
	out := make([]apijson.MachineRead, len(rs))
	for i, mr := range rs {
		if out[i], err = a.toReadJSON(mr); err != nil {
			return nil, storeError("machine reads", "", err)
		}
	}
	return map[string]any{"reads": out}, nil
}
