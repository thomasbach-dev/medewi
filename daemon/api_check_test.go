package daemon

import (
	"net/http"
	"reflect"
	"testing"
	"time"
)

func checkHandler(t *testing.T) (*Daemon, http.Handler) {
	t.Helper()
	d := New(daemonConfig("127.0.0.1:1", openStore(t)))
	d.tn.now = func() time.Time { return time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC) }
	return d, NewHandler(d, nil)
}

func TestAPICheckEmptyStore(t *testing.T) {
	t.Parallel()
	_, h := checkHandler(t)
	rec := apiDo(t, h, "GET", "/api/check", "")
	wantCode(t, rec, 200, `"problems":[]`)
	m := decode[map[string]any](t, rec)
	if m["since"] != "2026-12-02T12:00:00Z" {
		t.Errorf("since = %v, want now - 14 days", m["since"])
	}
}

func TestAPICheckSinceParam(t *testing.T) {
	t.Parallel()
	_, h := checkHandler(t)
	m := decode[map[string]any](t, apiDo(t, h, "GET", "/api/check?since=2026-11-01T00:00:00Z", ""))
	if m["since"] != "2026-11-01T00:00:00Z" {
		t.Errorf("since = %v", m["since"])
	}
	wantCode(t, apiDo(t, h, "GET", "/api/check?since=yesterday", ""), 400, "since")
}

func TestAPICheckStoreProblem(t *testing.T) {
	t.Parallel()
	_, h := checkHandler(t)
	wantCode(t, invDo(t, h, "POST", "/api/coffees", `{"name":"coffee #3"}`), 200, "")
	rec := apiDo(t, h, "GET", "/api/check", "")
	wantCode(t, rec, 200, `"kind":"coffee-no-batch"`)
}

func TestAPICheckDaemonProblems(t *testing.T) {
	t.Parallel()
	d, h := checkHandler(t)
	kinds := func() []string {
		m := decode[struct {
			Problems []struct {
				Kind   string `json:"kind"`
				Reason string `json:"reason"`
			} `json:"problems"`
		}](t, apiDo(t, h, "GET", "/api/check", ""))
		out := []string{}
		for _, p := range m.Problems {
			if p.Reason == "" {
				t.Errorf("%s: no reason", p.Kind)
			}
			out = append(out, p.Kind)
		}
		return out
	}
	want := func(w ...string) {
		t.Helper()
		if got := kinds(); len(got) != len(w) || (len(w) > 0 && !reflect.DeepEqual(got, w)) {
			t.Errorf("kinds = %v, want %v", got, w)
		}
	}
	want() // not connected: no spec problem
	d.update(func(s *Status) { s.Connected = true })
	want("spec-not-ok")
	d.update(func(s *Status) { s.SpecOK = true })
	want()
	d.update(func(s *Status) { s.Apply = &ApplyStatus{ID: "abc", State: ApplyClosed} })
	want() // a closed apply is nothing to do
	d.update(func(s *Status) { s.Apply = &ApplyStatus{ID: "abc", State: ApplyOpen, Message: "read-back differs"} })
	want("apply-open")
	d.update(func(s *Status) { s.Apply = nil; s.MachineReadStale, s.StaleLabel = true, "espresso" })
	want("read-stale")
}

func TestAPIOverviewAttentionIsCheckCount(t *testing.T) {
	t.Parallel()
	_, h := checkHandler(t)
	wantCode(t, invDo(t, h, "POST", "/api/coffees", `{"name":"one"}`), 200, "")
	wantCode(t, invDo(t, h, "POST", "/api/coffees", `{"name":"two"}`), 200, "")
	chk := decode[struct{ Problems []map[string]any }](t, apiDo(t, h, "GET", "/api/check", ""))
	ov := decode[map[string]any](t, apiDo(t, h, "GET", "/api/overview", ""))
	if len(chk.Problems) != 2 || ov["attention"] != float64(len(chk.Problems)) {
		t.Errorf("problems %d, attention %v", len(chk.Problems), ov["attention"])
	}
}
