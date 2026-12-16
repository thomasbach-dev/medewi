package daemon

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/thomasbach-dev/medewi/apijson"
	"github.com/thomasbach-dev/medewi/store"
)

const (
	defaultBrewLimit = 20
	maxBrewLimit     = 500
	maxBodyBytes     = 1 << 10
	maxPlanBytes     = 256 << 10 // the plan's body: many paths
)

// Store returns the brew database the daemon records into.
func (d *Daemon) Store() *store.Store { return d.cfg.Store }

// NewHandler serves the HTTP API and the ops panel for d. metrics, if not
// nil, is mounted at /metrics. Cross-origin browser requests that are not
// GET, HEAD or OPTIONS are refused with 403 (http.CrossOriginProtection).
func NewHandler(d *Daemon, metrics http.Handler) http.Handler {
	a := &api{d: d}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/status", a.status)
	mux.HandleFunc("POST /api/power", a.power)
	mux.HandleFunc("POST /api/release", a.release)
	mux.HandleFunc("POST /api/reclaim", serve(a.reclaim))
	mux.HandleFunc("POST /api/mark", serve(a.mark))
	a.brewRoutes(mux)
	a.exportRoutes(mux)
	a.choiceRoutes(mux)
	a.overviewRoutes(mux)
	a.checkRoutes(mux)
	mux.HandleFunc("GET /api/backup/mcu", func(w http.ResponseWriter, r *http.Request) { a.backup(w, r, d.DumpMCu) })
	mux.HandleFunc("GET /api/backup/mcm", a.backupMCm)
	a.applyRoutes(mux)
	a.machineRoutes(mux)
	a.profileRoutes(mux)
	a.inventoryRoutes(mux)
	a.maintenanceRoutes(mux)
	if metrics != nil {
		mux.Handle("GET /metrics", metrics)
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok"))
	})
	a.panelRoutes(mux)
	return http.NewCrossOriginProtection().Handler(mux)
}

type api struct{ d *Daemon }

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Warn("api: write response", "err", err)
	}
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]any{"ok": false, "error": err.Error()})
}

func (a *api) status(w http.ResponseWriter, r *http.Request) {
	s := a.d.Status()
	var last *apijson.Brew
	if s.LastBrew != nil {
		// A store error must not hide the machine's state: the last brew
		// is answered with what could be read.
		b, err := newBrewView(r.Context(), a.d.Store()).brew(*s.LastBrew)
		if err != nil {
			slog.Warn("api: status: last brew", "err", err)
		}
		last = &b
	}
	var display *apijson.Display
	if s.Display != nil {
		display = &apijson.Display{Rows: s.Display.Rows, At: s.Display.At}
	}
	var ap *apijson.ApplyStatus
	if s.Apply != nil {
		ap = &apijson.ApplyStatus{ID: s.Apply.ID, State: string(s.Apply.State), Message: s.Apply.Message}
	}
	writeJSON(w, http.StatusOK, apijson.Status{
		Connected: s.Connected, SpecOK: s.SpecOK, Ready: s.Ready, MachineReady: s.MachineReady,
		BrewOpen: s.BrewOpen, Power: string(s.Power), Firmware: s.Firmware,
		Temp: s.Temp, Setpoint: s.Setpoint, LastBrew: last, Display: display,
		ReleasedUntil: s.ReleasedUntil, Apply: ap,
		ReadStale: s.MachineReadStale, StaleLabel: s.StaleLabel,
	})
}

// decodeJSON reads a size-bounded JSON body into v. It refuses any other
// content type with 415: a JSON body cannot come from a "simple"
// cross-origin form or fetch.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) error {
	return decodeJSONMax(w, r, v, maxBodyBytes)
}

// decodeJSONMax is decodeJSON with a body cap of limit bytes.
func decodeJSONMax(w http.ResponseWriter, r *http.Request, v any, limit int64) error {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		return refuse(http.StatusUnsupportedMediaType, "content type must be application/json")
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		return refuse(http.StatusBadRequest, "invalid JSON body")
	}
	return nil
}

