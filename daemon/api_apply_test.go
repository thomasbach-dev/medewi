package daemon

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/sim"
)

// planWire is the apply JSON as a client reads it.
type planWire struct {
	ID       string `json:"id"`
	State    string `json:"state"`
	Action   string `json:"action"`
	Firmware string `json:"firmware"`
	Changes  []struct {
		Path       string `json:"path"`
		Old        string `json:"old"`
		New        string `json:"new"`
		AlreadySet bool   `json:"already_set"`
		OutOfRange string `json:"out_of_range"`
	} `json:"changes"`
	AllowOutOfRange bool       `json:"allow_out_of_range"`
	Power           string     `json:"power"`
	Blind           bool       `json:"blind"`
	Expires         *time.Time `json:"expires"`
	Steps           []struct {
		At   time.Time `json:"at"`
		Text string    `json:"text"`
	} `json:"steps"`
	Result    string   `json:"result"`
	Message   string   `json:"message"`
	Findings  []string `json:"findings"`
	Advice    string   `json:"advice"`
	FirstOpen string   `json:"first_open"`
}

// applyAPI is a daemon on the apply sim with its handler.
func applyAPI(t *testing.T) (applyEnv, http.Handler, *sim.Server) {
	t.Helper()
	s := applySim(t, sim.Config{})
	e := startApply(t, s, nil)
	return e, NewHandler(e.d, nil), s
}

func apiPlan(t *testing.T, h http.Handler, body string) planWire {
	t.Helper()
	rec := apiDo(t, h, "POST", "/api/apply/plan", body)
	if rec.Code != 200 {
		t.Fatalf("plan %s: code %d, body %s", body, rec.Code, rec.Body)
	}
	return decode[planWire](t, rec)
}

func TestAPIApplyPlan(t *testing.T) {
	t.Parallel()
	e, h, _ := applyAPI(t)
	rec := apiDo(t, h, "POST", "/api/apply/plan", `{"Alpha/Gain": "30"}`)
	if rec.Code != 200 {
		t.Fatalf("code %d, body %s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("content type %q", ct)
	}
	p := decode[planWire](t, rec)
	if p.State != "planned" || len(p.ID) != 6 || p.Action != "" || p.Firmware != "3.2" || p.Power != "active" {
		t.Errorf("plan = %+v", p)
	}
	if len(p.Changes) != 1 || p.Changes[0].Path != "Alpha/Gain" || p.Changes[0].Old != "12.5%" || p.Changes[0].New != "30.0%" || p.Changes[0].AlreadySet {
		t.Errorf("changes = %+v", p.Changes)
	}
	if p.Expires == nil || !p.Expires.Equal(e.clk.Now().Add(15*time.Minute)) {
		t.Errorf("expires = %v", p.Expires)
	}
	if p.Steps == nil || p.Findings == nil || len(p.Steps) != 0 || len(p.Findings) != 0 {
		t.Errorf("steps %v, findings %v: want empty lists", p.Steps, p.Findings)
	}
	for _, want := range []string{`"steps":[]`, `"findings":[]`, `"changes":[{`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("body lacks %s: %s", want, rec.Body)
		}
	}
}

