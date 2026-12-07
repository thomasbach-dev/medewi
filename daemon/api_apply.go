package daemon

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"time"
)

// errNoApply answers GET /api/apply when there is neither plan nor record.
var errNoApply = errors.New("no apply")

// applyJSON is the apply as the API shows it. The lists are never null.
type applyJSON struct {
	ID       string       `json:"id"`
	State    ApplyState   `json:"state"`
	Action   string       `json:"action"`
	Firmware string       `json:"firmware"`
	Changes  []changeJSON `json:"changes"`
	Power    PowerState   `json:"power"`
	Blind    bool         `json:"blind"`
	Expires  *time.Time   `json:"expires"` // null unless planned
	Steps    []stepJSON   `json:"steps"`
	Result   string       `json:"result"`
	Message  string       `json:"message"`
	Findings []string     `json:"findings"`
	Advice   string       `json:"advice"`
	// FirstOpen is the first reason the apply was open; a retry or
	// rollback keeps it. "" while it never was open.
	FirstOpen string `json:"first_open"`
}

type changeJSON struct {
	Path       string `json:"path"`
	Old        string `json:"old"`
	New        string `json:"new"`
	AlreadySet bool   `json:"already_set"`
	// Word: the machine shows the setting as a word (old); new is the
	// number stored.
	Word bool `json:"word"`
}

type stepJSON struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

// applyStatusJSON is the apply in the status: what the status page shows.
type applyStatusJSON struct {
	ID      string     `json:"id"`
	State   ApplyState `json:"state"`
	Message string     `json:"message"`
}

func toApplyJSON(a Apply) applyJSON {
	out := applyJSON{
		ID: a.ID, State: a.State, Action: a.Action, Firmware: a.Firmware,
		Changes: make([]changeJSON, len(a.Changes)),
		Power:   a.Power, Blind: a.Blind,
		Steps:  make([]stepJSON, len(a.Steps)),
		Result: a.Result, Message: a.Message,
		Findings:  append([]string{}, a.Findings...),
		Advice:    a.Advice,
		FirstOpen: a.FirstOpen,
	}
	for i, c := range a.Changes {
		out.Changes[i] = changeJSON(c)
	}
	for i, s := range a.Steps {
		out.Steps[i] = stepJSON(s)
	}
	if !a.Expires.IsZero() {
		out.Expires = &a.Expires
	}
	return out
}

func (a *api) applyRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/apply/plan", a.applyPlan)
	mux.HandleFunc("POST /api/apply/close", a.applyClose)
	mux.HandleFunc("GET /api/apply", a.applyGet)
	mux.HandleFunc("POST /api/apply/{id}/confirm", func(w http.ResponseWriter, r *http.Request) {
		a.applyStart(w, r, a.d.ConfirmApply)
	})
	mux.HandleFunc("POST /api/apply/{id}/retry", func(w http.ResponseWriter, r *http.Request) {
		a.applyStart(w, r, a.d.RetryApply)
	})
	mux.HandleFunc("POST /api/apply/{id}/rollback", func(w http.ResponseWriter, r *http.Request) {
		a.applyStart(w, r, a.d.RollbackApply)
	})
	mux.HandleFunc("GET /api/apply/{id}/backup/mcu", func(w http.ResponseWriter, r *http.Request) { a.applyBackup(w, r, false) })
	mux.HandleFunc("GET /api/apply/{id}/backup/mcm", func(w http.ResponseWriter, r *http.Request) { a.applyBackup(w, r, true) })
}

// applyErr answers a failed apply call. A store failure is logged, and
// the answer holds only the fixed text (the store's error may name paths).
func applyErr(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrApplyStore) {
		slog.Warn("api: apply", "err", err)
		writeErr(w, http.StatusInternalServerError, ErrApplyStore)
		return
	}
	writeErr(w, statusFor(err), err)
}

// applyPlan makes a plan from one flat JSON object that maps each path to
// its value, both strings: {"Alpha/Gain": "30.1"}, or {} for no change.
// The body is decoded by encoding/json into a map, so a key that appears
// twice is not an error: the last one wins. A value that is not a string
// is refused with 400. The pairs go to PlanApply sorted by path; the
// plan's changes come back in the order of the machine's menu.
func (a *api) applyPlan(w http.ResponseWriter, r *http.Request) {
	var body map[string]string
	if !decodeJSONMax(w, r, &body, maxPlanBytes) {
		return
	}
	sets := make([]ApplySet, 0, len(body))
	for _, path := range slices.Sorted(maps.Keys(body)) {
		sets = append(sets, ApplySet{Path: path, Value: body[path]})
	}
	p, err := a.d.PlanApply(r.Context(), sets)
	if err != nil {
		applyErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toApplyJSON(p))
}

// applyStart serves confirm, retry and rollback: it answers 202 when the
// apply has started; the rest runs in the daemon.
func (a *api) applyStart(w http.ResponseWriter, r *http.Request, start func(ctx context.Context, id string) error) {
	var body struct{}
	if !decodeJSON(w, r, &body) {
		return
	}
	if err := start(r.Context(), r.PathValue("id")); err != nil {
		applyErr(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true})
}

func (a *api) applyClose(w http.ResponseWriter, r *http.Request) {
	var body struct{}
	if !decodeJSON(w, r, &body) {
		return
	}
	got, err := a.d.CloseApply(r.Context())
	if err != nil {
		applyErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toApplyJSON(got))
}

// applyGet answers with the plan if there is one, else the current or
// last record.
func (a *api) applyGet(w http.ResponseWriter, _ *http.Request) {
	got, ok := a.d.Apply()
	if !ok {
		writeErr(w, http.StatusNotFound, errNoApply)
		return
	}
	writeJSON(w, http.StatusOK, toApplyJSON(got))
}

// applyBackup answers with the plan's or record's MCu or MCm dump. A
// wrong id is 404, and the answer does not name the right one.
func (a *api) applyBackup(w http.ResponseWriter, r *http.Request, mcm bool) {
	mcuLines, mcmLines, fw, ok := a.d.ApplyBackup(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, ErrNoPlan)
		return
	}
	lines := mcuLines
	if mcm {
		lines = mcmLines
	}
	writeDump(w, Dump{Lines: lines, Firmware: fw})
}
