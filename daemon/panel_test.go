package daemon

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

// panelGet fetches path as the given view ("" sends no cookie).
func panelGet(t *testing.T, h http.Handler, path, view string) *httptest.ResponseRecorder {
	t.Helper()
	return apiDoHeaders(t, h, "GET", path, "", viewCookie(view))
}

// panelPost posts form to path as a browser form does, as the given view.
func panelPost(t *testing.T, h http.Handler, path string, form url.Values, view string) *httptest.ResponseRecorder {
	t.Helper()
	hdr := viewCookie(view)
	hdr["Content-Type"] = "application/x-www-form-urlencoded"
	return apiDoHeaders(t, h, "POST", path, form.Encode(), hdr)
}

func viewCookie(view string) map[string]string {
	if view == "" {
		return map[string]string{}
	}
	return map[string]string{"Cookie": "medewi_view=" + view}
}

// wantHTML fails for each of wants that body lacks.
func wantHTML(t *testing.T, body string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(body, w) {
			t.Errorf("the page lacks %q in:\n%s", w, body)
		}
	}
}

// lacksHTML fails for each of nots that body contains.
func lacksHTML(t *testing.T, body string, nots ...string) {
	t.Helper()
	for _, n := range nots {
		if strings.Contains(body, n) {
			t.Errorf("the page contains %q in:\n%s", n, body)
		}
	}
}

// countHTML is how often what stands in body.
func countHTML(body, what string) int { return strings.Count(body, what) }

func TestPanelNumber(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]float64{"45,5": 45.5, "45.5": 45.5, "18": 18, "0": 0} {
		if v, given, err := formNumber(in); err != nil || !given || v != want {
			t.Errorf("formNumber(%q) = %v, %v, %v; want %v", in, v, given, err, want)
		}
	}
	if v, given, err := formNumber(" 18 "); err != nil || !given || v != 18 {
		t.Errorf("with spaces: %v, %v, %v", v, given, err)
	}
	if _, given, err := formNumber("  "); err != nil || given {
		t.Errorf("empty: given %v, err %v", given, err)
	}
	for _, in := range []string{"abc", "1,2,3", "NaN", "Inf", "-Inf", "1e400", "4 5"} {
		if v, _, err := formNumber(in); err == nil {
			t.Errorf("formNumber(%q) = %v, want an error", in, v)
		}
	}
}

func TestPanelFormID(t *testing.T) {
	t.Parallel()
	if id, ok := formID(" 12 "); !ok || id != 12 {
		t.Errorf("formID(12) = %d, %v", id, ok)
	}
	for _, in := range []string{"", "0", "-1", "x", "1.5"} {
		if id, ok := formID(in); ok {
			t.Errorf("formID(%q) = %d, want refused", in, id)
		}
	}
}

func TestPanelViews(t *testing.T) {
	t.Parallel()
	h := NewHandler(New(daemonConfig("127.0.0.1:1", openStore(t))), nil)

	rec := panelGet(t, h, "/", "")
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("/ = %d %v", rec.Code, rec.Header())
	}
	regular := rec.Body.String()
	wantHTML(t, regular, `id="regular"`, `id="top"`, "viewport", `/panel/static/htmx.min.js`, `/panel/static/panel.css`,
		`/panel/static/panel.js`, `action="/panel/view"`, `name="view" value="barista"`)
	lacksHTML(t, regular, `id="machine"`, `id="shots"`, `id="recipes"`)
	if other := panelGet(t, h, "/", "nonsense").Body.String(); !strings.Contains(other, `id="regular"`) {
		t.Error("an unknown cookie value does not give the regular's view")
	}

	barista := panelGet(t, h, "/", "barista").Body.String()
	wantHTML(t, barista, `id="shots"`, `id="recipes"`, `id="machine"`, `name="view" value="regular"`)
	lacksHTML(t, barista, `id="regular"`)
	if s, r, m := strings.Index(barista, `id="shots"`), strings.Index(barista, `id="recipes"`),
		strings.Index(barista, `id="machine"`); s >= r || r >= m {
		t.Errorf("order of shots, recipes, machine = %d, %d, %d", s, r, m)
	}

	rec = panelPost(t, h, "/panel/view", url.Values{"view": {"barista"}}, "")
	if rec.Code != 303 || rec.Header().Get("Location") != "/" {
		t.Fatalf("view: %d, Location %q", rec.Code, rec.Header().Get("Location"))
	}
	c := rec.Header().Get("Set-Cookie")
	for _, want := range []string{"medewi_view=barista", "Max-Age=31536000", "SameSite=Lax", "Path=/"} {
		if !strings.Contains(c, want) {
			t.Errorf("Set-Cookie %q lacks %q", c, want)
		}
	}
	if rec := panelPost(t, h, "/panel/view", url.Values{"view": {"x"}}, ""); rec.Code != 400 || rec.Header().Get("Set-Cookie") != "" {
		t.Errorf("view=x: %d, cookie %q", rec.Code, rec.Header().Get("Set-Cookie"))
	}
}