func TestAPIApplyPlanBody(t *testing.T) {
	t.Parallel()
	_, h, _ := applyAPI(t)

	t.Run("empty object", func(t *testing.T) {
		p := apiPlan(t, h, `{}`)
		if p.State != "planned" || p.Changes == nil || len(p.Changes) != 0 {
			t.Errorf("plan = %+v", p)
		}
	})
	t.Run("repeated key, the last wins", func(t *testing.T) {
		p := apiPlan(t, h, `{"Alpha/Gain": "10", "Alpha/Gain": "30"}`)
		if len(p.Changes) != 1 || p.Changes[0].New != "30.0%" {
			t.Errorf("changes = %+v", p.Changes)
		}
	})
	t.Run("menu order, whatever the order of the keys", func(t *testing.T) {
		for _, body := range []string{
			`{"Alpha/Gain": "20", "Alpha/Level": "5"}`,
			`{"Alpha/Level": "5", "Alpha/Gain": "20"}`,
		} {
			p := apiPlan(t, h, body)
			var paths []string
			for _, c := range p.Changes {
				paths = append(paths, c.Path)
			}
			if !slices.Equal(paths, []string{"Alpha/Level", "Alpha/Gain"}) {
				t.Errorf("%s: order %v, want the MCu's menu order", body, paths)
			}
		}
	})
	t.Run("refused", func(t *testing.T) {
		for name, body := range map[string]string{
			"a number":        `{"Alpha/Gain": 30}`,
			"a nested object": `{"Alpha/Gain": {"v": "30"}}`,
			"an array value":  `{"Alpha/Gain": ["30"]}`,
			"the old form":    `{"set": [{"path": "Alpha/Gain", "value": "30"}]}`,
			"an array":        `[]`,
			"not JSON":        `Alpha/Gain=30`,
			"unknown path":    `{"Nope/Nothing": "1"}`,
		} {
			if rec := apiDo(t, h, "POST", "/api/apply/plan", body); rec.Code != 400 {
				t.Errorf("%s: code %d, body %s; want 400", name, rec.Code, rec.Body)
			}
		}
	})
}

func TestAPIApplyPlanLargeBody(t *testing.T) {
	t.Parallel()
	_, h, s := applyAPI(t)
	obj := func(n int) string {
		var b strings.Builder
		b.WriteByte('{')
		for i := range n {
			if i > 0 {
				b.WriteByte(',')
			}
			fmt.Fprintf(&b, `"Section %04d/Setting number %04d/Detail of it":"1"`, i, i)
		}
		b.WriteByte('}')
		return b.String()
	}
	body := obj(2000)
	if n := len(body); n < 100<<10 || n > 120<<10 {
		t.Fatalf("body is %d bytes, want about 100 KiB", n)
	}
	_, m0 := dumpsSent(s)
	rec := apiDo(t, h, "POST", "/api/apply/plan", body)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "Section 0000") {
		t.Errorf("100 KiB: code %d, body %.200s; want 400 from Set, naming the path", rec.Code, rec.Body)
	}
	if _, m := dumpsSent(s); m != m0+1 {
		t.Errorf("MCm dumps %d, want %d: the body was read whole and the plan went on", m, m0+1)
	}

	_, m0 = dumpsSent(s)
	big := obj(6000)
	if n := len(big); n < 300<<10 {
		t.Fatalf("big body is %d bytes", n)
	}
	rec = apiDo(t, h, "POST", "/api/apply/plan", big)
	if rec.Code < 400 || rec.Code > 499 {
		t.Errorf("300 KiB: code %d, want 4xx", rec.Code)
	}
	if _, m := dumpsSent(s); m != m0 {
		t.Error("a dump was taken for a body that was too large")
	}
	// The other routes keep their small cap.
	rec = apiDo(t, h, "POST", "/api/mark", `{"text":"`+strings.Repeat("x", 2<<10)+`"}`)
	if rec.Code != 400 {
		t.Errorf("mark with 2 KiB: code %d, want 400", rec.Code)
	}
}

func TestAPIApplyNeedsJSON(t *testing.T) {
	t.Parallel()
	_, h, s := applyAPI(t)
	u0, m0 := dumpsSent(s)
	for _, path := range []string{
		"/api/apply/plan", "/api/apply/close",
		"/api/apply/abc123/confirm", "/api/apply/abc123/retry", "/api/apply/abc123/rollback",
	} {
		for _, hdr := range []map[string]string{nil, {"Content-Type": "text/plain"}, {"Content-Type": "application/x-www-form-urlencoded"}} {
			if rec := apiDoHeaders(t, h, "POST", path, `{}`, hdr); rec.Code != 415 {
				t.Errorf("%s with %v: code %d, want 415", path, hdr, rec.Code)
			}
		}
	}
	if u, m := dumpsSent(s); u != u0 || m != m0 {
		t.Error("a refused request took a dump")
	}
}

