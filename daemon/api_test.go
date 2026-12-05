package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/brew"
	"github.com/thomasbach-dev/medewi/sim"
	"github.com/thomasbach-dev/medewi/store"
)

func f64(v float64) *float64 { return &v }

// apiDo performs one request against h; a POST carries a JSON Content-Type.
func apiDo(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var hdr map[string]string
	if method == http.MethodPost {
		hdr = map[string]string{"Content-Type": "application/json"}
	}
	return apiDoHeaders(t, h, method, path, body, hdr)
}

// apiDoHeaders performs one request against h with exactly the given headers.
func apiDoHeaders(t *testing.T, h http.Handler, method, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// apiSetup runs a daemon on the sim, waits until it is active and returns
// its handler.
func apiSetup(t *testing.T, cfg sim.Config, tune ...func(*tuning)) (*Daemon, http.Handler, *sim.Server) {
	t.Helper()
	s := startSim(t, cfg)
	d, _ := runDaemon(t, daemonConfig(s.Addr().String(), openStore(t)), tune...)
	waitActive(t, d)
	return d, NewHandler(d, nil), s
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return v
}

func TestAPIStatus(t *testing.T) {
	t.Parallel()
	_, h, _ := apiSetup(t, simConfig(idleLines(20)))
	rec := apiDo(t, h, "GET", "/api/status", "")
	if rec.Code != 200 {
		t.Fatalf("code = %d", rec.Code)
	}
	m := decode[map[string]any](t, rec)
	for _, k := range []string{"connected", "spec_ok", "ready", "machine_ready", "brew_open", "power", "firmware", "temp", "setpoint", "last_brew", "display", "released_until", "apply"} {
		if _, ok := m[k]; !ok {
			t.Errorf("status lacks key %q: %v", k, m)
		}
	}
	if len(m) != 13 {
		t.Errorf("status has %d keys, want 13: %v", len(m), m)
	}
	if m["power"] != "active" || m["connected"] != true || m["spec_ok"] != true {
		t.Errorf("status = %v", m)
	}
	if m["temp"] != 93.0 || m["last_brew"] != nil {
		t.Errorf("temp/last_brew = %v / %v", m["temp"], m["last_brew"])
	}
}

func TestAPIStatusUnknownIsNull(t *testing.T) {
	t.Parallel()
	d := New(daemonConfig("127.0.0.1:1", openStore(t)))
	m := decode[map[string]any](t, apiDo(t, NewHandler(d, nil), "GET", "/api/status", ""))
	if m["temp"] != nil || m["setpoint"] != nil || m["connected"] != false {
		t.Errorf("status = %v", m)
	}
}

func TestAPIPower(t *testing.T) {
	t.Parallel()
	_, h, s := apiSetup(t, powerSim(idleLines(20)))
	rec := apiDo(t, h, "POST", "/api/power", `{"state":"eco"}`)
	if rec.Code != 200 {
		t.Fatalf("code = %d, body %s", rec.Code, rec.Body)
	}
	if m := decode[map[string]any](t, rec); m["ok"] != true || m["state"] != "eco" {
		t.Errorf("body = %v", m)
	}
	if p := powerSent(s.Received()); len(p) != 1 || p[0] != "MCe" {
		t.Errorf("sent %q", p)
	}
}

// TestAPIPowerCrossOrigin: a browser page on another origin must not be
// able to switch the machine, even with a "simple" (non-preflighted) POST.
func TestAPIPowerCrossOrigin(t *testing.T) {
	t.Parallel()
	_, h, s := apiSetup(t, powerSim(idleLines(20)))
	const body = `{"state":"standby"}`
	for name, hdr := range map[string]map[string]string{
		"sec-fetch-site cross-site": {"Content-Type": "application/json", "Sec-Fetch-Site": "cross-site"},
		"origin differs from host":  {"Content-Type": "application/json", "Origin": "https://evil.example"},
	} {
		if rec := apiDoHeaders(t, h, "POST", "/api/power", body, hdr); rec.Code != 403 {
			t.Errorf("%s: code = %d, want 403", name, rec.Code)
		}
	}
	for name, ct := range map[string]string{
		"text/plain": "text/plain", "form": "application/x-www-form-urlencoded", "none": "",
	} {
		hdr := map[string]string{}
		if ct != "" {
			hdr["Content-Type"] = ct
		}
		if rec := apiDoHeaders(t, h, "POST", "/api/power", body, hdr); rec.Code != 415 {
			t.Errorf("%s: code = %d, want 415", name, rec.Code)
		}
	}
	if p := powerSent(s.Received()); len(p) != 0 {
		t.Fatalf("sent %q on refused requests", p)
	}
	// Same origin, JSON with a charset: accepted.
	rec := apiDoHeaders(t, h, "POST", "/api/power", `{"state":"eco"}`, map[string]string{
		"Content-Type": "application/json; charset=utf-8", "Sec-Fetch-Site": "same-origin",
	})
	if rec.Code != 200 {
		t.Fatalf("same-origin: code = %d, body %s", rec.Code, rec.Body)
	}
	if p := powerSent(s.Received()); len(p) != 1 || p[0] != "MCe" {
		t.Errorf("sent %q", p)
	}
}

func TestAPIPowerBadRequests(t *testing.T) {
	t.Parallel()
	_, h, s := apiSetup(t, powerSim(idleLines(20)))
	for name, body := range map[string]string{
		"not json":      `nope`,
		"empty":         ``,
		"unknown state": `{"state":"turbo"}`,
		"missing state": `{}`,
		"too large":     `{"state":"` + strings.Repeat("a", 4096) + `"}`,
	} {
		if rec := apiDo(t, h, "POST", "/api/power", body); rec.Code != 400 {
			t.Errorf("%s: code = %d, want 400", name, rec.Code)
		}
	}
	if p := powerSent(s.Received()); len(p) != 0 {
		t.Errorf("sent %q on bad requests", p)
	}
}

func TestAPIPowerErrorStatus(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		cfg  func() sim.Config
		prep func(t *testing.T, s *sim.Server, d *Daemon)
		want int
	}{
		{
			"brew open", func() sim.Config { return powerSim(pumpLines(20)) },
			func(t *testing.T, _ *sim.Server, d *Daemon) {
				waitFor(t, "brew open", func() bool { return d.Status().BrewOpen })
			}, 409,
		},
		{"spec mismatch", func() sim.Config {
			cfg := powerSim(idleLines(20))
			cfg.Responses = map[string][]string{"MC?": {"XML=other"}}
			return cfg
		}, func(t *testing.T, s *sim.Server, d *Daemon) {
			waitFor(t, "connected and MC? sent", func() bool {
				return d.Status().Connected && count(s.Received(), "MC?") > 0
			})
		}, 409},
		{"no report yet", noReportSim, func(t *testing.T, _ *sim.Server, d *Daemon) { waitSpecOK(t, d) }, 503},
		{
			"disconnected", func() sim.Config { return powerSim(idleLines(20)) },
			func(t *testing.T, s *sim.Server, d *Daemon) {
				waitActive(t, d)
				_ = s.Stop()
				waitFor(t, "disconnected", func() bool { return !d.Status().Connected })
			}, 503,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := startSim(t, tc.cfg())
			d, _ := runDaemon(t, daemonConfig(s.Addr().String(), openStore(t)), shortDumps)
			tc.prep(t, s, d)
			h := NewHandler(d, nil)
			if rec := apiDo(t, h, "POST", "/api/power", `{"state":"eco"}`); rec.Code != tc.want {
				t.Errorf("power code = %d, want %d (%s)", rec.Code, tc.want, rec.Body)
			}
			wantBackup := tc.want
			if tc.name == "spec mismatch" {
				wantBackup = 503 // dumps on a mismatched connection are refused as disconnected
			}
			for _, p := range []string{"/api/backup/mcu", "/api/backup/mcm"} {
				if rec := apiDo(t, h, "GET", p, ""); rec.Code != wantBackup {
					t.Errorf("%s code = %d, want %d", p, rec.Code, wantBackup)
				}
			}
		})
	}
}

