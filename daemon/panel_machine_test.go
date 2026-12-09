package daemon

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestPanelMachine(t *testing.T) {
	t.Parallel()
	_, h, s := apiSetup(t, powerSim(idleLines(20)))
	rec := panelGet(t, h, "/panel/machine", "barista")
	if rec.Code != 200 {
		t.Fatalf("machine: %d %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	wantHTML(t, body, `<section id="machine"`, `hx-get="/panel/machine"`, `hx-trigger="every 2s [panelIdle(this)]"`,
		"active", "93.0 / 93.0", "connected",
		`hx-post="/panel/power"`, `name="state" value="active"`, `name="state" value="eco"`, `name="state" value="standby"`,
		`hx-post="/panel/mark"`, `name="text"`, `placeholder="what just happened?"`)
	lacksHTML(t, body, `role="alert"`, `id="apply"`, `/panel/reclaim`, "<html")

	rec = panelPost(t, h, "/panel/power", url.Values{"state": {"eco"}}, "barista")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `<section id="machine"`) {
		t.Fatalf("power: %d %s", rec.Code, rec.Body)
	}
	if p := powerSent(s.Received()); len(p) != 1 || p[0] != "MCe" {
		t.Errorf("sent %q", p)
	}
	for _, state := range []string{"cold", "", "unknown"} {
		if rec := panelPost(t, h, "/panel/power", url.Values{"state": {state}}, "barista"); rec.Code != 400 {
			t.Errorf("state %q: %d, want 400", state, rec.Code)
		}
	}
	if p := powerSent(s.Received()); len(p) != 1 {
		t.Errorf("sent %q after refused states", p)
	}
}

// A power change the daemon refuses is said in the part, not as an error
// page.
func TestPanelPowerRefused(t *testing.T) {
	t.Parallel()
	d, _ := runDaemon(t, daemonConfig("127.0.0.1:1", openStore(t))) // never connects
	h := NewHandler(d, nil)
	rec := panelPost(t, h, "/panel/power", url.Values{"state": {"eco"}}, "barista")
	if rec.Code != 200 {
		t.Fatalf("power: %d %s", rec.Code, rec.Body)
	}
	wantHTML(t, rec.Body.String(), `<section id="machine"`, `role="alert"`, "disconnected")
}

func TestPanelMark(t *testing.T) {
	t.Parallel()
	s := startSim(t, simConfig(idleLines(20)))
	cfg, _, _ := rawDaemonConfig(t, s.Addr().String())
	d, _ := runDaemon(t, cfg)
	waitActive(t, d)
	h := NewHandler(d, nil)
	for _, text := range []string{"shot start", ""} { // empty marks as "mark"
		rec := panelPost(t, h, "/panel/mark", url.Values{"text": {text}}, "barista")
		if rec.Code != 200 {
			t.Fatalf("mark %q: %d %s", text, rec.Code, rec.Body)
		}
		wantHTML(t, rec.Body.String(), `<section id="machine"`)
		lacksHTML(t, rec.Body.String(), `role="alert"`)
	}
	rec := panelPost(t, h, "/panel/mark", url.Values{"text": {"two\nlines"}}, "barista")
	wantHTML(t, rec.Body.String(), `role="alert"`)

	_, h2, _ := apiSetup(t, simConfig(idleLines(20))) // no raw log
	rec = panelPost(t, h2, "/panel/mark", url.Values{"text": {"x"}}, "barista")
	if rec.Code != 200 {
		t.Fatalf("without a raw log: %d", rec.Code)
	}
	wantHTML(t, rec.Body.String(), `role="alert"`)
}

func TestPanelHasReclaim(t *testing.T) {
	t.Parallel()
	d, h, _ := apiSetup(t, powerSim(idleLines(20)))
	if _, err := d.Release(t.Context(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	body := panelGet(t, h, "/panel/machine", "barista").Body.String()
	wantHTML(t, body, `hx-post="/panel/reclaim"`, "Reclaim", "Machine released until ")
	// The panel must not offer a release: nothing posts to a release route.
	lacksHTML(t, body, "/api/release", "/panel/release")
	page := panelGet(t, h, "/", "barista").Body.String()
	lacksHTML(t, page, "/api/release", "/panel/release")

	rec := panelPost(t, h, "/panel/reclaim", url.Values{}, "barista")
	if rec.Code != 200 || d.Status().ReleasedUntil != nil {
		t.Fatalf("reclaim: %d, released until %v", rec.Code, d.Status().ReleasedUntil)
	}
	lacksHTML(t, rec.Body.String(), `/panel/reclaim`, "Machine released until")
}

func TestPanelRegularWake(t *testing.T) {
	t.Parallel()
	asleep := New(daemonConfig("127.0.0.1:1", openStore(t)))
	asleep.update(func(s *Status) { s.Connected, s.Power, s.Temp = true, PowerEco, f64(79) })
	top := panelGet(t, NewHandler(asleep, nil), "/panel/top", "").Body.String()
	wantHTML(t, top, `id="top"`, `hx-get="/panel/top"`, `hx-trigger="every 2s [panelIdle(this)]"`, "asleep", "Wake up",
		`hx-post="/panel/power"`, `name="state" value="active"`, `name="from" value="top"`)
	lacksHTML(t, top, "eco", "Standby", "<html")

	d, h, _ := apiSetup(t, powerSim(idleLines(20)))
	top = panelGet(t, h, "/panel/top", "").Body.String()
	wantHTML(t, top, "heating", "93.0 °C")
	lacksHTML(t, top, "Wake up", "asleep", "ready")
	d.update(func(s *Status) { s.MachineReady = true })
	top = panelGet(t, h, "/panel/top", "").Body.String()
	wantHTML(t, top, "ready")
	lacksHTML(t, top, "heating")

	rec := panelPost(t, h, "/panel/power", url.Values{"state": {"active"}, "from": {"top"}}, "")
	if rec.Code != 200 {
		t.Fatalf("wake: %d %s", rec.Code, rec.Body)
	}
	wantHTML(t, rec.Body.String(), `id="top"`)
	lacksHTML(t, rec.Body.String(), `id="machine"`)

	away := panelGet(t, NewHandler(New(daemonConfig("127.0.0.1:1", openStore(t))), nil), "/panel/top", "").Body.String()
	wantHTML(t, away, "The machine is not connected.")
	lacksHTML(t, away, "heating", "Wake up")
}

// The barista's top line says mode and temperatures.
func TestPanelBaristaTop(t *testing.T) {
	t.Parallel()
	_, h, _ := apiSetup(t, powerSim(idleLines(20)))
	top := panelGet(t, h, "/panel/top", "barista").Body.String()
	wantHTML(t, top, `id="top"`, "active", "93.0 / 93.0")
	lacksHTML(t, top, "Wake up", "heating")
}