func TestAPIApplyGet(t *testing.T) {
	t.Parallel()
	_, h, _ := applyAPI(t)
	rec := apiDo(t, h, "GET", "/api/apply", "")
	if rec.Code != 404 || strings.TrimSpace(rec.Body.String()) != `{"error":"no apply","ok":false}` {
		t.Errorf("none: code %d, body %s", rec.Code, rec.Body)
	}
	p := apiPlan(t, h, `{"Alpha/Level": "9"}`)
	rec = apiDo(t, h, "GET", "/api/apply", "")
	got := decode[planWire](t, rec)
	if rec.Code != 200 || got.ID != p.ID || got.State != "planned" || len(got.Changes) != 1 {
		t.Errorf("plan: code %d, %+v", rec.Code, got)
	}
}

func TestAPIApplyConfirm(t *testing.T) {
	t.Parallel()
	e, h, s := applyAPI(t)
	p := apiPlan(t, h, `{"Alpha/Gain": "30"}`)
	rec := apiDo(t, h, "POST", "/api/apply/"+p.ID+"/confirm", `{}`)
	if rec.Code != 202 || strings.TrimSpace(rec.Body.String()) != `{"ok":true}` {
		t.Fatalf("code %d, body %s", rec.Code, rec.Body)
	}
	end := waitApplyEnd(t, e.d)
	if end.State != ApplyClosed {
		t.Fatalf("the apply is %q, %q", end.State, end.Result)
	}
	rec = apiDo(t, h, "GET", "/api/apply", "")
	got := decode[planWire](t, rec)
	if rec.Code != 200 || got.ID != p.ID || got.State != "closed" || got.Action != "apply" || got.Result != ResultApplied ||
		got.Message != "applied and verified" || got.Expires != nil || len(got.Steps) == 0 || got.Findings == nil || len(got.Findings) != 0 {
		t.Errorf("record: code %d, %+v", rec.Code, got)
	}
	for _, st := range got.Steps {
		if st.At.IsZero() || st.Text == "" {
			t.Errorf("step %+v", st)
		}
	}
	if !bytes.Equal(s.Image(), gain30()) {
		t.Error("the sim does not hold the new image")
	}
	// The plan is used up.
	if rec := apiDo(t, h, "POST", "/api/apply/"+p.ID+"/confirm", `{}`); rec.Code != 404 {
		t.Errorf("second confirm: code %d, body %s; want 404", rec.Code, rec.Body)
	}
}

func TestAPIApplyOpen(t *testing.T) {
	t.Parallel()
	o := openApply(t, sim.Config{})
	h := NewHandler(o.d, nil)

	rec := apiDo(t, h, "GET", "/api/apply", "")
	got := decode[planWire](t, rec)
	if rec.Code != 200 || got.State != "open" || got.ID != o.id || got.Advice != "" && got.Advice != "rollback" {
		t.Errorf("open: code %d, %+v", rec.Code, got)
	}
	if got.FirstOpen == "" || got.FirstOpen != got.Result {
		t.Errorf("first_open %q, want the result %q", got.FirstOpen, got.Result)
	}
	if rec := apiDo(t, h, "POST", "/api/apply/plan", `{}`); rec.Code != 409 {
		t.Errorf("plan while open: code %d, want 409", rec.Code)
	}
	rec = apiDo(t, h, "POST", "/api/apply/"+o.id+"/retry", `{}`)
	if rec.Code != 202 {
		t.Fatalf("retry: code %d, body %s", rec.Code, rec.Body)
	}
	end := waitApplyEnd(t, o.d)
	if end.State != ApplyClosed || end.Action != "retry" || end.Result != ResultApplied {
		t.Errorf("after retry: %q %q %q", end.State, end.Action, end.Result)
	}
}

