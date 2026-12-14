package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// pointsJSON is a shot's curve as GET /api/brews/413/points answers it:
// the last point has the pressure, its setpoint and the volume masked.
const pointsJSON = `[
{"t_ms":0,"temp":92.5,"setpoint":93,"pressure":0.4,"flow":0,"heat":12,"pressure_setpoint":2,"volume":0,"ticks":0},
{"t_ms":250,"temp":92.4,"setpoint":93,"pressure":1.2,"flow":1.3,"heat":15,"pressure_setpoint":2,"volume":1,"ticks":2},
{"t_ms":1000,"temp":92.3,"setpoint":93,"pressure":2.5,"flow":2.5,"heat":20,"pressure_setpoint":9,"volume":4,"ticks":8},
{"t_ms":1250,"temp":92.2,"setpoint":null,"pressure":null,"flow":2.6,"heat":null,"pressure_setpoint":null,"volume":null,"ticks":2400}
]`

// pointsRow is a text row of brew points: right-aligned under the header.
func pointsRow(cells ...string) string {
	widths := []int{4, 12, 15, 9, 9, 5, 6, 10, 8}
	parts := make([]string, len(cells))
	for i, c := range cells {
		parts[i] = fmt.Sprintf("%*s", widths[i], c)
	}
	return strings.Join(parts, "  ") + "\n"
}

var pointsHeader = pointsRow("t_s", "pressure_bar", "pressure_sp_bar", "flow_ml_s", "volume_ml", "ticks", "temp_c", "setpoint_c", "heat_pct")

func pointsServer(t *testing.T) *invServer {
	t.Helper()
	srv := newInvServer(t, map[string]string{
		"/api/brews/413/points": pointsJSON,
		"/api/brews/7/points":   "[]",
		"/api/brews/999/points": `{"ok":false,"error":"no such brew"}`,
	})
	srv.getCodes = map[string]int{"/api/brews/999/points": http.StatusNotFound}
	return srv
}

func TestBrewPointsText(t *testing.T) {
	srv := pointsServer(t)
	code, out, errs := execAt(t, srv, "brew", "points", "413")
	want := pointsHeader +
		pointsRow("0.00", "0.4", "2.0", "0.0", "0", "0", "92.5", "93.0", "12") +
		pointsRow("0.25", "1.2", "2.0", "1.3", "1", "2", "92.4", "93.0", "15") +
		pointsRow("1.00", "2.5", "9.0", "2.5", "4", "8", "92.3", "93.0", "20") +
		pointsRow("1.25", "-", "-", "2.6", "-", "2400", "92.2", "-", "-")
	if code != 0 || out != want || errs != "" {
		t.Errorf("exit %d, stderr %q, stdout:\n%s\nwant:\n%s", code, errs, out, want)
	}
	if r := srv.seen(); len(r) != 1 || r[0].method != "GET" || r[0].path != "/api/brews/413/points" {
		t.Errorf("requested %+v", r)
	}
}

// --every: one row per bucket from run time 0; each column takes the last
// value the bucket has, so a masked one does not hide an earlier reading.
func TestBrewPointsEvery(t *testing.T) {
	srv := pointsServer(t)
	code, out, errs := execAt(t, srv, "brew", "points", "413", "--every", "1s")
	want := pointsHeader +
		pointsRow("0.00", "1.2", "2.0", "1.3", "1", "2", "92.4", "93.0", "15") +
		pointsRow("1.00", "2.5", "9.0", "2.6", "4", "2400", "92.2", "93.0", "20")
	if code != 0 || out != want || errs != "" {
		t.Errorf("exit %d, stderr %q, stdout:\n%s\nwant:\n%s", code, errs, out, want)
	}

	code, out, errs = execAt(t, srv, "brew", "points", "--every=500ms", "--format", "json", "413")
	wantJSON := `[
  {
    "t_ms": 0,
    "temp": 92.4,
    "setpoint": 93,
    "pressure": 1.2,
    "flow": 1.3,
    "heat": 15,
    "pressure_setpoint": 2,
    "volume": 1,
    "ticks": 2
  },
  {
    "t_ms": 1000,
    "temp": 92.2,
    "setpoint": 93,
    "pressure": 2.5,
    "flow": 2.6,
    "heat": 20,
    "pressure_setpoint": 9,
    "volume": 4,
    "ticks": 2400
  }
]
`
	if code != 0 || out != wantJSON || errs != "" {
		t.Errorf("json: exit %d, stderr %q, stdout:\n%s", code, errs, out)
	}
}

func TestBrewPointsJSON(t *testing.T) {
	srv := pointsServer(t)
	code, out, errs := execAt(t, srv, "brew", "points", "413", "--format", "json")
	if code != 0 || errs != "" {
		t.Fatalf("exit %d, %s", code, errs)
	}
	for _, want := range []string{
		"[\n  {\n    \"t_ms\": 0,\n    \"temp\": 92.5,",
		"\"pressure_setpoint\": null,\n    \"volume\": null,\n    \"ticks\": 2400\n  }\n]\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	if n := strings.Count(out, "\"t_ms\""); n != 4 {
		t.Errorf("%d points, want 4", n)
	}
}

// A brew without points (older brews) is an empty list, as brews prints
// one.
func TestBrewPointsNone(t *testing.T) {
	srv := pointsServer(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"brew", "points", "7"}, "no points\n"},
		{[]string{"brew", "points", "7", "--every", "1s"}, "no points\n"},
		{[]string{"brew", "points", "7", "--format", "json"}, "[]\n"},
		{[]string{"brew", "points", "7", "--format", "json", "--every", "1s"}, "[]\n"},
	} {
		if code, out, errs := execAt(t, srv, c.args...); code != 0 || out != c.want || errs != "" {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", c.args, code, out, errs)
		}
	}
}

func TestBrewPointsErrors(t *testing.T) {
	srv := pointsServer(t)
	for _, format := range []string{"text", "json"} {
		code, out, errs := execAt(t, srv, "brew", "points", "999", "--format", format)
		if code != 1 || out != "" || errs != "medewictl: no brew 999\n" {
			t.Errorf("%s: unknown brew: exit %d, stdout %q, stderr %q", format, code, out, errs)
		}
	}
	n := len(srv.seen())
	for _, args := range [][]string{
		{"brew", "points", "x"},
		{"brew", "points"},
		{"brew", "points", "413", "--every", "0"},
		{"brew", "points", "413", "--every", "soon"},
		{"brew", "points", "413", "--format", "csv"},
	} {
		if code, out, _ := execAt(t, srv, args...); code != 2 || out != "" || len(srv.seen()) != n {
			t.Errorf("%v: exit %d, stdout %q, requests %d->%d", args, code, out, n, len(srv.seen()))
		}
	}
}
