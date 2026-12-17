package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/apijson"
)

const (
	ovFull = `{"counts":{"shots":212,"coffees":3,"open_batches":2},` +
		`"default_recipe":{"id":4,"coffee_name":"Avenir","drink_name":"cappuccino"},` +
		`"last_shot":"2026-12-07T08:12:00Z","attention":2}`
	ovEmpty = `{"counts":{"shots":0,"coffees":0,"open_batches":0},"default_recipe":null,"last_shot":null,"attention":0}`
)

func ovLists(overview string) map[string]string {
	return map[string]string{"/api/status": strings.Replace(statusJSON, `"eco"`, `"active"`, 1), "/api/overview": overview}
}

func TestStatusOverview(t *testing.T) {
	// execAt's clock is 2026-12-07 10:00 local; make the shot 08:12 that day.
	shot := time.Date(2026, 12, 7, 8, 12, 0, 0, time.Local).UTC().Format(time.RFC3339)
	full := strings.Replace(ovFull, "2026-12-07T08:12:00Z", shot, 1)
	srv := newInvServer(t, ovLists(full))
	code, out, errs := execAt(t, srv, "status")
	want := "medewid     connected\n" +
		"machine     hot and ready\n" +
		"recipe      #4 Avenir cappuccino (default)\n" +
		"brews       212 shots, last 08:12 today\n" +
		"inventory   3 coffees, 2 batches open\n" +
		"attention   2 things: medewictl check\n"
	if code != 0 || out != want || errs != "" {
		t.Errorf("exit %d, stderr %q, stdout:\n%s\nwant:\n%s", code, errs, out, want)
	}
}

func TestStatusOverviewEmpty(t *testing.T) {
	srv := newInvServer(t, ovLists(ovEmpty))
	code, out, errs := execAt(t, srv, "status")
	want := "medewid     connected\n" +
		"machine     hot and ready\n" +
		"recipe      none set\n" +
		"brews       0 shots\n" +
		"inventory   0 coffees, 0 batches open\n"
	if code != 0 || out != want || errs != "" {
		t.Errorf("exit %d, stderr %q, stdout:\n%s\nwant:\n%s", code, errs, out, want)
	}
}

func TestStatusAttentionOne(t *testing.T) {
	srv := newInvServer(t, ovLists(strings.Replace(ovEmpty, `"attention":0`, `"attention":1`, 1)))
	_, out, _ := execAt(t, srv, "status")
	if !strings.HasSuffix(out, "attention   1 thing: medewictl check\n") {
		t.Errorf("stdout:\n%s", out)
	}
}

