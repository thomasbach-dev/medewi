package daemon

import (
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // the nix sandbox has no zoneinfo

	"github.com/thomasbach-dev/medewi/maintenance"
)

// TestPanelMaintenance: the barista's view lists each kind with the day
// it was last done and how long ago, or never; the regular's view has
// no such list (#42).
func TestPanelMaintenance(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t) // now: 2026-12-09 08:00 UTC
	ctx := t.Context()
	for _, m := range []struct {
		kind maintenance.Kind
		day  int
		note string
	}{
		{maintenance.Descale, 1, "citric <acid>"},
		{maintenance.Descale, 2, ""}, // the newest counts
		{maintenance.BackflushWater, 9, ""},
		{maintenance.GroupGasket, 8, ""},
	} {
		if _, err := e.st.AddMaintenance(ctx, m.kind, dec(m.day, 7, 0), m.note, e.now); err != nil {
			t.Fatal(err)
		}
	}
	body := panelGet(t, e.h, "/", "barista").Body.String()
	_, sec, ok := strings.Cut(body, `<section id="maintenance"`)
	sec, _, closed := strings.Cut(sec, "</section>")
	if !ok || !closed {
		t.Fatalf("no maintenance section in:\n%s", body)
	}
	wantHTML(t, sec, "<h2>Maintenance</h2>",
		"backflush with water</td><td>2026-12-09</td><td>today</td>",
		"descale</td><td>2026-12-02</td><td>7 days ago</td>",
		"group gasket</td><td>2026-12-08</td><td>yesterday</td>",
		"backflush with detergent</td><td>never</td>",
		"water filter</td><td>never</td>",
		"medewictl maintenance add")
	lacksHTML(t, sec, "citric", "2026-12-01")
	if strings.Index(sec, "backflush with water") > strings.Index(sec, "water filter") {
		t.Error("kinds out of their fixed order")
	}
	lacksHTML(t, panelGet(t, e.h, "/", "regular").Body.String(), `id="maintenance"`)

	// The part asks for itself again, so a page left open all day follows
	// new entries and the day turning.
	wantHTML(t, body, `<section id="maintenance" hx-get="/panel/maintenance" hx-trigger="every 60s [panelIdle(this)]" hx-swap="outerHTML">`)
	if _, err := e.st.AddMaintenance(ctx, maintenance.WaterFilter, dec(9, 7, 30), "", e.now); err != nil {
		t.Fatal(err)
	}
	e.now = dec(10, 9, 0)
	rec := panelGet(t, e.h, "/panel/maintenance", "barista")
	if rec.Code != 200 {
		t.Fatalf("part: %d %s", rec.Code, rec.Body)
	}
	part := rec.Body.String()
	wantHTML(t, part, `<section id="maintenance"`, "water filter</td><td>2026-12-09</td><td>yesterday</td>",
		"backflush with water</td><td>2026-12-09</td><td>yesterday</td>")
	lacksHTML(t, part, "<html")
}

// TestPanelMaintenanceEmpty: with no entry at all, every kind is never.
func TestPanelMaintenanceEmpty(t *testing.T) {
	t.Parallel()
	e := newPanelEnv(t)
	body := panelGet(t, e.h, "/", "barista").Body.String()
	if n := strings.Count(body, "<td>never</td>"); n != len(maintenance.Kinds()) {
		t.Errorf("%d kinds never, want %d", n, len(maintenance.Kinds()))
	}
}

func TestDaysAgo(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 9, 0, 30, 0, 0, berlin)
	for _, c := range []struct {
		then time.Time
		want string
	}{
		{time.Date(2026, 12, 8, 23, 50, 0, 0, time.UTC), "today"}, // 00:50 in Berlin
		{time.Date(2026, 12, 8, 22, 50, 0, 0, time.UTC), "yesterday"},
		{time.Date(2026, 11, 9, 12, 0, 0, 0, berlin), "30 days ago"},
		{time.Date(2026, 12, 10, 9, 0, 0, 0, berlin), "later"},
	} {
		if got := daysAgo(c.then, now); got != c.want {
			t.Errorf("%v: %q, want %q", c.then, got, c.want)
		}
	}
}