func TestAPIApplyRollbackAndClose(t *testing.T) {
	t.Parallel()
	o := openApply(t, sim.Config{})
	h := NewHandler(o.d, nil)
	rec := apiDo(t, h, "POST", "/api/apply/"+o.id+"/rollback", `{}`)
	if rec.Code != 202 {
		t.Fatalf("rollback: code %d, body %s", rec.Code, rec.Body)
	}
	end := waitApplyEnd(t, o.d)
	if end.State != ApplyClosed || end.Action != "rollback" || end.Result != ResultRolledBack {
		t.Errorf("after rollback: %q %q %q", end.State, end.Action, end.Result)
	}
}

func TestAPIApplyClose(t *testing.T) {
	t.Parallel()
	o := openApply(t, sim.Config{})
	h := NewHandler(o.d, nil)
	rec := apiDo(t, h, "POST", "/api/apply/close", `{}`)
	got := decode[planWire](t, rec)
	if rec.Code != 200 || got.State != "closed" || got.Result != ResultClosedByHand || got.ID != o.id {
		t.Errorf("close: code %d, %+v", rec.Code, got)
	}
	if rec := apiDo(t, h, "POST", "/api/apply/close", `{}`); rec.Code != 404 {
		t.Errorf("second close: code %d, want 404", rec.Code)
	}
}

func TestAPIApplyWrongIDDoesNotLeak(t *testing.T) {
	t.Parallel()
	e, h, s := applyAPI(t)
	p := apiPlan(t, h, `{"Alpha/Gain": "30"}`)
	for _, path := range []string{
		"/api/apply/zzzzzz/confirm", "/api/apply/zzzzzz/retry", "/api/apply/zzzzzz/rollback",
	} {
		rec := apiDo(t, h, "POST", path, `{}`)
		if rec.Code != 404 {
			t.Errorf("%s: code %d, want 404", path, rec.Code)
		}
		if strings.Contains(rec.Body.String(), p.ID) {
			t.Errorf("%s: the answer names the plan's id: %s", path, rec.Body)
		}
	}
	rec := apiDo(t, h, "POST", "/api/apply/zzzzzz/confirm", `{}`)
	if strings.TrimSpace(rec.Body.String()) != `{"error":"daemon: no such plan","ok":false}` {
		t.Errorf("body %s", rec.Body)
	}
	for _, path := range []string{"/api/apply/zzzzzz/backup/mcu", "/api/apply/zzzzzz/backup/mcm"} {
		if rec := apiDo(t, h, "GET", path, ""); rec.Code != 404 || strings.Contains(rec.Body.String(), p.ID) {
			t.Errorf("%s: code %d, body %s", path, rec.Code, rec.Body)
		}
	}
	if _, ok := e.d.Apply(); !ok {
		t.Error("the plan is gone after wrong ids")
	}
	if n := s.BootloaderConns(); n != 0 {
		t.Errorf("bootloader connections %d", n)
	}
}

