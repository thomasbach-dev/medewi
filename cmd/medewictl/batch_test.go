package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

const (
	batchPortioned = `{"id":3,"coffee_id":2,"coffee_name":"medium roast A","opened_on":"2026-11-20","grams_in":18,` +
		`"basket":"18 g VST","doses_frozen":16,"frozen_on":"2026-11-24","portioned_at":"2026-11-24T09:00:00Z",` +
		`"correction":-2,"finished_at":null,"doses_left":14}`
	batchOpened = `{"id":4,"coffee_id":3,"coffee_name":"dark roast B","opened_on":"2026-12-05","grams_in":null,` +
		`"basket":"","doses_frozen":null,"frozen_on":null,"portioned_at":null,"correction":0,"finished_at":null,"doses_left":null}`
	batchFinished = `{"id":2,"coffee_id":3,"coffee_name":"dark roast B","opened_on":"2026-10-02","grams_in":18,` +
		`"basket":"","doses_frozen":null,"frozen_on":null,"portioned_at":"2026-10-03T09:00:00Z","correction":0,` +
		`"finished_at":"2026-11-30T12:00:00Z","doses_left":null}`
)

// execAt is exec with the clock fixed at 2026-12-07 local.
func execAt(t *testing.T, srv *invServer, args ...string) (int, string, string) {
	t.Helper()
	clearEnv(t)
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.Local)
	var out, errb bytes.Buffer
	e := env{stdout: &out, stderr: &errb, stdin: strings.NewReader(""), now: func() time.Time { return now }}
	code := runEnv(append(tlsArgs(t, srv.Server), args...), e)
	return code, out.String(), errb.String()
}

func TestBatchOpenAndPortion(t *testing.T) {
	srv := newInvServer(t, nil)
	srv.reply = batchOpened
	if code, _, errs := execAt(t, srv, "batch", "open", "1"); code != 0 {
		t.Fatalf("open: exit %d, %s", code, errs)
	}
	r := srv.seen()[0]
	if r.method != "POST" || r.path != "/api/batches" || r.body != `{"coffee_id":1,"opened_on":"2026-12-07"}` {
		t.Errorf("open sent %+v", r)
	}

	srv.reply = `{"id":3,"coffee_id":2,"coffee_name":"medium roast A","opened_on":"2026-11-20","grams_in":18,` +
		`"basket":"18 g VST","doses_frozen":16,"frozen_on":"2026-12-07","portioned_at":"2026-12-07T09:00:00Z",` +
		`"correction":0,"finished_at":null,"doses_left":16}`
	code, out, errs := execAt(t, srv, "batch", "portion", "3", "--grams-in", "18", "--basket", "18 g VST", "--doses", "16")
	if code != 0 {
		t.Fatalf("portion: exit %d, %s", code, errs)
	}
	rs := srv.seen()
	r = rs[len(rs)-1]
	want := `{"grams_in":18,"basket":"18 g VST","doses":16,"frozen_on":"2026-12-07"}`
	if r.method != "POST" || r.path != "/api/batches/3/portion" || r.body != want {
		t.Errorf("portion sent %+v, want body %s", r, want)
	}
	if want := "#3  medium roast A  opened 2026-11-20  18.0 g in, 18 g VST  frozen 2026-12-07  doses left: 16 (16 frozen)\n"; out != want {
		t.Errorf("stdout %q, want %q", out, want)
	}

	n := len(srv.seen())
	code, _, errs = execAt(t, srv, "batch", "portion", "3", "--grams-in", "18", "--basket", "18 g VST")
	if code != 2 || !strings.Contains(errs, "--doses") || len(srv.seen()) != n {
		t.Errorf("no --doses: exit %d, stderr %q, requests %d->%d", code, errs, n, len(srv.seen()))
	}
}

