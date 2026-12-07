package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type invReq struct{ method, path, body string }

// invServer answers GET /api/<kind> with lists[path] and every write with
// writeCode and writeReply (the 200 reply defaults to the request body).
type invServer struct {
	*httptest.Server
	mu    sync.Mutex
	reqs  []invReq
	lists map[string]string
	code  int
	reply string
	// getCodes gives the status of a GET by path; the default is 200.
	getCodes map[string]int
}

func newInvServer(t *testing.T, lists map[string]string) *invServer {
	t.Helper()
	s := &invServer{lists: lists, code: http.StatusOK}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.reqs = append(s.reqs, invReq{r.Method, r.URL.RequestURI(), string(b)})
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			l, ok := s.lists[r.URL.Path]
			if !ok {
				l = "[]"
			}
			if c, ok := s.getCodes[r.URL.Path]; ok {
				w.WriteHeader(c)
			}
			_, _ = io.WriteString(w, l)
			return
		}
		w.WriteHeader(s.code)
		if s.reply != "" {
			_, _ = io.WriteString(w, s.reply)
			return
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *invServer) seen() []invReq {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]invReq(nil), s.reqs...)
}

// bodyOf decodes the body of the only write the server saw.
func (s *invServer) lastWrite(t *testing.T) (invReq, map[string]any) {
	t.Helper()
	rs := s.seen()
	r := rs[len(rs)-1]
	var m map[string]any
	if err := json.Unmarshal([]byte(r.body), &m); err != nil {
		t.Fatalf("body %q: %v", r.body, err)
	}
	return r, m
}

func TestRoasterAdd(t *testing.T) {
	srv := newInvServer(t, nil)
	srv.reply = `{"id":1,"name":"Roaster One","location":"Sampletown","website":"","notes":""}`
	code, out, errs := exec(t, srv.Server, "roaster", "add", "Roaster One", "--location", "Sampletown")
	if code != 0 || errs != "" {
		t.Fatalf("exit %d, stderr %q", code, errs)
	}
	reqs := srv.seen()
	if len(reqs) != 1 || reqs[0].method != "POST" || reqs[0].path != "/api/roasters" {
		t.Fatalf("requests %+v", reqs)
	}
	if want := `{"name":"Roaster One","location":"Sampletown","website":"","notes":""}`; reqs[0].body != want {
		t.Errorf("body %s, want %s", reqs[0].body, want)
	}
	if out != "#1  Roaster One, Sampletown\n" {
		t.Errorf("stdout %q", out)
	}
}

const coffeeJSONList = `[{"id":2,"name":"medium roast A","roaster_id":1,"roaster_name":"Roaster One",` +
	`"roasted_on":"2026-11-03","first_frozen_on":"2026-11-24","age_at_freezing_days":21,"notes":"fruity"}]`

func TestCoffeeSetKeepsOtherFields(t *testing.T) {
	srv := newInvServer(t, map[string]string{"/api/coffees": coffeeJSONList})
	srv.reply = `{"id":2,"name":"medium roast A","roaster_id":1,"roaster_name":"Roaster One",` +
		`"roasted_on":"2026-11-03","first_frozen_on":"2026-11-25","age_at_freezing_days":22,"notes":"fruity"}`
	code, out, errs := exec(t, srv.Server, "coffee", "set", "2", "--frozen", "2026-11-25")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errs)
	}
	reqs := srv.seen()
	if len(reqs) != 2 || reqs[0].method != "GET" || reqs[1].method != "PUT" || reqs[1].path != "/api/coffees/2" {
		t.Fatalf("requests %+v", reqs)
	}
	_, m := srv.lastWrite(t)
	want := map[string]any{
		"name": "medium roast A", "roaster_id": float64(1), "roasted_on": "2026-11-03",
		"first_frozen_on": "2026-11-25", "notes": "fruity",
	}
	for k, v := range want {
		if m[k] != v {
			t.Errorf("%s = %v, want %v", k, m[k], v)
		}
	}
	if want := "#2  medium roast A (Roaster One)  roasted 2026-11-03, frozen 2026-11-25 (22 days old)\n    fruity\n"; out != want {
		t.Errorf("stdout %q, want %q", out, want)
	}

	if code, _, _ := exec(t, srv.Server, "coffee", "set", "2", "--roaster", "none"); code != 0 {
		t.Fatalf("roaster none: exit %d", code)
	}
	if _, m := srv.lastWrite(t); m["roaster_id"] != nil || m["roasted_on"] != "2026-11-03" {
		t.Errorf("body %v: want roaster_id null, roasted_on kept", m)
	}

	n := len(srv.seen())
	if code, _, _ := exec(t, srv.Server, "coffee", "set", "2"); code != 2 {
		t.Errorf("set without a flag: exit %d, want 2", code)
	}
	if len(srv.seen()) != n {
		t.Errorf("set without a flag sent requests")
	}
	code, _, errs = exec(t, srv.Server, "coffee", "set", "9", "--name", "x")
	if code != 1 || errs != "medewictl: no coffee 9\n" {
		t.Errorf("unknown id: exit %d, stderr %q", code, errs)
	}
}