func TestAPIApplyBackup(t *testing.T) {
	t.Parallel()
	f := applyFixture(t)
	_, h, _ := applyAPI(t)
	p := apiPlan(t, h, `{}`)
	for kind, lines := range map[string][]string{"mcu": f.MCu, "mcm": f.MCm} {
		rec := apiDo(t, h, "GET", "/api/apply/"+p.ID+"/backup/"+kind, "")
		if rec.Code != 200 {
			t.Fatalf("%s: code %d, body %s", kind, rec.Code, rec.Body)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "text/plain; charset=iso-8859-1" {
			t.Errorf("%s: content type %q", kind, ct)
		}
		if fw := rec.Header().Get("X-Medewi-Firmware"); fw != "3.2" {
			t.Errorf("%s: firmware %q", kind, fw)
		}
		if n := rec.Header().Get("X-Medewi-Lines"); n != strconv.Itoa(len(lines)) {
			t.Errorf("%s: lines header %q, want %d", kind, n, len(lines))
		}
		if want := strings.Join(lines, "\n") + "\n"; rec.Body.String() != want {
			t.Errorf("%s: the body is not the plan's dump", kind)
		}
	}
	if rec := apiDo(t, h, "GET", "/api/apply/zzzzzz/backup/mcu", ""); rec.Code != 404 {
		t.Errorf("wrong id: code %d, want 404", rec.Code)
	}
}

func TestAPIApplyStatusCodes(t *testing.T) {
	t.Parallel()
	wrap := func(err error) error { return fmt.Errorf("%w: reason; nothing was sent", err) }
	for _, c := range []struct {
		name string
		err  error
		want int
	}{
		{"ErrApplyInvalid", wrap(ErrApplyInvalid), 400},
		{"ErrNoPlan", ErrNoPlan, 404},
		{"ErrNoOpenApply", ErrNoOpenApply, 404},
		{"ErrApplyRunning", ErrApplyRunning, 409},
		{"ErrApplyOpen", ErrApplyOpen, 409},
		{"ErrProgramRunning", wrap(ErrProgramRunning), 409},
		{"ErrPlanStale", ErrPlanStale, 409},
		{"ErrNoLayout", wrap(ErrNoLayout), 409},
		{"ErrApplyNotStarted", wrap(ErrApplyNotStarted), 409},
		{"not started, for a damaged set", fmt.Errorf("%w: %w", ErrApplyNotStarted, ErrApplyInvalid), 409},
		{"not started, disconnected", fmt.Errorf("%w: %w", ErrApplyNotStarted, ErrDisconnected), 409},
		{"ErrNoBootloader", ErrNoBootloader, 409},
		{"ErrApplyStore", fmt.Errorf("%w: %w", ErrApplyStore, errors.New("disk full")), 500},
		{"ErrBrewOpen", ErrBrewOpen, 409},
		{"ErrReleased", ErrReleased, 409},
		{"ErrDisconnected", ErrDisconnected, 503},
		{"ErrSpecMismatch", ErrSpecMismatch, 409},
		{"ErrIncompleteDump", ErrIncompleteDump, 502},
		{"other", errors.New("x"), 500},
	} {
		if got := statusFor(c.err); got != c.want {
			t.Errorf("%s: statusFor = %d, want %d", c.name, got, c.want)
		}
	}
}

// TestAPIApplyRefusals checks the codes through the routes.
func TestAPIApplyRefusals(t *testing.T) {
	t.Parallel()
	e, h, _ := applyAPI(t)
	if rec := apiDo(t, h, "POST", "/api/apply/close", `{}`); rec.Code != 404 {
		t.Errorf("close without an open apply: code %d, want 404", rec.Code)
	}
	if rec := apiDo(t, h, "POST", "/api/apply/abc234/retry", `{}`); rec.Code != 404 {
		t.Errorf("retry without an open apply: code %d, want 404", rec.Code)
	}
	showFrame(e.d, warmUpFrame, e.clk.Now())
	rec := apiDo(t, h, "POST", "/api/apply/plan", `{}`)
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), "program") {
		t.Errorf("plan during a program: code %d, body %s", rec.Code, rec.Body)
	}
}

func TestAPIStatusApply(t *testing.T) {
	t.Parallel()
	e, h, _ := applyAPI(t)
	m := decode[map[string]any](t, apiDo(t, h, "GET", "/api/status", ""))
	if v, ok := m["apply"]; !ok || v != nil {
		t.Errorf("apply = %v, %v; want null", v, ok)
	}
	// A plan is not in the status.
	apiPlan(t, h, `{}`)
	m = decode[map[string]any](t, apiDo(t, h, "GET", "/api/status", ""))
	if m["apply"] != nil {
		t.Errorf("apply with a plan = %v; want null", m["apply"])
	}

	e.d.showApply(Apply{ID: "k3f9x2", State: ApplyOpen, Message: "partly written: the transfer was cut"})
	m = decode[map[string]any](t, apiDo(t, h, "GET", "/api/status", ""))
	ap, _ := m["apply"].(map[string]any)
	if len(ap) != 3 || ap["id"] != "k3f9x2" || ap["state"] != "open" || ap["message"] != "partly written: the transfer was cut" {
		t.Errorf("apply = %v", m["apply"])
	}
}