func TestAPIPowerVerifyFailed(t *testing.T) {
	t.Parallel()
	_, h, _ := apiSetup(t, simConfig(idleLines(20)), func(k *tuning) { k.verifyTimeout = 300 * time.Millisecond }) // MCe changes nothing
	rec := apiDo(t, h, "POST", "/api/power", `{"state":"eco"}`)
	if rec.Code != 504 {
		t.Fatalf("code = %d, want 504", rec.Code)
	}
	if m := decode[map[string]any](t, rec); m["ok"] != false || m["state"] != "active" {
		t.Errorf("body = %v", m)
	}
}

func TestAPIMethodRestrictions(t *testing.T) {
	t.Parallel()
	_, h, _ := apiSetup(t, simConfig(idleLines(20)))
	for _, tc := range [][2]string{
		{"GET", "/api/power"},
		{"GET", "/api/release"},
		{"GET", "/api/reclaim"},
		{"POST", "/api/status"},
		{"POST", "/api/brews"},
		{"POST", "/api/backup/mcm"},
		{"POST", "/healthz"},
		{"POST", "/"},
	} {
		if rec := apiDo(t, h, tc[0], tc[1], ""); rec.Code != 405 {
			t.Errorf("%s %s = %d, want 405", tc[0], tc[1], rec.Code)
		}
	}
	if rec := apiDo(t, h, "GET", "/nope", ""); rec.Code != 404 {
		t.Errorf("GET /nope = %d, want 404", rec.Code)
	}
}

