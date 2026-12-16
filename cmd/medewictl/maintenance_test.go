package main

import (
	"bytes"
	"strings"
	"testing"
)

// Times are UTC in the daemon's reply; the test zone is UTC+2:30 and execAt's
// clock is 2026-12-07 10:00 in it.
const (
	maintDescale = `{"id":3,"kind":"descale","done_at":"2026-12-01T07:00:00Z","note":"citric acid","created_at":"2026-12-02T08:00:00Z"}`
	maintFilter  = `{"id":4,"kind":"water-filter","done_at":"2026-12-06T22:00:00Z","note":"","created_at":"2026-12-07T08:00:00Z"}`
	maintLast    = `[{"kind":"backflush-water","last":null},{"kind":"backflush-detergent","last":null},` +
		`{"kind":"descale","last":` + maintDescale + `},{"kind":"group-gasket","last":null},` +
		`{"kind":"shower-screen","last":null},{"kind":"water-filter","last":` + maintFilter + `}]`
)

func TestMaintenanceAdd(t *testing.T) {
	srv := newInvServer(t, nil)
	srv.reply = maintDescale
	code, out, errs := execAt(t, srv, "maintenance", "add", "descale", "--at", "2026-12-01 09:30", "--note", "citric acid")
	if code != 0 || errs != "" {
		t.Fatalf("exit %d, %s", code, errs)
	}
	r := srv.seen()[0]
	want := `{"kind":"descale","done_at":"2026-12-01T07:00:00Z","note":"citric acid"}`
	if r.method != "POST" || r.path != "/api/maintenance" || r.body != want {
		t.Errorf("sent %+v, want body %s", r, want)
	}
	if want := "#3  descale  2026-12-01 09:30  citric acid\n"; out != want {
		t.Errorf("stdout %q, want %q", out, want)
	}

	// The default time is now, from the clock of the command.
	if code, _, _ := execAt(t, srv, "maintenance", "add", "water-filter"); code != 0 {
		t.Fatal("add without --at failed")
	}
	rs := srv.seen()
	if want := `{"kind":"water-filter","done_at":"2026-12-07T07:30:00Z","note":""}`; rs[len(rs)-1].body != want {
		t.Errorf("sent %s, want %s", rs[len(rs)-1].body, want)
	}
	// A day alone is midnight of the local zone.
	execAt(t, srv, "maintenance", "add", "descale", "--at", "yesterday")
	rs = srv.seen()
	if want := `{"kind":"descale","done_at":"2026-12-05T21:30:00Z","note":""}`; rs[len(rs)-1].body != want {
		t.Errorf("sent %s, want %s", rs[len(rs)-1].body, want)
	}
}

func TestMaintenanceUsageErrors(t *testing.T) {
	srv := newInvServer(t, nil)
	for _, args := range [][]string{
		{"maintenance", "add"},
		{"maintenance", "add", "backflush"},
		{"maintenance", "add", "descale", "extra"},
		{"maintenance", "add", "descale", "--at", "someday"},
		{"maintenance", "list", "--kind", "nope"},
		{"maintenance", "list", "--since", "someday"},
		{"maintenance", "list", "--limit", "0"},
		{"maintenance", "list", "x"},
		{"maintenance", "set", "3"},
		{"maintenance", "set", "3", "--kind", "nope"},
		{"maintenance", "set", "x", "--note", "a"},
		{"maintenance", "remove"},
		{"maintenance", "remove", "x"},
		{"maintenance", "bogus"},
		{"maintenance", "last", "--format", "xml"},
	} {
		code, out, errs := execAt(t, srv, args...)
		if code != 2 || out != "" {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", args, code, out, errs)
		}
	}
	_, _, errs := execAt(t, srv, "maintenance", "add", "backflush")
	for _, k := range []string{"backflush-water", "backflush-detergent", "descale", "group-gasket", "shower-screen", "water-filter"} {
		if !strings.Contains(errs, k) {
			t.Errorf("the error does not list %q: %q", k, errs)
		}
	}
	if n := len(srv.seen()); n != 0 {
		t.Errorf("usage errors sent %d requests", n)
	}
}