func (a *api) mark(w http.ResponseWriter, r *http.Request) (any, error) {
	var body struct {
		Text string `json:"text"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	if err := a.d.Mark(body.Text); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (a *api) power(w http.ResponseWriter, r *http.Request) {
	var body struct {
		State PowerState `json:"state"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, err)
		return
	}
	got, err := a.d.SetPower(r.Context(), body.State)
	if err == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": got})
		return
	}
	if errors.Is(err, ErrVerifyFailed) {
		writeJSON(w, http.StatusGatewayTimeout, map[string]any{"ok": false, "state": got, "error": err.Error()})
		return
	}
	writeErr(w, statusFor(err), err)
}

func (a *api) release(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Until time.Time `json:"until"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, err)
		return
	}
	if body.Until.IsZero() {
		writeErr(w, http.StatusBadRequest, errors.New("until is required"))
		return
	}
	res, err := a.d.Release(r.Context(), body.Until)
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "until": res.Until, "banner": res.Banner})
	case errors.Is(err, ErrReleaseStore):
		// First: a store write that ran into its deadline wraps a ctx error.
		slog.Warn("api: release", "err", err)
		writeErr(w, http.StatusInternalServerError, ErrReleaseStore)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		// The release was persisted and is in effect; only the wait ended.
		slog.Info("api: release in effect; client went away", "until", body.Until)
	default:
		writeErr(w, statusFor(err), err)
	}
}

func (a *api) reclaim(w http.ResponseWriter, r *http.Request) (any, error) {
	var body struct{}
	if err := decodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	err := a.d.Reclaim(r.Context())
	switch {
	case err == nil:
		return map[string]any{"ok": true}, nil
	case errors.Is(err, ErrReleaseStore):
		slog.Warn("api: reclaim", "err", err)
		return nil, refuse(http.StatusInternalServerError, "%s", ErrReleaseStore.Error())
	}
	return nil, err
}

// statusFor maps a daemon refusal or failure to its HTTP status.
func statusFor(err error) int {
	switch {
	case errors.As(err, new(*ReadRefusedError)):
		return http.StatusUnprocessableEntity
	case errors.Is(err, ErrApplyNotStarted):
		// First: a confirm's own check failed on a request that was fine
		// (the machine changed), so it is a conflict even when it wraps
		// ErrApplyInvalid ("fix your input" would mislead).
		return http.StatusConflict
	case errors.Is(err, ErrInvalidPower), errors.Is(err, ErrInvalidMark), errors.Is(err, ErrInvalidRelease),
		errors.Is(err, ErrApplyInvalid):
		return http.StatusBadRequest
	case errors.Is(err, ErrNoPlan), errors.Is(err, ErrNoOpenApply):
		return http.StatusNotFound
	case errors.Is(err, ErrBrewOpen), errors.Is(err, ErrSpecMismatch), errors.Is(err, ErrNoRawLog), errors.Is(err, ErrReleased),
		errors.Is(err, ErrColdMode), errors.Is(err, ErrPowerUnknown),
		errors.Is(err, ErrApplyRunning), errors.Is(err, ErrApplyOpen), errors.Is(err, ErrProgramRunning),
		errors.Is(err, ErrPlanStale), errors.Is(err, ErrNoLayout), errors.Is(err, ErrNoBootloader):
		return http.StatusConflict
	case errors.Is(err, ErrDisconnected):
		return http.StatusServiceUnavailable
	case errors.Is(err, ErrVerifyFailed):
		return http.StatusGatewayTimeout
	case errors.Is(err, ErrIncompleteDump):
		return http.StatusBadGateway
	case errors.Is(err, ErrApplyStore):
		return http.StatusInternalServerError
	}
	return http.StatusInternalServerError
}

func (a *api) points(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusNotFound, errors.New("no such brew"))
		return
	}
	format := r.URL.Query().Get("format")
	if format != "" && format != "csv" && format != "json" {
		writeErr(w, http.StatusBadRequest, errors.New("format must be csv or json"))
		return
	}
	pts, err := a.d.Store().Points(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, errors.New("no such brew"))
		return
	}
	if err != nil {
		slog.Warn("api: brew points", "err", err)
		writeErr(w, http.StatusInternalServerError, errors.New("store error"))
		return
	}
	if format == "csv" {
		w.Header().Set("Content-Type", "text/csv")
		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"t_ms", "temp", "setpoint", "pressure", "flow", "heat", "pressure_setpoint", "volume", "ticks"})
		for _, p := range pts {
			_ = cw.Write([]string{
				strconv.FormatInt(p.TMs, 10), cell(p.Temp), cell(p.Setpoint),
				cell(p.Pressure), cell(p.Flow), cell(p.Heat),
				cell(p.PressureSP), cell(p.Volume), cell(intFloat(p.Ticks)),
			})
		}
		cw.Flush()
		return
	}
	out := make([]apijson.Point, len(pts))
	for i, p := range pts {
		out[i] = apijson.Point{
			TMs: p.TMs, Temp: p.Temp, Setpoint: p.Setpoint, Pressure: p.Pressure, Flow: p.Flow, Heat: p.Heat,
			PressureSetpoint: p.PressureSP, Volume: p.Volume, Ticks: p.Ticks,
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// note sets (or with "" clears) the notes of one brew. The text key is
// required, so an empty body never clears a note by accident.
func (a *api) note(w http.ResponseWriter, r *http.Request) (any, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return nil, refuse(http.StatusNotFound, msgNoSuchBrew)
	}
	var body struct {
		Text *string `json:"text"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	if body.Text == nil {
		return nil, refuse(http.StatusBadRequest, "text is required (\"\" clears the note)")
	}
	err = a.d.SetBrewNote(r.Context(), id, *body.Text)
	switch {
	case err == nil:
		a.d.refreshLastBrew(r.Context())
		return map[string]any{"ok": true, "id": id, "notes": *body.Text}, nil
	case errors.Is(err, store.ErrNotFound):
		return nil, refuse(http.StatusNotFound, msgNoSuchBrew)
	case errors.Is(err, ErrInvalidNote):
		return nil, refuse(http.StatusBadRequest, "%s", err.Error())
	}
	slog.Warn("api: brew note", "err", err)
	return nil, refuse(http.StatusInternalServerError, "store error")
}