// A brew whose volume is unknown (issue #67) has volume_ml null, not 0.
func TestAPIBrewUnknownVolume(t *testing.T) {
	t.Parallel()
	d, h, _ := apiSetup(t, simConfig(idleLines(20)))
	ctx := context.Background()
	at := time.Date(2026, 11, 20, 5, 24, 16, 0, time.UTC)
	id, err := d.Store().BeginBrew(ctx, at)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Store().FinishBrew(ctx, id, brew.Summary{
		StartedAt: at, EndedAt: at.Add(20 * time.Second), Kind: brew.Flush,
		Duration: 20 * time.Second, VolumeML: 999, VolumeUnknown: true,
	}); err != nil {
		t.Fatal(err)
	}
	bs := decode[[]map[string]any](t, apiDo(t, h, "GET", "/api/brews", ""))
	if len(bs) != 1 {
		t.Fatalf("brews = %v, want one", bs)
	}
	if v, ok := bs[0]["volume_ml"]; !ok || v != nil {
		t.Errorf("volume_ml = %v (present %v), want null", v, ok)
	}
}

// seedBrews stores two finished brews; the second has a masked point.
func seedBrews(t *testing.T, d *Daemon) {
	t.Helper()
	ctx := context.Background()
	st := d.Store()
	start := time.Date(2026, 11, 3, 8, 0, 0, 0, time.UTC)
	for i := range 2 {
		at := start.Add(time.Duration(i) * time.Hour)
		id, err := st.BeginBrew(ctx, at)
		if err != nil {
			t.Fatal(err)
		}
		pts := []brew.Sample{{At: at, Temp: f64(93.5), Setpoint: f64(93), Pressure: f64(8.5), Flow: f64(1.5), Heat: f64(40)}}
		if i == 1 {
			pts = append(pts, brew.Sample{At: at.Add(250 * time.Millisecond), Temp: f64(93.2), Pressure: f64(9)})
		}
		if err := st.AddPoints(ctx, id, at, pts); err != nil {
			t.Fatal(err)
		}
		if err := st.FinishBrew(ctx, id, brew.Summary{
			StartedAt: at, EndedAt: at.Add(28 * time.Second),
			Kind: brew.Shot, Duration: 28 * time.Second, PeakBar: 9.1, VolumeML: 36,
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAPIBrews(t *testing.T) {
	t.Parallel()
	d, h, _ := apiSetup(t, simConfig(idleLines(20)))
	seedBrews(t, d)

	rec := apiDo(t, h, "GET", "/api/brews", "")
	if rec.Code != 200 {
		t.Fatalf("code = %d", rec.Code)
	}
	bs := decode[[]map[string]any](t, rec)
	if len(bs) != 2 || bs[0]["id"].(float64) < bs[1]["id"].(float64) {
		t.Fatalf("brews = %v, want 2 newest first", bs)
	}
	b := bs[0]
	for _, k := range []string{"id", "started_at", "ended_at", "kind", "duration_s", "peak_bar", "volume_ml", "notes"} {
		if _, ok := b[k]; !ok {
			t.Errorf("brew lacks key %q", k)
		}
	}
	if len(b) != 8 || b["kind"] != "shot" || b["duration_s"] != 28.0 || b["peak_bar"] != 9.1 || b["volume_ml"] != 36.0 {
		t.Errorf("brew = %v", b)
	}
	if ts, err := time.Parse(time.RFC3339, b["started_at"].(string)); err != nil || ts.Hour() != 9 {
		t.Errorf("started_at = %v (%v)", b["started_at"], err)
	}
	if _, err := time.Parse(time.RFC3339, b["ended_at"].(string)); err != nil {
		t.Errorf("ended_at = %v", b["ended_at"])
	}

	if bs := decode[[]map[string]any](t, apiDo(t, h, "GET", "/api/brews?limit=1", "")); len(bs) != 1 {
		t.Errorf("limit=1 gave %d brews", len(bs))
	}
	if rec := apiDo(t, h, "GET", "/api/brews?limit=500", ""); rec.Code != 200 {
		t.Errorf("limit=500 = %d", rec.Code)
	}
	for _, q := range []string{"0", "x", "-1", "501", ""} {
		want := 400
		if q == "" {
			want = 200 // limit= present but empty: default
		}
		if rec := apiDo(t, h, "GET", "/api/brews?limit="+q, ""); rec.Code != want {
			t.Errorf("limit=%q = %d, want %d", q, rec.Code, want)
		}
	}
}

func TestAPIBrewsEmptyIsArray(t *testing.T) {
	t.Parallel()
	_, h, _ := apiSetup(t, simConfig(idleLines(20)))
	if body := strings.TrimSpace(apiDo(t, h, "GET", "/api/brews", "").Body.String()); body != "[]" {
		t.Errorf("body = %q, want []", body)
	}
}

func TestAPIPoints(t *testing.T) {
	t.Parallel()
	d, h, _ := apiSetup(t, simConfig(idleLines(20)))
	seedBrews(t, d)
	bs, _ := d.Store().Brews(context.Background(), 1)
	path := "/api/brews/" + itoa(bs[0].ID) + "/points"

	rec := apiDo(t, h, "GET", path, "")
	if rec.Code != 200 {
		t.Fatalf("code = %d", rec.Code)
	}
	pts := decode[[]map[string]any](t, rec)
	if len(pts) != 2 || len(pts[0]) != 6 || pts[0]["t_ms"] != 0.0 || pts[0]["heat"] != 40.0 || pts[1]["setpoint"] != nil {
		t.Errorf("points = %v", pts)
	}

	rec = apiDo(t, h, "GET", path+"?format=csv", "")
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Errorf("Content-Type = %q", ct)
	}
	want := "t_ms,temp,setpoint,pressure,flow,heat\n0,93.5,93,8.5,1.5,40\n250,93.2,,9,,\n"
	if rec.Body.String() != want {
		t.Errorf("csv = %q, want %q", rec.Body.String(), want)
	}

	for _, p := range []string{"/api/brews/9999/points", "/api/brews/abc/points", "/api/brews/9999/points?format=csv"} {
		if rec := apiDo(t, h, "GET", p, ""); rec.Code != 404 {
			t.Errorf("%s = %d, want 404", p, rec.Code)
		}
	}
	if rec := apiDo(t, h, "GET", path+"?format=xml", ""); rec.Code != 400 {
		t.Errorf("format=xml = %d, want 400", rec.Code)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// notesOf returns the notes of brew id from GET /api/brews.
func notesOf(t *testing.T, h http.Handler, id int64) string {
	t.Helper()
	for _, b := range decode[[]map[string]any](t, apiDo(t, h, "GET", "/api/brews", "")) {
		if b["id"] == float64(id) {
			return b["notes"].(string)
		}
	}
	t.Fatalf("brew %d not listed", id)
	return ""
}

// TestAPIBrewNote: a note can be set, changed and cleared; it shows in
// /api/brews and only touches its own brew.
func TestAPIBrewNote(t *testing.T) {
	t.Parallel()
	d, h, _ := apiSetup(t, simConfig(idleLines(20)))
	seedBrews(t, d)
	bs, _ := d.Store().Brews(context.Background(), 2)
	id, other := bs[1].ID, bs[0].ID
	path := "/api/brews/" + itoa(id) + "/note"

	for _, text := range []string{"sour – grind finer ☕", "  balanced  ", ""} {
		body, _ := json.Marshal(map[string]string{"text": text})
		rec := apiDo(t, h, "POST", path, string(body))
		if rec.Code != 200 {
			t.Fatalf("%q: code = %d, body %s", text, rec.Code, rec.Body)
		}
		if m := decode[map[string]any](t, rec); m["ok"] != true || m["id"] != float64(id) || m["notes"] != text {
			t.Errorf("%q: reply = %v", text, m)
		}
		if got := notesOf(t, h, id); got != text {
			t.Errorf("notes = %q, want %q", got, text)
		}
		if got := notesOf(t, h, other); got != "" {
			t.Errorf("other brew's notes = %q, want empty", got)
		}
	}
}

func TestAPIBrewNoteBadRequests(t *testing.T) {
	t.Parallel()
	d, h, _ := apiSetup(t, simConfig(idleLines(20)))
	seedBrews(t, d)
	bs, _ := d.Store().Brews(context.Background(), 1)
	id := bs[0].ID
	path := "/api/brews/" + itoa(id) + "/note"
	if rec := apiDo(t, h, "POST", path, `{"text":"keep"}`); rec.Code != 200 {
		t.Fatalf("code = %d", rec.Code)
	}

	for name, c := range map[string]struct {
		path, body string
		code       int
	}{
		"text missing":        {path, `{}`, 400},
		"text null":           {path, `{"text":null}`, 400},
		"not JSON":            {path, `sour`, 400},
		"201 bytes":           {path, `{"text":"` + strings.Repeat("a", 201) + `"}`, 400},
		"newline":             {path, `{"text":"a\nb"}`, 400},
		"carriage return":     {path, `{"text":"a\rb"}`, 400},
		"tab":                 {path, `{"text":"a\tb"}`, 400},
		"NUL":                 {path, `{"text":"a\u0000b"}`, 400},
		"DEL":                 {path, "{\"text\":\"a\x7fb\"}", 400},
		"C1 control":          {path, `{"text":"a\u0085b"}`, 400},
		"line separator":      {path, `{"text":"a\u2028b"}`, 400},
		"paragraph separator": {path, `{"text":"a\u2029b"}`, 400},
		"invalid UTF-8":       {path, "{\"text\":\"a\xffb\"}", 400},
		"lone surrogate":      {path, `{"text":"a\udc00b"}`, 400},
		"body over 1 KiB":     {path, `{"text":"a","pad":"` + strings.Repeat("x", 1100) + `"}`, 400},
		"unknown brew":        {"/api/brews/9999/note", `{"text":"x"}`, 404},
		"id not a number":     {"/api/brews/abc/note", `{"text":"x"}`, 404},
		"id zero":             {"/api/brews/0/note", `{"text":"x"}`, 404},
		"id beyond int64 max": {"/api/brews/99999999999999999999/note", `{"text":"x"}`, 404},
	} {
		rec := apiDo(t, h, "POST", c.path, c.body)
		if rec.Code != c.code {
			t.Errorf("%s: code = %d, want %d (body %s)", name, rec.Code, c.code, rec.Body)
			continue
		}
		if m := decode[map[string]any](t, rec); m["ok"] != false || m["error"] == "" {
			t.Errorf("%s: reply = %v", name, m)
		}
	}
	// 200 bytes of multi-byte text is still fine.
	long := strings.Repeat("ä", 100)
	if rec := apiDo(t, h, "POST", path, `{"text":"`+long+`"}`); rec.Code != 200 {
		t.Errorf("200 bytes: code = %d, body %s", rec.Code, rec.Body)
	}
	if got := notesOf(t, h, id); got != long {
		t.Errorf("notes = %q after refused requests, want %q", got, long)
	}
	if rec := apiDo(t, h, "GET", path, ""); rec.Code != 405 {
		t.Errorf("GET %s = %d, want 405", path, rec.Code)
	}
}

// TestAPIBrewNoteCrossOrigin: like the other writes, a note is refused
// from another origin and without a JSON content type.
func TestAPIBrewNoteCrossOrigin(t *testing.T) {
	t.Parallel()
	d, h, _ := apiSetup(t, simConfig(idleLines(20)))
	seedBrews(t, d)
	bs, _ := d.Store().Brews(context.Background(), 1)
	path := "/api/brews/" + itoa(bs[0].ID) + "/note"
	const body = `{"text":"x"}`
	if rec := apiDoHeaders(t, h, "POST", path, body, map[string]string{
		"Content-Type": "application/json", "Sec-Fetch-Site": "cross-site",
	}); rec.Code != 403 {
		t.Errorf("cross-site: code = %d, want 403", rec.Code)
	}
	if rec := apiDoHeaders(t, h, "POST", path, body, map[string]string{"Content-Type": "text/plain"}); rec.Code != 415 {
		t.Errorf("text/plain: code = %d, want 415", rec.Code)
	}
	if got := notesOf(t, h, bs[0].ID); got != "" {
		t.Errorf("notes = %q after refused requests", got)
	}
}

// TestAPIBrewNoteSurvivesRestart: a note set over the API is still listed
// by a new daemon on the same database.
func TestAPIBrewNoteSurvivesRestart(t *testing.T) {
	t.Parallel()
	s := startSim(t, simConfig(idleLines(20)))
	dbPath := filepath.Join(t.TempDir(), "medewi.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	d, stop := runDaemon(t, daemonConfig(s.Addr().String(), st))
	waitActive(t, d)
	seedBrews(t, d)
	bs, _ := st.Brews(context.Background(), 1)
	id := bs[0].ID
	if rec := apiDo(t, NewHandler(d, nil), "POST", "/api/brews/"+itoa(id)+"/note", `{"text":"syrupy"}`); rec.Code != 200 {
		t.Fatalf("code = %d, body %s", rec.Code, rec.Body)
	}
	stop()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st2, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st2.Close() })
	d2, _ := runDaemon(t, daemonConfig(s.Addr().String(), st2))
	waitActive(t, d2)
	if got := notesOf(t, NewHandler(d2, nil), id); got != "syrupy" {
		t.Errorf("notes after restart = %q, want syrupy", got)
	}
}

func TestAPIBackup(t *testing.T) {
	t.Parallel()
	_, h, s := apiSetup(t, dumpSim(idleLines(20), fakeMCm), shortDumps)

	rec := apiDo(t, h, "GET", "/api/backup/mcm", "")
	if rec.Code != 200 {
		t.Fatalf("code = %d, body %s", rec.Code, rec.Body)
	}
	// Newline-terminated, so concatenated dumps keep their last line whole.
	if got := rec.Body.String(); got != strings.Join(fakeMCm, "\n")+"\n" {
		t.Errorf("body = %q", got)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/plain; charset=iso-8859-1" {
		t.Errorf("Content-Type = %q", ct)
	}
	if rec.Header().Get("X-Medewi-Firmware") != "3.2" || rec.Header().Get("X-Medewi-Lines") != "3" {
		t.Errorf("headers = %v", rec.Header())
	}

	rec = apiDo(t, h, "GET", "/api/backup/mcu", "")
	// Byte-identical to the machine's reply, Latin-1 0xB0 included.
	if got := rec.Body.String(); rec.Code != 200 || got != strings.Join(fakeMCu, "\n")+"\n" || !strings.Contains(got, "\xb0") ||
		rec.Header().Get("X-Medewi-Lines") != strconv.Itoa(len(fakeMCu)) ||
		rec.Header().Get("Content-Type") != "text/plain; charset=iso-8859-1" {
		t.Errorf("mcu = %d %v %q", rec.Code, rec.Header(), rec.Body)
	}
	assertOnlyAllowed(t, s, "MCm", "MCu")
}

func TestAPIBackupIncomplete(t *testing.T) {
	t.Parallel()
	_, h, _ := apiSetup(t, dumpSim(idleLines(20), fakeMCm[:2]), shortDumps)
	rec := apiDo(t, h, "GET", "/api/backup/mcm", "")
	if rec.Code != 502 {
		t.Errorf("code = %d, want 502", rec.Code)
	}
	if rec.Header().Get("X-Medewi-Lines") != "" || strings.Contains(rec.Body.String(), ":10000000") {
		t.Errorf("incomplete dump leaked: %v %q", rec.Header(), rec.Body)
	}
}

func TestAPIBackupMCuGlued(t *testing.T) {
	t.Parallel()
	cfg := dumpSim(idleLines(20), fakeMCm)
	cfg.Responses["MCu"] = gluedMCu()
	_, h, _ := apiSetup(t, cfg, shortDumps)
	rec := apiDo(t, h, "GET", "/api/backup/mcu", "")
	if rec.Code != 502 || rec.Header().Get("X-Medewi-Lines") != "" || strings.Contains(rec.Body.String(), "Alpha") {
		t.Errorf("glued mcu = %d %v %q, want 502 and no dump", rec.Code, rec.Header(), rec.Body)
	}
}

func TestAPIBackupBrewOpen(t *testing.T) {
	t.Parallel()
	s := startSim(t, dumpSim(pumpLines(30), fakeMCm))
	d, _ := runDaemon(t, daemonConfig(s.Addr().String(), openStore(t)), shortDumps)
	waitFor(t, "brew open", func() bool { return d.Status().BrewOpen })
	if rec := apiDo(t, NewHandler(d, nil), "GET", "/api/backup/mcm", ""); rec.Code != 409 {
		t.Errorf("code = %d, want 409", rec.Code)
	}
}

func TestAPIMiscRoutes(t *testing.T) {
	t.Parallel()
	d := New(daemonConfig("127.0.0.1:1", openStore(t)))
	m := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "metrics-body") })
	h := NewHandler(d, m)

	if rec := apiDo(t, h, "GET", "/metrics", ""); rec.Code != 200 || rec.Body.String() != "metrics-body" {
		t.Errorf("/metrics = %d %q", rec.Code, rec.Body)
	}
	if rec := apiDo(t, NewHandler(d, nil), "GET", "/metrics", ""); rec.Code != 404 {
		t.Errorf("/metrics without handler = %d, want 404", rec.Code)
	}
	if rec := apiDo(t, h, "GET", "/healthz", ""); rec.Code != 200 || rec.Body.String() != "ok" {
		t.Errorf("/healthz = %d %q", rec.Code, rec.Body)
	}
	rec := apiDo(t, h, "GET", "/", "")
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("/ = %d %v", rec.Code, rec.Header())
	}
	body := rec.Body.String()
	for _, want := range []string{"/api/power", "/api/status", "/api/mark", "machine_ready", "viewport", "2000", `"Content-Type": "application/json"`} {
		if !strings.Contains(body, want) {
			t.Errorf("panel lacks %q", want)
		}
	}
	if strings.Contains(body, "http://") || strings.Contains(body, "https://") {
		t.Error("panel references an external resource")
	}
}

