package daemon

import (
	"net/http"
)

func (a *api) panelMachineRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /panel/machine", a.panelMachine)
	mux.HandleFunc("POST /panel/power", a.panelPower)
	mux.HandleFunc("POST /panel/reclaim", a.panelReclaim)
	mux.HandleFunc("POST /panel/mark", a.panelMark)
}

// machineData is the barista's machine part: what the ops panel always
// showed. Msg is why the last action failed; "" otherwise.
type machineData struct {
	Status
	Conn     string // the connection line
	Released string // the end of a release as a clock time; "" when not released
	Apply    *ApplyStatus
	Msg      string
}

func (a *api) machinePart(st Status, msg string) machineData {
	m := machineData{Status: st, Msg: msg}
	switch {
	case st.ReleasedUntil != nil:
		m.Released = st.ReleasedUntil.In(a.d.tn.now().Location()).Format("15:04")
	case st.Connected && st.BrewOpen:
		m.Conn = "connected, brewing"
	case st.Connected:
		m.Conn = "connected"
	default:
		m.Conn = "disconnected"
	}
	// A closed apply is history; only a running or open one is shown.
	if ap := st.Apply; ap != nil && (ap.State == ApplyRunning || ap.State == ApplyOpen) {
		m.Apply = ap
	}
	return m
}

func (a *api) panelMachine(w http.ResponseWriter, _ *http.Request) {
	a.render(w, "machine", a.machinePart(a.d.Status(), ""))
}

// panelPower switches the machine's power state. The form's "from" says
// which part asked: the regular's top line ("top") or the machine part.
func (a *api) panelPower(w http.ResponseWriter, r *http.Request) {
	if !panelForm(w, r) {
		return
	}
	want := PowerState(r.PostForm.Get("state"))
	if want != PowerActive && want != PowerEco && want != PowerStandby {
		http.Error(w, "state: want active, eco or standby", http.StatusBadRequest)
		return
	}
	var msg string
	if _, err := a.d.SetPower(r.Context(), want); err != nil {
		msg = "Not switched: " + err.Error()
	}
	if r.PostForm.Get("from") == "top" {
		a.render(w, "top", a.top(panelView(r), a.d.Status()))
		return
	}
	a.render(w, "machine", a.machinePart(a.d.Status(), msg))
}

func (a *api) panelReclaim(w http.ResponseWriter, r *http.Request) {
	var msg string
	if err := a.d.Reclaim(r.Context()); err != nil {
		msg = "Not reclaimed: " + err.Error()
	}
	a.render(w, "machine", a.machinePart(a.d.Status(), msg))
}

// panelMark writes a mark into the raw log; an empty text marks as "mark".
func (a *api) panelMark(w http.ResponseWriter, r *http.Request) {
	if !panelForm(w, r) {
		return
	}
	text := r.PostForm.Get("text")
	if text == "" {
		text = "mark"
	}
	var msg string
	if err := a.d.Mark(text); err != nil {
		msg = "Not marked: " + err.Error()
	}
	a.render(w, "machine", a.machinePart(a.d.Status(), msg))
}