func TestStatusOverviewSingular(t *testing.T) {
	ov := `{"counts":{"shots":1,"coffees":1,"open_batches":1},"default_recipe":null,"last_shot":null,"attention":0}`
	srv := newInvServer(t, ovLists(ov))
	_, out, _ := execAt(t, srv, "status")
	for _, want := range []string{"brews       1 shot\n", "inventory   1 coffee, 1 batch open\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestStatusJSONSuperset(t *testing.T) {
	srv := newInvServer(t, ovLists(ovFull))
	code, out, errs := execAt(t, srv, "status", "--format", "json")
	if code != 0 || errs != "" {
		t.Fatalf("exit %d, stderr %q", code, errs)
	}
	var got, old, ov map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	_ = json.Unmarshal([]byte(ovLists(ovFull)["/api/status"]), &old)
	_ = json.Unmarshal([]byte(ovFull), &ov)
	for k, v := range old {
		if !reflect.DeepEqual(got[k], v) {
			t.Errorf("%s: %v, want %v", k, got[k], v)
		}
	}
	for _, k := range []string{"counts", "default_recipe", "last_shot", "attention"} {
		if !reflect.DeepEqual(got[k], ov[k]) {
			t.Errorf("%s: %v, want %v", k, got[k], ov[k])
		}
	}
}

func TestStatusJSONNulls(t *testing.T) {
	srv := newInvServer(t, ovLists(ovEmpty))
	_, out, _ := execAt(t, srv, "status", "--format", "json")
	for _, k := range []string{`"default_recipe": null`, `"last_shot": null`, `"attention": 0`} {
		if !strings.Contains(out, k) {
			t.Errorf("missing %s in:\n%s", k, out)
		}
	}
}

func TestStatusNotReachable(t *testing.T) {
	srv := newInvServer(t, ovLists(ovEmpty))
	srv.Close()
	code, out, _ := execAt(t, srv, "status")
	if code != 1 || !strings.HasPrefix(out, "medewid     not reachable: ") || strings.Count(out, "\n") != 1 {
		t.Errorf("exit %d, stdout %q", code, out)
	}
}

func TestStatusEndpointFails(t *testing.T) {
	for _, path := range []string{"/api/status", "/api/overview"} {
		srv := newInvServer(t, ovLists(ovEmpty))
		srv.getCodes = map[string]int{path: 404}
		code, out, errs := execAt(t, srv, "status")
		if code != 1 || out != "" || !strings.HasPrefix(errs, "medewictl: ") {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", path, code, out, errs)
		}
	}
}

// machine status is today's output, unchanged.
func TestMachineStatusUnchanged(t *testing.T) {
	srv := newInvServer(t, map[string]string{"/api/status": statusJSON})
	code, out, _ := execAt(t, srv, "machine", "status")
	want := "connected: true\nspec_ok: true\nready: false\nmachine_ready: true\nbrew_open: false\npower: eco\n" +
		"firmware: 3.2\ntemp: 91.5\nsetpoint: unknown\nreleased_until: none\nlast_brew: none\ndisplay: none\n"
	if code != 0 || out != want {
		t.Errorf("exit %d, stdout:\n%s", code, out)
	}
	if reqs := srv.seen(); len(reqs) != 1 {
		t.Errorf("requests %v, want only /api/status", reqs)
	}
}

func TestMachineLine(t *testing.T) {
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.Local)
	f := func(v float64) *float64 { return &v }
	until := time.Date(2026, 12, 7, 15, 0, 0, 0, time.Local)
	for _, c := range []struct {
		s    apijson.Status
		want string
	}{
		{apijson.Status{Connected: true, Power: "active", MachineReady: true}, "hot and ready"},
		{apijson.Status{Connected: true, Power: "active", Ready: true, Temp: f(91), Setpoint: f(91)}, "hot and ready"},
		{apijson.Status{Connected: true, Power: "active", Temp: f(71), Setpoint: f(91)}, "heating 71/91 °C"},
		{apijson.Status{Connected: true, Power: "active", Temp: f(71)}, "heating 71 °C"},
		{apijson.Status{Connected: true, Power: "active"}, "heating"},
		{apijson.Status{Connected: true, Power: "eco", MachineReady: true}, "eco"},
		{apijson.Status{Connected: true, Power: "standby"}, "standby"},
		{apijson.Status{Connected: true, Power: "active", BrewOpen: true, MachineReady: true}, "brewing"},
		{apijson.Status{Connected: true, Power: "active", ReleasedUntil: &until}, "released until 15:00"},
		{apijson.Status{Connected: false}, "not connected"},
	} {
		if got := machineLine(c.s, now); got != c.want {
			t.Errorf("%+v: %q, want %q", c.s, got, c.want)
		}
	}
}

func TestShotWhen(t *testing.T) {
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.Local)
	for _, c := range []struct {
		t    time.Time
		want string
	}{
		{time.Date(2026, 12, 7, 8, 12, 0, 0, time.Local), "08:12 today"},
		{time.Date(2026, 12, 6, 21, 40, 0, 0, time.Local), "yesterday 21:40"},
		{time.Date(2026, 12, 1, 21, 40, 0, 0, time.Local), "2026-12-01"},
	} {
		if got := shotWhen(c.t.UTC(), now); got != c.want {
			t.Errorf("%v: %q, want %q", c.t, got, c.want)
		}
	}
}