func TestPanelHasReclaim(t *testing.T) {
	t.Parallel()
	_, h, _ := apiSetup(t, powerSim(idleLines(20)))
	body := apiDo(t, h, "GET", "/", "").Body.String()
	for _, want := range []string{`id="reclaim"`, "/api/reclaim", "released_until", `"Machine released until "`} {
		if !strings.Contains(body, want) {
			t.Errorf("panel lacks %q", want)
		}
	}
	if strings.Contains(body, "/api/release\"") {
		t.Error("panel must not offer a release button")
	}
}

func TestAPIRelease(t *testing.T) {
	t.Parallel()
	_, h, _ := apiSetup(t, powerSim(idleLines(20)))
	until := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	rec := apiDo(t, h, "POST", "/api/release", `{"until":"`+until.Format(time.RFC3339)+`"}`)
	if rec.Code != 200 {
		t.Fatalf("code = %d, body %s", rec.Code, rec.Body)
	}
	m := decode[map[string]any](t, rec)
	if m["ok"] != true || m["banner"] != true {
		t.Errorf("body = %v", m)
	}
	if got, _ := time.Parse(time.RFC3339, m["until"].(string)); !got.Equal(until) {
		t.Errorf("until = %v, want %v", m["until"], until)
	}
	st := decode[map[string]any](t, apiDo(t, h, "GET", "/api/status", ""))
	if st["released_until"] == nil || st["connected"] != false {
		t.Errorf("status = %v", st)
	}
	rec = apiDo(t, h, "POST", "/api/power", `{"state":"eco"}`)
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), "released until") {
		t.Errorf("power: code = %d, body %s", rec.Code, rec.Body)
	}
	if rec := apiDo(t, h, "GET", "/api/backup/mcu", ""); rec.Code != 409 {
		t.Errorf("backup code = %d", rec.Code)
	}
	rec = apiDo(t, h, "POST", "/api/reclaim", `{}`)
	if rec.Code != 200 || decode[map[string]any](t, rec)["ok"] != true {
		t.Fatalf("reclaim: code = %d, body %s", rec.Code, rec.Body)
	}
	if st := decode[map[string]any](t, apiDo(t, h, "GET", "/api/status", "")); st["released_until"] != nil {
		t.Errorf("released_until = %v after reclaim", st["released_until"])
	}
}