func TestPanelShowsApply(t *testing.T) {
	t.Parallel()
	e, h, _ := applyAPI(t)
	machine := func() string { return panelGet(t, h, "/panel/machine", "barista").Body.String() }
	lacksHTML(t, machine(), `id="apply"`)
	// Prominent: a line that says an apply is open, with its id and where
	// to look, on a coloured box of its own.
	e.d.showApply(Apply{ID: "k3f9x2", State: ApplyOpen, Message: "partly written: the transfer was cut"})
	wantHTML(t, machine(), `<div id="apply" class="open">`,
		"Apply k3f9x2 is open: partly written: the transfer was cut. See: medewictl settings apply --status")
	e.d.showApply(Apply{ID: "k3f9x2", State: ApplyRunning, Message: "sending the image"})
	wantHTML(t, machine(), `<div id="apply" class="running">`, "Apply k3f9x2 is running: sending the image")
	e.d.showApply(Apply{ID: "k3f9x2", State: ApplyClosed, Message: "done"})
	lacksHTML(t, machine(), `id="apply"`)

	css, err := panelFS.ReadFile("panel/static/panel.css")
	if err != nil {
		t.Fatal(err)
	}
	wantHTML(t, string(css), "#apply.open", "#apply.running")
}

func TestEditOrder(t *testing.T) {
	t.Parallel()
	f := applyFixture(t)
	u := backup.ParseMCu(f.MCu)
	_, changes, err := edit(f.Layout, u, f.Image, []ApplySet{
		{Path: "Alpha/Temp", Value: "90"},
		{Path: "Alpha/Gain", Value: "20"},
		{Path: "Alpha/Level", Value: "5"},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range changes {
		got = append(got, c.Path)
	}
	if want := []string{"Alpha/Level", "Alpha/Gain", "Alpha/Temp"}; !slices.Equal(got, want) {
		t.Errorf("order %v, want %v", got, want)
	}
	// A path the MCu lacks comes last, by path.
	short := backup.ParseMCu(f.MCu[:2]) // Alpha..., Level
	_, changes, err = edit(f.Layout, short, f.Image, []ApplySet{
		{Path: "Alpha/Temp", Value: "90"},
		{Path: "Alpha/Gain", Value: "20"},
		{Path: "Alpha/Level", Value: "5"},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	got = nil
	for _, c := range changes {
		got = append(got, c.Path)
	}
	if want := []string{"Alpha/Level", "Alpha/Gain", "Alpha/Temp"}; !slices.Equal(got, want) {
		t.Errorf("order %v, want %v", got, want)
	}
}

// A 202 means the apply is stored and started.
func TestAPIApplyAcceptedMeansStarted(t *testing.T) {
	t.Parallel()
	_, h, _ := applyAPI(t)
	p := apiPlan(t, h, `{"Alpha/Gain": "30"}`)
	if rec := apiDo(t, h, "POST", "/api/apply/"+p.ID+"/confirm", `{}`); rec.Code != 202 {
		t.Fatalf("confirm: code %d, body %s", rec.Code, rec.Body)
	}
	rec := apiDo(t, h, "GET", "/api/apply", "")
	got := decode[planWire](t, rec)
	if rec.Code != 200 || got.ID != p.ID || (got.State != "running" && got.State != "closed") {
		t.Errorf("right after the 202: code %d, state %q", rec.Code, got.State)
	}
}

func TestAPIApplyWrongIDWhileOpen(t *testing.T) {
	t.Parallel()
	o := openApply(t, sim.Config{})
	h := NewHandler(o.d, nil)
	for path, want := range map[string]int{
		"/api/apply/zzzzzz/retry":    404,
		"/api/apply/zzzzzz/rollback": 404,
		"/api/apply/zzzzzz/confirm":  409,
	} {
		rec := apiDo(t, h, "POST", path, `{}`)
		if rec.Code != want {
			t.Errorf("%s: code %d, want %d", path, rec.Code, want)
		}
		if strings.Contains(rec.Body.String(), o.id) {
			t.Errorf("%s: the answer names the open apply's id: %s", path, rec.Body)
		}
	}
	stillOpen(t, o.applyEnv, o.id)
}
