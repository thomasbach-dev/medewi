package daemon

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// The panel is rendered here: Go templates for whole pages and for the
// parts of them that change, htmx (panel/static/htmx.min.js, put there by
// the flake, not in the repository) to swap the parts in place. A part is
// an element with an id that asks for itself again every panelPoll; a form
// in it posts to a /panel/ route and gets the part back. What a part shows
// is decided in Go (panelview.go), so the rules have tests.
//
//go:embed panel
var panelFS embed.FS

var panelTmpl = template.Must(template.New("panel").Funcs(template.FuncMap{
	"deg":   deg,
	"clock": func(t time.Time) string { return t.Format("15:04") },
	// f1 is a number with one decimal; num one without trailing zeros.
	"f1":  func(v float64) string { return fmt.Sprintf("%.1f", v) },
	"num": func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) },
}).ParseFS(panelFS, "panel/*.html"))

// The two views. The regular's is what a phone gets first.
const (
	viewRegular    = "regular"
	viewBarista    = "barista"
	viewCookieName = "medewi_view"
)

// panelStatic are the files served under /panel/static/, with their types.
var panelStatic = map[string]string{
	"htmx.min.js": "text/javascript; charset=utf-8",
	"panel.js":    "text/javascript; charset=utf-8",
	"panel.css":   "text/css; charset=utf-8",
	"chart.js":    "text/javascript; charset=utf-8",

	"uplot.min.js":  "text/javascript; charset=utf-8",
	"uplot.min.css": "text/css; charset=utf-8",
}

func (a *api) panelRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /{$}", a.panelPage)
	mux.HandleFunc("POST /panel/view", a.panelSetView)
	mux.HandleFunc("GET /panel/static/{file}", a.panelFile)
	mux.HandleFunc("GET /panel/top", a.panelTop)
	a.panelMachineRoutes(mux)
	a.panelMaintenanceRoutes(mux)
	a.panelRegularRoutes(mux)
	a.panelRecipeRoutes(mux)
	a.panelShotRoutes(mux)
	a.panelChartRoutes(mux)
	a.panelAdjustRoutes(mux)
	a.panelCoffeeRoutes(mux)
}

// panelView is the view the request's cookie asks for; the regular's
// without a cookie or with an unknown value.
func panelView(r *http.Request) string {
	if c, err := r.Cookie(viewCookieName); err == nil && c.Value == viewBarista {
		return viewBarista
	}
	return viewRegular
}

// render executes the template name with data. The page is built before
// anything is sent, so a failing template gives a 500 and not half a page.
func (a *api) render(w http.ResponseWriter, name string, data any) {
	var buf bytes.Buffer
	if err := panelTmpl.ExecuteTemplate(&buf, name, data); err != nil {
		slog.Error("panel: rendering", "template", name, "err", err)
		http.Error(w, "the panel could not be rendered", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(buf.Bytes())
}

// panelForm reads the request's form within the body limit; a 400 is
// answered when it cannot be read.
func panelForm(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "the form could not be read", http.StatusBadRequest)
		return false
	}
	return true
}

// formNumber reads a number as typed on a phone: a comma counts as the
// decimal point. given is false for an empty field.
func formNumber(s string) (v float64, given bool, err error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false, nil
	}
	if strings.Count(s, ",") > 1 || (strings.Contains(s, ",") && strings.Contains(s, ".")) {
		return 0, true, errors.New("not a number")
	}
	v, err = strconv.ParseFloat(strings.Replace(s, ",", ".", 1), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, true, errors.New("not a number")
	}
	return v, true, nil
}

// formID reads a positive id.
func formID(s string) (int64, bool) {
	id, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return id, err == nil && id > 0
}

// deg is a temperature with one decimal; "?" when unknown.
func deg(v *float64) string {
	if v == nil {
		return "?"
	}
	return fmt.Sprintf("%.1f", *v)
}

// pageData is what a whole page shows: the view, the top line and the
// view's parts.
type pageData struct {
	View        string
	Other       string // the view the link at the bottom switches to
	Top         topData
	Regular     regularData
	Shots       shotsData
	Recipes     recipesData
	Machine     machineData
	Maintenance maintenanceData
}

func (a *api) panelPage(w http.ResponseWriter, r *http.Request) {
	view := panelView(r)
	st := a.d.Status()
	p := pageData{View: view, Other: viewBarista, Top: a.top(view, st)}
	var err error
	if view == viewBarista {
		p.Other = viewRegular
		p.Machine = a.machinePart(st, "")
		if p.Shots, err = a.shotsPart(r.Context()); err == nil {
			p.Recipes, err = a.recipesPart(r.Context(), "")
		}
		if err == nil {
			p.Maintenance, err = a.maintenancePart(r.Context())
		}
	} else {
		p.Regular, err = a.regularPart(r.Context(), "")
	}
	if err != nil {
		panelFail(w, err)
		return
	}
	a.render(w, "page", p)
}

func (a *api) panelSetView(w http.ResponseWriter, r *http.Request) {
	if !panelForm(w, r) {
		return
	}
	view := r.PostForm.Get("view")
	if view != viewRegular && view != viewBarista {
		http.Error(w, "view: want regular or barista", http.StatusBadRequest)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: viewCookieName, Value: view, Path: "/", MaxAge: 365 * 24 * 60 * 60,
		SameSite: http.SameSiteLaxMode, HttpOnly: true,
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (a *api) panelFile(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	ct, ok := panelStatic[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	b, err := panelFS.ReadFile("panel/static/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", ct)
	_, _ = w.Write(b)
}

// topData is the top line: the regular's three states, or the barista's
// mode and temperatures.
type topData struct {
	View string
	topLine
	Power          PowerState
	Ready          bool
	Temp, Setpoint *float64
}

func (a *api) top(view string, st Status) topData {
	return topData{
		View: view, topLine: regularTop(st),
		Power: st.Power, Ready: st.Ready, Temp: st.Temp, Setpoint: st.Setpoint,
	}
}

func (a *api) panelTop(w http.ResponseWriter, r *http.Request) {
	a.render(w, "top", a.top(panelView(r), a.d.Status()))
}