func TestAPIReleaseBadInput(t *testing.T) {
	t.Parallel()
	_, h, _ := apiSetup(t, powerSim(idleLines(20)))
	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	for name, body := range map[string]string{
		"missing until": `{}`,
		"past":          `{"until":"` + past + `"}`,
		"not a time":    `{"until":"tomorrow"}`,
	} {
		if rec := apiDo(t, h, "POST", "/api/release", body); rec.Code != 400 {
			t.Errorf("%s: code = %d, want 400 (%s)", name, rec.Code, rec.Body)
		}
	}
	for _, path := range []string{"/api/release", "/api/reclaim"} {
		body := `{}`
		if rec := apiDoHeaders(t, h, "POST", path, body, nil); rec.Code != 415 {
			t.Errorf("%s no content type: code = %d, want 415", path, rec.Code)
		}
		hdr := map[string]string{"Content-Type": "application/json", "Sec-Fetch-Site": "cross-site"}
		if rec := apiDoHeaders(t, h, "POST", path, body, hdr); rec.Code != 403 {
			t.Errorf("%s cross-origin: code = %d, want 403", path, rec.Code)
		}
	}
	if st := decode[map[string]any](t, apiDo(t, h, "GET", "/api/status", "")); st["released_until"] != nil {
		t.Errorf("released after bad input: %v", st)
	}
}

