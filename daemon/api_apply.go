package daemon

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"slices"

	"github.com/thomasbach-dev/medewi/apijson"
)

// errNoApply answers GET /api/apply when there is neither plan nor record.
var errNoApply = errors.New("no apply")

func toApplyJSON(a Apply) apijson.Apply {
	out := apijson.Apply{
		ID: a.ID, State: string(a.State), Action: a.Action, Firmware: a.Firmware,
		Changes:         make([]apijson.Change, len(a.Changes)),
		AllowOutOfRange: a.AllowOutOfRange,
		Power:           string(a.Power), Blind: a.Blind,
		Steps:  make([]apijson.Step, len(a.Steps)),
		Result: a.Result, Message: a.Message,
		Findings:  append([]string{}, a.Findings...),
		Advice:    a.Advice,
		FirstOpen: a.FirstOpen,
	}
	for i, c := range a.Changes {
		out.Changes[i] = apijson.Change(c)
	}
	for i, s := range a.Steps {
		out.Steps[i] = apijson.Step(s)
	}
	if !a.Expires.IsZero() {
		out.Expires = &a.Expires
	}
	return out
}

func (a *api) applyRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/apply/plan", serve(a.applyPlan))
	mux.HandleFunc("POST /api/apply/close", serve(a.applyClose))
	mux.HandleFunc("GET /api/apply", serve(a.applyGet))
	mux.HandleFunc("GET /api/settings", serve(a.settings))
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

// applyError is the answer to a failed apply call. A store failure is
// logged, and the answer holds only the fixed text (the store's error may
// name paths).
func applyError(err error) error {
	if errors.Is(err, ErrApplyStore) {
		slog.Warn("api: apply", "err", err)
		return refuse(http.StatusInternalServerError, "%s", ErrApplyStore.Error())
	}
	return err
}

// applyPlan makes a plan from one flat JSON object that maps each path to
// its value, both strings: {"Alpha/Gain": "30.1"}, or {} for no change.
// The body is decoded by encoding/json into a map, so a key that appears
// twice is not an error: the last one wins. A value that is not a string
// is refused with 400. The pairs go to PlanApply sorted by path; the
// plan's changes come back in the order of the machine's menu. The query
// allow_out_of_range=1 takes values outside their range.
func (a *api) applyPlan(w http.ResponseWriter, r *http.Request) (any, error) {
	var body map[string]string
	if err := decodeJSONMax(w, r, &body, maxPlanBytes); err != nil {
		return nil, err
	}
	sets := make([]ApplySet, 0, len(body))
	for _, path := range slices.Sorted(maps.Keys(body)) {
		sets = append(sets, ApplySet{Path: path, Value: body[path]})
	}
	p, err := a.d.PlanApply(r.Context(), sets, r.URL.Query().Get("allow_out_of_range") == "1")
	if err != nil {
		return nil, applyError(err)
	}
	return toApplyJSON(p), nil
}

// applyStart serves confirm, retry and rollback: it answers 202 when the
// apply has started; the rest runs in the daemon.
func (a *api) applyStart(w http.ResponseWriter, r *http.Request, start func(ctx context.Context, id string) error) {
	var body struct{}
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, err)
		return
	}
	if err := start(r.Context(), r.PathValue("id")); err != nil {
		writeError(w, applyError(err))
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true})
}

func (a *api) applyClose(w http.ResponseWriter, r *http.Request) (any, error) {
	var body struct{}
	if err := decodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	got, err := a.d.CloseApply(r.Context())
	if err != nil {
		return nil, applyError(err)
	}
	return toApplyJSON(got), nil
}

// applyGet answers with the plan if there is one, else the current or
// last record.
func (a *api) applyGet(_ http.ResponseWriter, _ *http.Request) (any, error) {
	got, ok := a.d.Apply()
	if !ok {
		return nil, refuse(http.StatusNotFound, "%s", errNoApply.Error())
	}
	return toApplyJSON(got), nil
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