func TestCoffeeDates(t *testing.T) {
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.Local)
	run1 := func(srv *invServer, args ...string) (int, string) {
		clearEnv(t)
		var out, errb bytes.Buffer
		e := env{stdout: &out, stderr: &errb, stdin: strings.NewReader(""), now: func() time.Time { return now }}
		code := runEnv(append(tlsArgs(t, srv.Server), args...), e)
		return code, errb.String()
	}
	srv := newInvServer(t, nil)
	for flag, want := range map[string]string{"today": "2026-12-07", "yesterday": "2026-12-06"} {
		if code, errs := run1(srv, "coffee", "add", "dark roast B", "--roasted", flag); code != 0 {
			t.Fatalf("%s: exit %d, %s", flag, code, errs)
		}
		if _, m := srv.lastWrite(t); m["roasted_on"] != want {
			t.Errorf("--roasted %s sent %v, want %s", flag, m["roasted_on"], want)
		}
	}
	n := len(srv.seen())
	code, errs := run1(srv, "coffee", "add", "dark roast B", "--roasted", "03.11.2026")
	if code != 2 || !strings.Contains(errs, "--roasted") || len(srv.seen()) != n {
		t.Errorf("bad date: exit %d, stderr %q, requests %d->%d", code, errs, n, len(srv.seen()))
	}
}

func TestListsAndErrors(t *testing.T) {
	srv := newInvServer(t, map[string]string{
		"/api/roasters": `[{"id":1,"name":"Roaster One","location":"Sampletown","website":"https://roaster.example","notes":""}]`,
		"/api/coffees":  coffeeJSONList,
		"/api/drinks":   `[]`,
	})
	if code, out, _ := exec(t, srv.Server, "drink", "list"); code != 0 || out != "no drinks\n" {
		t.Errorf("drink list: exit %d, %q", code, out)
	}
	if _, out, _ := exec(t, srv.Server, "roaster", "list"); out != "#1  Roaster One, Sampletown  https://roaster.example\n" {
		t.Errorf("roaster list %q", out)
	}
	if _, out, _ := exec(t, srv.Server, "coffee", "list"); out != "#2  medium roast A (Roaster One)  roasted 2026-11-03, frozen 2026-11-24 (21 days old)\n    fruity\n" {
		t.Errorf("coffee list %q", out)
	}

	srv.code, srv.reply = http.StatusConflict, `{"ok":false,"error":"the drink espresso exists already"}`
	code, _, errs := exec(t, srv.Server, "drink", "add", "espresso")
	if code != 1 || errs != "medewictl: the drink espresso exists already\n" {
		t.Errorf("conflict: exit %d, stderr %q", code, errs)
	}
	for _, args := range [][]string{{"roaster"}, {"roaster", "frobnicate"}, {"drink", "rename", "1"}, {"drink", "rename", "0", "x"}} {
		if code, _, _ := exec(t, srv.Server, args...); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
	for _, args := range [][]string{{"roaster", "--help"}, {"coffee", "set", "--help"}} {
		if code, _, _ := exec(t, srv.Server, args...); code != 0 {
			t.Errorf("%v: exit %d, want 0", args, code)
		}
	}
}

func TestDrinkRename(t *testing.T) {
	srv := newInvServer(t, nil)
	srv.reply = `{"id":1,"name":"ristretto"}`
	code, out, _ := exec(t, srv.Server, "drink", "rename", "1", "ristretto")
	r, _ := srv.lastWrite(t)
	if code != 0 || out != "#1  ristretto\n" || r.method != "PUT" || r.path != "/api/drinks/1" || r.body != `{"name":"ristretto"}` {
		t.Errorf("exit %d, out %q, request %+v", code, out, r)
	}
}

func TestRoasterNotesShown(t *testing.T) {
	srv := newInvServer(t, map[string]string{
		"/api/roasters": `[{"id":1,"name":"Roaster One","location":"Sampletown","website":"","notes":"closed on Mondays"},` +
			`{"id":2,"name":"Roaster Two","location":"","website":"","notes":""}]`,
	})
	_, out, _ := exec(t, srv.Server, "roaster", "list")
	if want := "#1  Roaster One, Sampletown\n    closed on Mondays\n#2  Roaster Two\n"; out != want {
		t.Errorf("roaster list %q, want %q", out, want)
	}
}