func TestAPIReleaseStoreError(t *testing.T) {
	t.Parallel()
	s := startSim(t, powerSim(idleLines(20)))
	st := openStore(t)
	d, _ := runDaemon(t, daemonConfig(s.Addr().String(), st))
	waitActive(t, d)
	h := NewHandler(d, nil)
	_ = st.Close()
	until := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	rec := apiDo(t, h, "POST", "/api/release", `{"until":"`+until+`"}`)
	if rec.Code != 500 {
		t.Fatalf("code = %d, body %s", rec.Code, rec.Body)
	}
	if got := decode[map[string]any](t, rec)["error"]; got != ErrReleaseStore.Error() {
		t.Errorf("error = %v, want %q", got, ErrReleaseStore)
	}
	if got := d.Status(); got.ReleasedUntil != nil || !got.Connected {
		t.Errorf("after a failed release: released_until = %v, connected = %v", got.ReleasedUntil, got.Connected)
	}
}

// A store write that runs into its deadline is a store failure (500), not
// a client that went away.
func TestAPIReleaseStoreTimeout(t *testing.T) {
	t.Parallel()
	d, h, _ := apiSetup(t, powerSim(idleLines(20)), func(k *tuning) {
		k.releaseStoreWrite = func(context.Context, func(context.Context) error) error {
			return fmt.Errorf("sqlite: %w", context.DeadlineExceeded)
		}
	})
	until := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	rec := apiDo(t, h, "POST", "/api/release", `{"until":"`+until+`"}`)
	if rec.Code != 500 {
		t.Fatalf("code = %d, body %q", rec.Code, rec.Body)
	}
	if got := decode[map[string]any](t, rec)["error"]; got != ErrReleaseStore.Error() {
		t.Errorf("error = %v, want %q", got, ErrReleaseStore)
	}
	if got := d.Status(); got.ReleasedUntil != nil || !got.Connected {
		t.Errorf("after a failed release: released_until = %v, connected = %v", got.ReleasedUntil, got.Connected)
	}
}