func TestBatchCorrect(t *testing.T) {
	srv := newInvServer(t, map[string]string{"/api/batches": "[" + batchPortioned + "]"})
	srv.reply = batchPortioned
	code, _, errs := execAt(t, srv, "batch", "correct", "3", "--by=-1")
	if code != 0 {
		t.Fatalf("exit %d, %s", code, errs)
	}
	reqs := srv.seen()
	if len(reqs) != 2 || reqs[0].path != "/api/batches?all=1" || reqs[1].method != "PUT" || reqs[1].path != "/api/batches/3" {
		t.Fatalf("requests %+v", reqs)
	}
	_, m := srv.lastWrite(t)
	want := map[string]any{
		"opened_on": "2026-11-20", "grams_in": float64(18), "basket": "18 g VST", "correction": float64(-3),
		"doses_frozen": float64(16), "frozen_on": "2026-11-24",
	}
	for k, v := range want {
		if m[k] != v {
			t.Errorf("%s = %v, want %v", k, m[k], v)
		}
	}

	n := len(srv.seen())
	if code, _, _ := execAt(t, srv, "batch", "correct", "3", "--by=0"); code != 2 || len(srv.seen()) != n {
		t.Errorf("--by=0: exit %d", code)
	}
	code, _, errs = execAt(t, srv, "batch", "correct", "9", "--by=1")
	if code != 1 || errs != "medewictl: no batch 9\n" {
		t.Errorf("unknown id: exit %d, stderr %q", code, errs)
	}
}

func TestBatchSet(t *testing.T) {
	srv := newInvServer(t, map[string]string{"/api/batches": "[" + batchPortioned + "]"})
	srv.reply = batchPortioned
	if code, _, errs := execAt(t, srv, "batch", "set", "3", "--doses", "15", "--frozen", "yesterday"); code != 0 {
		t.Fatalf("exit %d, %s", code, errs)
	}
	_, m := srv.lastWrite(t)
	if m["doses_frozen"] != float64(15) || m["frozen_on"] != "2026-12-06" || m["correction"] != float64(-2) || m["basket"] != "18 g VST" {
		t.Errorf("body %v", m)
	}
	n := len(srv.seen())
	if code, _, _ := execAt(t, srv, "batch", "set", "3"); code != 2 || len(srv.seen()) != n {
		t.Errorf("set without flags: exit %d", code)
	}
}

func TestBatchFinishReopen(t *testing.T) {
	srv := newInvServer(t, nil)
	srv.reply = batchFinished
	for _, a := range []string{"finish", "reopen"} {
		code, out, errs := execAt(t, srv, "batch", a, "2")
		if code != 0 || out != "#2  dark roast B  opened 2026-10-02  18.0 g in  finished "+localDay(t, "2026-11-30T12:00:00Z")+"\n" {
			t.Errorf("%s: exit %d, %q, %s", a, code, out, errs)
		}
		if r := srv.seen(); r[len(r)-1].method != "POST" || r[len(r)-1].path != "/api/batches/2/"+a {
			t.Errorf("%s sent %+v", a, r[len(r)-1])
		}
	}
}

func TestBatchList(t *testing.T) {
	srv := newInvServer(t, map[string]string{"/api/batches": "[" + batchPortioned + "," + batchOpened + "," + batchFinished + "]"})
	code, out, errs := execAt(t, srv, "batch", "list", "--all")
	want := "#3  medium roast A  opened 2026-11-20  18.0 g in, 18 g VST  frozen 2026-11-24  doses left: 14 (16 frozen, -2 corrected)\n" +
		"#4  dark roast B  opened 2026-12-05  not portioned\n" +
		"#2  dark roast B  opened 2026-10-02  18.0 g in  finished " + localDay(t, "2026-11-30T12:00:00Z") + "\n"
	if code != 0 || out != want {
		t.Errorf("exit %d, %s, stdout:\n%s", code, errs, out)
	}
	execAt(t, srv, "batch", "list")
	if r := srv.seen(); r[0].path != "/api/batches?all=1" || r[1].path != "/api/batches" {
		t.Errorf("requests %+v", r)
	}

	srv.lists["/api/batches"] = "[]"
	if _, out, _ := execAt(t, srv, "batch", "list"); out != "no open batches\n" {
		t.Errorf("empty: %q", out)
	}
	if _, out, _ := execAt(t, srv, "batch", "list", "--all"); out != "no batches\n" {
		t.Errorf("empty all: %q", out)
	}
	if code, _, errs := execAt(t, srv, "batch"); code != 2 || !strings.Contains(errs, "correct, finish, list, open, portion, reopen, set") {
		t.Errorf("no action: exit %d, %q", code, errs)
	}
}

// localDay is the day of a UTC time as the test machine's zone shows it.
func localDay(t *testing.T, utc string) string {
	t.Helper()
	ts, err := time.Parse(time.RFC3339, utc)
	if err != nil {
		t.Fatal(err)
	}
	return ts.In(time.Local).Format(time.DateOnly)
}