// cell renders a nullable value for CSV; null is an empty cell.
// intFloat is n as a float64; nil stays nil.
func intFloat(n *int64) *float64 {
	if n == nil {
		return nil
	}
	f := float64(*n)
	return &f
}

func cell(v *float64) string {
	if v == nil {
		return ""
	}
	return strconv.FormatFloat(*v, 'f', -1, 64)
}

func (a *api) backup(w http.ResponseWriter, r *http.Request, dump func(context.Context) (Dump, error)) {
	dp, err := dump(r.Context())
	if err != nil {
		writeErr(w, statusFor(err), err)
		return
	}
	writeDump(w, dp)
}

// backupMCm answers the MCm backup and then stores a machine read of it.
// The backup is answered whatever the read does.
func (a *api) backupMCm(w http.ResponseWriter, r *http.Request) {
	dp, err := a.d.DumpMCm(r.Context())
	if err != nil {
		writeErr(w, statusFor(err), err)
		return
	}
	writeDump(w, dp)
	a.d.readAfterBackup(dp)
}

// writeDump answers with a dump as text, one line per dump line.
func writeDump(w http.ResponseWriter, dp Dump) {
	w.Header().Set("Content-Type", "text/plain; charset=iso-8859-1")
	w.Header().Set("X-Medewi-Firmware", dp.Firmware)
	w.Header().Set("X-Medewi-Lines", strconv.Itoa(len(dp.Lines)))
	body := strings.Join(dp.Lines, "\n")
	if len(dp.Lines) > 0 {
		body += "\n" // so dumps concatenated by medewictl keep their last line
	}
	_, _ = w.Write([]byte(body))
}