func TestAPIReclaimNothingReleased(t *testing.T) {
	t.Parallel()
	d, h, _ := apiSetup(t, powerSim(idleLines(20)))
	rec := apiDo(t, h, "POST", "/api/reclaim", `{}`)
	if rec.Code != 200 || decode[map[string]any](t, rec)["ok"] != true {
		t.Fatalf("code = %d, body %s", rec.Code, rec.Body)
	}
	if got := d.Status(); got.ReleasedUntil != nil || !got.Connected {
		t.Errorf("released_until = %v, connected = %v", got.ReleasedUntil, got.Connected)
	}
}

func TestAPIReclaimStoreError(t *testing.T) {
	t.Parallel()
	s := startSim(t, powerSim(idleLines(20)))
	st := openStore(t)
	d, _ := runDaemon(t, daemonConfig(s.Addr().String(), st), shortBanner)
	waitActive(t, d)
	h := NewHandler(d, nil)
	until := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	if rec := apiDo(t, h, "POST", "/api/release", `{"until":"`+until+`"}`); rec.Code != 200 {
		t.Fatalf("release: code = %d, body %s", rec.Code, rec.Body)
	}
	_ = st.Close()
	rec := apiDo(t, h, "POST", "/api/reclaim", `{}`)
	if rec.Code != 500 {
		t.Fatalf("code = %d, body %s", rec.Code, rec.Body)
	}
	if got := decode[map[string]any](t, rec)["error"]; got != ErrReleaseStore.Error() {
		t.Errorf("error = %v, want %q", got, ErrReleaseStore)
	}
	if got := d.Status(); got.ReleasedUntil == nil || got.Connected {
		t.Errorf("after a failed reclaim: released_until = %v, connected = %v", got.ReleasedUntil, got.Connected)
	}
}