func TestMaintenanceList(t *testing.T) {
	srv := newInvServer(t, map[string]string{"/api/maintenance": "[" + maintFilter + "," + maintDescale + "]"})
	code, out, errs := execAt(t, srv, "maintenance", "list", "--kind", "descale", "-s", "2026-11-01", "--until", "2026-12-07 00:00", "--limit", "5")
	if code != 0 || errs != "" {
		t.Fatalf("exit %d, %s", code, errs)
	}
	want := "/api/maintenance?limit=5&kind=descale&since=2026-10-31T21:30:00Z&until=2026-12-06T21:30:00Z"
	if r := srv.seen()[0]; r.method != "GET" || r.path != want {
		t.Errorf("sent %+v, want %s", r, want)
	}
	if want := "#4  water-filter  2026-12-07 00:30\n#3  descale  2026-12-01 09:30  citric acid\n"; out != want {
		t.Errorf("stdout %q, want %q", out, want)
	}
	srv2 := newInvServer(t, nil)
	if _, out, _ := execAt(t, srv2, "maintenance", "list"); out != "no maintenance entries\n" {
		t.Errorf("empty: %q", out)
	}
	if r := srv2.seen()[0]; r.path != "/api/maintenance?limit=20" {
		t.Errorf("default request %s", r.path)
	}
}

func TestMaintenanceSet(t *testing.T) {
	srv := newInvServer(t, map[string]string{"/api/maintenance/3": maintDescale})
	srv.reply = maintFilter
	code, _, errs := execAt(t, srv, "maintenance", "set", "3", "--kind", "water-filter", "--at", "2026-12-07 00:30")
	if code != 0 {
		t.Fatalf("exit %d, %s", code, errs)
	}
	reqs := srv.seen()
	if len(reqs) != 2 || reqs[0].method != "GET" || reqs[1].method != "PUT" || reqs[1].path != "/api/maintenance/3" {
		t.Fatalf("requests %+v", reqs)
	}
	// The note is kept from the record read.
	if want := `{"kind":"water-filter","done_at":"2026-12-06T22:00:00Z","note":"citric acid"}`; reqs[1].body != want {
		t.Errorf("sent %s, want %s", reqs[1].body, want)
	}
	execAt(t, srv, "maintenance", "set", "3", "--note", "")
	rs := srv.seen()
	if want := `{"kind":"descale","done_at":"2026-12-01T07:00:00Z","note":""}`; rs[len(rs)-1].body != want {
		t.Errorf("clearing the note sent %s, want %s", rs[len(rs)-1].body, want)
	}
}

func TestMaintenanceRemove(t *testing.T) {
	srv := newInvServer(t, nil)
	srv.reply = maintDescale
	// The test server answers a write with srv.reply whatever the method.
	code, out, errs := execAt(t, srv, "maintenance", "remove", "3")
	if code != 0 || errs != "" {
		t.Fatalf("exit %d, %s", code, errs)
	}
	if r := srv.seen()[0]; r.method != "DELETE" || r.path != "/api/maintenance/3" {
		t.Errorf("sent %+v", r)
	}
	if want := "removed #3  descale  2026-12-01 09:30  citric acid\n"; out != want {
		t.Errorf("stdout %q, want %q", out, want)
	}
}

func TestMaintenanceLast(t *testing.T) {
	srv := newInvServer(t, map[string]string{"/api/maintenance/last": maintLast})
	want := "backflush-water      never\n" +
		"backflush-detergent  never\n" +
		"descale              2026-12-01  6 days ago\n" +
		"group-gasket         never\n" +
		"shower-screen        never\n" +
		"water-filter         2026-12-07  today\n"
	for _, args := range [][]string{{"maintenance"}, {"maintenance", "last"}} {
		code, out, errs := execAt(t, srv, args...)
		if code != 0 || errs != "" || out != want {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", args, code, out, errs)
		}
	}
	code, out, _ := execAt(t, srv, "maintenance", "--format", "json")
	if code != 0 {
		t.Fatalf("json: exit %d", code)
	}
	if arr, ok := oneJSONValue(t, out).([]any); !ok || len(arr) != 6 {
		t.Errorf("json: %s", out)
	}
}

// 1 day is "1 day ago"; a day counts by the local calendar, not by 24 hours.
func TestMaintenanceDaysAgo(t *testing.T) {
	l := `[{"kind":"descale","last":{"id":1,"kind":"descale","done_at":"2026-12-05T23:00:00Z","note":"","created_at":"2026-12-06T00:00:00Z"}}]`
	srv := newInvServer(t, map[string]string{"/api/maintenance/last": l})
	// 23:00 UTC is 01:30 on the 6th in the test zone; now is the 7th, 10:00.
	if _, out, _ := execAt(t, srv, "maintenance"); out != "descale  2026-12-06  1 day ago\n" {
		t.Errorf("stdout %q", out)
	}
}

func TestMaintenanceHelp(t *testing.T) {
	var buf bytes.Buffer
	writeGroup(&buf, "maintenance")
	for _, want := range []string{
		"maintenance [last]", "maintenance list [--kind KIND]", "maintenance add KIND [--at TIME] [--note TEXT]",
		"maintenance set ID", "maintenance remove ID",
		"backflush-water", "backflush-detergent", "descale", "group-gasket", "shower-screen", "water-filter",
	} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("the help lacks %q", want)
		}
	}
}