func TestPanelStatic(t *testing.T) {
	t.Parallel()
	h := NewHandler(New(daemonConfig("127.0.0.1:1", openStore(t))), nil)
	for file, ct := range map[string]string{
		"htmx.min.js": "text/javascript", "panel.js": "text/javascript", "panel.css": "text/css",
		"uplot.min.js": "text/javascript", "uplot.min.css": "text/css", "chart.js": "text/javascript",
	} {
		rec := panelGet(t, h, "/panel/static/"+file, "")
		if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), ct) || rec.Body.Len() == 0 {
			t.Errorf("%s: %d, %q, %d bytes", file, rec.Code, rec.Header().Get("Content-Type"), rec.Body.Len())
		}
		if file == "htmx.min.js" && !strings.Contains(rec.Body.String(), "htmx") {
			t.Error("htmx.min.js is not htmx")
		}
		// The templates and panel.js are written for htmx 4.
		if file == "htmx.min.js" && !strings.Contains(rec.Body.String(), `version="4.`) {
			t.Error("htmx.min.js is not htmx 4")
		}
		if file == "uplot.min.js" && !strings.Contains(rec.Body.String(), "uPlot") {
			t.Error("uplot.min.js is not uPlot")
		}
	}
	for _, file := range []string{"nope", "layout.html", "..%2Flayout.html"} {
		if rec := panelGet(t, h, "/panel/static/"+file, ""); rec.Code != 404 {
			t.Errorf("%s: %d, want 404", file, rec.Code)
		}
	}
}

// fetchedStatic are the pinned files the flake fetches; they are not ours.
var fetchedStatic = map[string]bool{"htmx.min.js": true, "uplot.min.js": true, "uplot.min.css": true}

// The panel loads nothing from another host: what medewid writes itself
// names no outside address. (htmx.min.js, uplot.min.js and uplot.min.css
// are not ours and hold namespace or licence URLs.)
func TestPanelNoOutsideResource(t *testing.T) {
	t.Parallel()
	n := 0
	err := fs.WalkDir(panelFS, "panel", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || fetchedStatic[filepath.Base(path)] {
			return err
		}
		b, err := fs.ReadFile(panelFS, path)
		if err != nil {
			return err
		}
		n++
		if s := string(b); strings.Contains(s, "http://") || strings.Contains(s, "https://") {
			t.Errorf("%s references an outside resource", path)
		}
		return nil
	})
	if err != nil || n < 5 {
		t.Fatalf("walked %d files, %v", n, err)
	}
}

// panel.js has no test of its own (the project has no JavaScript harness;
// its behaviour was checked in a browser). This pins that its three jobs
// are still wired, so that one is not dropped unnoticed.
func TestPanelScriptJobs(t *testing.T) {
	t.Parallel()
	b, err := panelFS.ReadFile("panel/static/panel.js")
	if err != nil {
		t.Fatal(err)
	}
	wantHTML(t, string(b), "function panelIdle(", `"htmx:before:swap"`, `"htmx:before:request"`,
		`"htmx:error"`, `"htmx:response:error"`, "noSwap", ".htmx-request", "details[open]", ".dirty", ".chart-busy")
}

// chart.js has no tests of its own (spec "Tests"); this pins its jobs:
// the stored selection, the elements it reads, the class that holds the
// poll, the swap it follows, the route and the nine columns it draws by.
func TestChartScriptJobs(t *testing.T) {
	t.Parallel()
	b, err := panelFS.ReadFile("panel/static/chart.js")
	if err != nil {
		t.Fatal(err)
	}
	wantHTML(t, string(b), "medewi.chart", "data-chart", "chart-busy", "htmx:after:swap", "/points?from=",
		`"t_ms"`, `"temp"`, `"setpoint"`, `"pressure"`, `"flow"`, `"heat"`, `"pressure_setpoint"`, `"volume"`, `"ticks"`)
}

// A page on another origin must not be able to act through the panel's
// forms: they need no script and no JSON content type.
func TestPanelRefusesCrossOrigin(t *testing.T) {
	t.Parallel()
	_, h, s := apiSetup(t, powerSim(idleLines(20)))
	form := url.Values{"state": {"standby"}}.Encode()
	for name, hdr := range map[string]map[string]string{
		"sec-fetch-site cross-site": {"Sec-Fetch-Site": "cross-site"},
		"origin differs from host":  {"Origin": "https://evil.example"},
	} {
		hdr["Content-Type"] = "application/x-www-form-urlencoded"
		if rec := apiDoHeaders(t, h, "POST", "/panel/power", form, hdr); rec.Code != 403 {
			t.Errorf("%s: code = %d, want 403", name, rec.Code)
		}
	}
	if p := powerSent(s.Received()); len(p) != 0 {
		t.Fatalf("sent %q on refused requests", p)
	}
	rec := apiDoHeaders(t, h, "POST", "/panel/power", url.Values{"state": {"eco"}}.Encode(), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded", "Sec-Fetch-Site": "same-origin",
	})
	if rec.Code != 200 {
		t.Fatalf("same origin: %d %s", rec.Code, rec.Body)
	}
	if p := powerSent(s.Received()); len(p) != 1 || p[0] != "MCe" {
		t.Errorf("sent %q", p)
	}
}
