package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/daemon"
)

const testID = "k3f9x2"

// The JSON of the apply API, as the tests write it.
type tStep struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

type tChange struct {
	Path       string `json:"path"`
	Old        string `json:"old"`
	New        string `json:"new"`
	OldMenu    string `json:"old_menu"`
	NewMenu    string `json:"new_menu"`
	AlreadySet bool   `json:"already_set"`
	Word       bool   `json:"word"`
	OutOfRange string `json:"out_of_range"`
}

type tApply struct {
	ID        string     `json:"id"`
	State     string     `json:"state"`
	Action    string     `json:"action"`
	Firmware  string     `json:"firmware"`
	Changes   []tChange  `json:"changes"`
	Allow     bool       `json:"allow_out_of_range"`
	Power     string     `json:"power"`
	Blind     bool       `json:"blind"`
	Expires   *time.Time `json:"expires"`
	Steps     []tStep    `json:"steps"`
	Result    string     `json:"result"`
	Message   string     `json:"message"`
	Findings  []string   `json:"findings"`
	Advice    string     `json:"advice"`
	FirstOpen string     `json:"first_open"`
}

func testPlan() tApply {
	exp := time.Date(2026, 12, 4, 13, 42, 10, 0, time.UTC)
	return tApply{
		ID: testID, State: "planned", Firmware: "3.2",
		Changes:  []tChange{{Path: "PID 1/Eco", Old: "77.0°", New: "79.0°"}},
		Power:    "eco",
		Expires:  &exp,
		Steps:    []tStep{},
		Findings: []string{},
	}
}

// record is the apply after a confirm with the given steps; a closed or
// open one carries message as its last step, as medewid stores it.
func record(state, result, message string, steps ...string) tApply {
	a := testPlan()
	a.State, a.Action, a.Expires, a.Result, a.Message = state, "apply", nil, result, message
	for _, s := range steps {
		a.Steps = append(a.Steps, tStep{At: time.Date(2026, 12, 4, 13, 28, 0, 0, time.UTC), Text: s})
	}
	if message != "" {
		a.Steps = append(a.Steps, tStep{At: time.Date(2026, 12, 4, 13, 29, 0, 0, time.UTC), Text: message})
	}
	return a
}

var goodSteps = []string{
	"session ended, entering the bootloader",
	"sent 91 blocks",
	"machine is back",
	"power: back to eco",
	"MCm: identical to the image sent",
	"MCu: PID 1/Eco shows 79.0°; nothing else changed",
}

// goodPolls is a run seen by three polls: running, running, closed.
func goodPolls() []any {
	return []any{
		record("running", "", "", goodSteps[:2]...),
		record("running", "", "", goodSteps[:4]...),
		record("closed", "applied", "applied and verified", goodSteps...),
	}
}

// fakeAPI plays medewid's apply API.
type fakeAPI struct {
	t        *testing.T
	mu       sync.Mutex
	calls    []string
	planBody []byte
	planQ    string // the plan's query
	plan     tApply
	planCode int    // 0: 200
	confirm  int    // 0: 202
	confErr  string // the error text of a refused confirm
	polls    []any  // GET /api/apply in order (tApply or a status code); the last repeats
	closed   tApply // answer of close
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	writeJ := func(code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/api/apply/plan":
		if r.Header.Get("Content-Type") != "application/json" {
			f.t.Errorf("plan content type %q", r.Header.Get("Content-Type"))
		}
		f.planBody, _ = io.ReadAll(r.Body)
		f.planQ = r.URL.RawQuery
		if f.planCode != 0 {
			writeJ(f.planCode, map[string]any{"ok": false, "error": "Alpha/Gain: unknown path"})
			return
		}
		writeJ(http.StatusOK, f.plan)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/apply/"+testID+"/backup/"):
		w.Header().Set("X-Medewi-Firmware", "3.2")
		w.Header().Set("X-Medewi-Lines", "2")
		w.Header().Set("Content-Type", "text/plain; charset=iso-8859-1")
		if strings.HasSuffix(r.URL.Path, "/mcu") {
			_, _ = w.Write([]byte(mcuBody))
		} else {
			_, _ = w.Write([]byte(mcmBody))
		}
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/apply/") &&
		(strings.HasSuffix(r.URL.Path, "/confirm") || strings.HasSuffix(r.URL.Path, "/retry") || strings.HasSuffix(r.URL.Path, "/rollback")):
		if f.confirm != 0 {
			writeJ(f.confirm, map[string]any{"ok": false, "error": f.confErr})
			return
		}
		writeJ(http.StatusAccepted, map[string]any{"ok": true})
	case r.Method == http.MethodPost && r.URL.Path == "/api/apply/close":
		writeJ(http.StatusOK, f.closed)
	case r.Method == http.MethodGet && r.URL.Path == "/api/apply":
		if len(f.polls) == 0 {
			writeJ(http.StatusNotFound, map[string]any{"ok": false, "error": "no apply"})
			return
		}
		p := f.polls[0]
		if len(f.polls) > 1 {
			f.polls = f.polls[1:]
		}
		if code, ok := p.(int); ok {
			writeJ(code, map[string]any{"ok": false, "error": "boom"})
			return
		}
		writeJ(http.StatusOK, p)
	default:
		http.NotFound(w, r)
	}
}

// posts keeps the POST calls: what was sent, as against what was read.
func posts(calls []string) []string {
	var out []string
	for _, c := range calls {
		if strings.HasPrefix(c, "POST ") {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeAPI) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func newFake(t *testing.T) (*fakeAPI, *httptest.Server) {
	t.Helper()
	f := &fakeAPI{t: t, plan: testPlan(), polls: goodPolls()}
	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)
	return f, srv
}

// fakeTTY answers with in and records each write.
type fakeTTY struct {
	in     io.Reader
	mu     sync.Mutex
	writes []string
	opened int
}

func (f *fakeTTY) Read(p []byte) (int, error) { return f.in.Read(p) }

func (f *fakeTTY) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes = append(f.writes, string(p))
	return len(p), nil
}

func (f *fakeTTY) Close() error { return nil }

func newTTY(answer string) *fakeTTY { return &fakeTTY{in: strings.NewReader(answer)} }

var testNow = time.Date(2026, 12, 4, 13, 27, 10, 0, time.UTC)

// execApply runs medewictl against srv with tty as the terminal (nil:
// none), an instant poll and a fixed clock, isolated from the caller's
// environment.
func execApply(t *testing.T, srv *httptest.Server, tty *fakeTTY, args ...string) (int, string, string) {
	t.Helper()
	return execApplyIn(t, srv, tty, "", args...)
}

func execApplyIn(t *testing.T, srv *httptest.Server, tty *fakeTTY, stdin string, args ...string) (int, string, string) {
	t.Helper()
	clearEnv(t)
	var out, errb bytes.Buffer
	e := env{
		stdout: &out, stderr: &errb, stdin: strings.NewReader(stdin),
		tty: func() (io.ReadWriteCloser, error) {
			if tty == nil {
				return nil, errors.New("no tty")
			}
			tty.opened++
			return tty, nil
		},
		pollEvery: 0,
		now:       func() time.Time { return testNow },
	}
	code := runEnv(append(tlsArgs(t, srv), args...), e)
	return code, out.String(), errb.String()
}

// inOrder fails unless each of want occurs in s after the one before.
func inOrder(t *testing.T, s string, want ...string) {
	t.Helper()
	rest := s
	for _, w := range want {
		i := strings.Index(rest, w)
		if i < 0 {
			t.Fatalf("missing (in order) %q in:\n%s", w, s)
		}
		rest = rest[i+len(w):]
	}
}

const stem = "2026-12-04T132710Z_3.2_pre-apply-" + testID

func TestApplyGoodRun(t *testing.T) {
	f, srv := newFake(t)
	out := t.TempDir()
	code, stdout, stderr := execApply(t, srv, newTTY("apply\n"), "settings", "apply", "--out", out, "--set", "PID 1/Eco=79")
	if code != 0 {
		t.Fatalf("exit %d, stderr: %s", code, stderr)
	}
	want := []string{
		"plan " + testID + " (firmware 3.2), good until ",
		"  PID 1/Eco   77.0° -> 79.0°\n",
		"pre-apply backup (the settings as they are now): " + filepath.Join(out, stem) + ".{mcu.txt,mcm.hex}\n",
		"Power is eco now; medewid switches back to eco afterwards.\n",
	}
	for _, s := range goodSteps {
		want = append(want, s+"\n")
	}
	want = append(want, "applied and verified\n")
	inOrder(t, stdout, want...)
	if n := strings.Count(stdout, "applied and verified"); n != 1 {
		t.Errorf("closing message printed %d times:\n%s", n, stdout)
	}
	for _, s := range goodSteps {
		if n := strings.Count(stdout, s); n != 1 {
			t.Errorf("step %q printed %d times", s, n)
		}
	}
	for ext, body := range map[string]string{"mcu.txt": mcuBody, "mcm.hex": mcmBody} {
		b, err := os.ReadFile(filepath.Join(out, stem+"."+ext))
		if err != nil || string(b) != body {
			t.Errorf("%s: %q, %v", ext, b, err)
		}
	}
	calls := f.seen()
	wantCalls := []string{
		"POST /api/apply/plan",
		"GET /api/apply/" + testID + "/backup/mcu",
		"GET /api/apply/" + testID + "/backup/mcm",
		"POST /api/apply/" + testID + "/confirm",
		"GET /api/apply",
	}
	if len(calls) < len(wantCalls) {
		t.Fatalf("calls %v", calls)
	}
	for i, w := range wantCalls {
		if calls[i] != w {
			t.Fatalf("call %d = %q, want %q (all: %v)", i, calls[i], w, calls)
		}
	}
	for _, c := range calls[len(wantCalls):] {
		if c != "GET /api/apply" {
			t.Errorf("after the confirm: %q", c)
		}
	}
	var body map[string]string
	if err := json.Unmarshal(f.planBody, &body); err != nil || len(body) != 1 || body["PID 1/Eco"] != "79" {
		t.Errorf("plan body %s (%v)", f.planBody, err)
	}
}

func TestApplyOneWriteToTTY(t *testing.T) {
	_, srv := newFake(t)
	tty := newTTY("apply\n")
	code, _, stderr := execApply(t, srv, tty, "settings", "apply", "--set", "PID 1/Eco=79")
	if code != 0 {
		t.Fatalf("exit %d, stderr: %s", code, stderr)
	}
	if len(tty.writes) != 1 {
		t.Fatalf("%d writes to the tty, want 1: %q", len(tty.writes), tty.writes)
	}
	w := tty.writes[0]
	inOrder(t, w, "plan "+testID, "PID 1/Eco", "This resets the controller.",
		"If it fails, nothing is restored by itself: you choose retry, rollback\nor close.\n")
	if !strings.HasSuffix(w, `Type "apply" to go on: `) {
		t.Errorf("the write does not end in the question: %q", w)
	}
}

func TestApplyNo(t *testing.T) {
	f, srv := newFake(t)
	code, _, stderr := execApply(t, srv, newTTY("yes\n"), "settings", "apply", "--set", "PID 1/Eco=79")
	if code != 1 || !strings.Contains(stderr, "not applied: no yes") {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	for _, c := range f.seen() {
		if strings.HasSuffix(c, "/confirm") {
			t.Errorf("confirm sent after no: %v", f.seen())
		}
	}
}

func TestApplyNoTTY(t *testing.T) {
	f, srv := newFake(t)
	code, stdout, stderr := execApply(t, srv, nil, "settings", "apply", "--set", "PID 1/Eco=79")
	if code != 1 || !strings.Contains(stderr, "--dry-run") || !strings.Contains(stderr, "--confirm "+testID+" --yes") {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if !strings.Contains(stdout, "plan "+testID) {
		t.Errorf("stdout lacks the plan: %q", stdout)
	}
	for _, c := range f.seen() {
		if strings.HasSuffix(c, "/confirm") {
			t.Errorf("confirm sent: %v", f.seen())
		}
	}
}

func TestApplyAnswerAfterExpiry(t *testing.T) {
	f, srv := newFake(t)
	f.confirm, f.confErr = http.StatusNotFound, "daemon: no such plan"
	code, _, stderr := execApply(t, srv, newTTY("apply\n"), "settings", "apply", "--set", "PID 1/Eco=79")
	if code != 1 || !strings.Contains(stderr, "ran out") || !strings.Contains(stderr, "run the command again") {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
}

func TestApplyConfirmRefused(t *testing.T) {
	f, srv := newFake(t)
	f.confirm, f.confErr = http.StatusConflict, "the apply was not started; nothing was sent: a brew is open"
	f.polls = withPlan()
	code, _, stderr := execApply(t, srv, nil, "settings", "apply", "--confirm", testID, "--yes")
	if code != 1 || !strings.Contains(stderr, f.confErr) || strings.Contains(stderr, "ran out") {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
}

func TestApplyDryRun(t *testing.T) {
	f, srv := newFake(t)
	out := t.TempDir()
	code, stdout, stderr := execApply(t, srv, nil, "settings", "apply", "--dry-run", "--out", out, "--set", "PID 1/Eco=79")
	if code != 0 {
		t.Fatalf("exit %d, stderr: %s", code, stderr)
	}
	if !strings.HasPrefix(stdout, "plan "+testID+" (firmware ") {
		t.Errorf("the first line is not the plan id's line: %q", stdout)
	}
	inOrder(t, stdout, "plan "+testID, "PID 1/Eco   77.0° -> 79.0°",
		"pre-apply backup (the settings as they are now): "+filepath.Join(out, stem)+".{mcu.txt,mcm.hex}\n", "This resets the controller.",
		"medewictl settings apply --confirm "+testID+" (asks at the terminal)",
		"medewictl settings apply --confirm "+testID+" --yes")
	if n := dirNames(t, out); len(n) != 2 {
		t.Errorf("backup files %v", n)
	}
	for _, c := range f.seen() {
		if strings.HasSuffix(c, "/confirm") || c == "GET /api/apply" {
			t.Errorf("dry run sent %q", c)
		}
	}
}

// withPlan is polls after a GET that finds the plan, as medewid answers
// before a confirm.
func withPlan(polls ...any) []any { return append([]any{testPlan()}, polls...) }

// --confirm ID --yes prints the plan medewid holds, as the question
// shows it, then confirms it without a question.
func TestApplyConfirmYes(t *testing.T) {
	f, srv := newFake(t)
	f.polls = withPlan(goodPolls()...)
	tty := newTTY("")
	code, stdout, stderr := execApply(t, srv, tty, "settings", "apply", "--confirm", testID, "--yes")
	if code != 0 {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	inOrder(t, stdout, "plan "+testID+" (firmware 3.2)", "  PID 1/Eco   77.0° -> 79.0°\n",
		"This resets the controller.", "Power is eco now; medewid switches back to eco afterwards.\n",
		"session ended, entering the bootloader\n", "applied and verified\n")
	if tty.opened != 0 {
		t.Errorf("tty opened %d times", tty.opened)
	}
	if c := f.seen(); len(c) < 2 || c[0] != "GET /api/apply" || c[1] != "POST /api/apply/"+testID+"/confirm" {
		t.Errorf("calls %v", c)
	}
}

// --confirm ID --yes confirms only a plan it could show: no plan with
// that id, a confirmed one, or no answer is a refusal, and nothing is
// confirmed.
func TestApplyConfirmYesNeedsThePlan(t *testing.T) {
	other := testPlan()
	other.ID = "zz99zz"
	for name, c := range map[string]struct {
		polls []any
		want  string
	}{
		"no plan":           {nil, "ran out"},
		"another plan":      {[]any{other}, "replaced"},
		"already confirmed": {[]any{record("running", "", "")}, "apply " + testID + " was already confirmed"},
		"medewid fails":     {[]any{http.StatusInternalServerError}, "boom"},
	} {
		t.Run(name, func(t *testing.T) {
			f, srv := newFake(t)
			f.polls = c.polls
			code, stdout, stderr := execApply(t, srv, nil, "settings", "apply", "--confirm", testID, "--yes")
			if code != 1 || !strings.Contains(stderr, c.want) || strings.Contains(stdout, "This resets") {
				t.Errorf("exit %d, stdout %q, stderr %q; want 1 and %q", code, stdout, stderr, c.want)
			}
			for _, call := range f.seen() {
				if strings.HasSuffix(call, "/confirm") {
					t.Errorf("confirm sent")
				}
			}
		})
	}
}

// --confirm ID without --yes shows the plan medewid holds and asks.
func TestApplyConfirmAsks(t *testing.T) {
	f, srv := newFake(t)
	f.polls = append([]any{testPlan()}, goodPolls()...)
	tty := newTTY("apply\n")
	code, _, stderr := execApply(t, srv, tty, "settings", "apply", "--confirm", testID)
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if len(tty.writes) != 1 || !strings.Contains(tty.writes[0], "PID 1/Eco   77.0° -> 79.0°") {
		t.Errorf("tty writes %q", tty.writes)
	}
	// No plan with that id: it ran out.
	f.polls = nil
	code, _, stderr = execApply(t, srv, newTTY("apply\n"), "settings", "apply", "--confirm", testID)
	if code != 1 || !strings.Contains(stderr, "ran out") {
		t.Errorf("no plan: exit %d, stderr %q", code, stderr)
	}
	// A plan with another id: it was replaced.
	other := testPlan()
	other.ID = "zz99zz"
	f.polls = []any{other}
	code, _, stderr = execApply(t, srv, newTTY("apply\n"), "settings", "apply", "--confirm", testID)
	if code != 1 || !strings.Contains(stderr, "ran out") || !strings.Contains(stderr, "replaced") {
		t.Errorf("other id: exit %d, stderr %q", code, stderr)
	}
	// The same id, but no longer a plan: it was confirmed already.
	for _, state := range []string{"running", "open", "closed"} {
		f.polls = []any{record(state, "", "")}
		tty := newTTY("apply\n")
		code, _, stderr = execApply(t, srv, tty, "settings", "apply", "--confirm", testID)
		want := "apply " + testID + " was already confirmed; see: medewictl settings apply --status"
		if code != 1 || !strings.Contains(stderr, want) || strings.Contains(stderr, "ran out") || tty.opened != 0 {
			t.Errorf("%s: exit %d, stderr %q, tty opened %d", state, code, stderr, tty.opened)
		}
	}
}

// failTTY is a terminal whose write fails.
type failTTY struct{ fakeTTY }

func (*failTTY) Write([]byte) (int, error) { return 0, errors.New("broken terminal") }

// The answers that are not a yes, and a terminal that cannot be written.
func TestApplyAnswers(t *testing.T) {
	for name, answer := range map[string]string{"empty": "\n", "eof": "", "spaces": "  \n", "upper": "APPLY\n"} {
		t.Run(name, func(t *testing.T) {
			f, srv := newFake(t)
			code, _, stderr := execApply(t, srv, newTTY(answer), "settings", "apply", "--set", "PID 1/Eco=79")
			if code != 1 || !strings.Contains(stderr, "not applied: no yes") {
				t.Errorf("exit %d, stderr %q", code, stderr)
			}
			for _, c := range f.seen() {
				if strings.HasSuffix(c, "/confirm") {
					t.Errorf("confirm sent")
				}
			}
		})
	}
	t.Run("write fails", func(t *testing.T) {
		f, srv := newFake(t)
		clearEnv(t)
		var out, errb bytes.Buffer
		e := env{
			stdout: &out, stderr: &errb, stdin: strings.NewReader(""), now: func() time.Time { return testNow },
			tty: func() (io.ReadWriteCloser, error) { return &failTTY{fakeTTY{in: strings.NewReader("apply\n")}}, nil },
		}
		code := runEnv(append(tlsArgs(t, srv), "settings", "apply", "--set", "PID 1/Eco=79"), e)
		if code != 1 || !strings.Contains(errb.String(), "broken terminal") {
			t.Errorf("exit %d, stderr %q", code, errb.String())
		}
		for _, c := range f.seen() {
			if strings.HasSuffix(c, "/confirm") {
				t.Errorf("confirm sent")
			}
		}
	})
}

// When standard output is the terminal, the plan is shown once: in the
// question.
func TestApplyStdoutTerminal(t *testing.T) {
	_, srv := newFake(t)
	clearEnv(t)
	tty := newTTY("apply\n")
	var out, errb bytes.Buffer
	e := env{
		stdout: &out, stderr: &errb, stdin: strings.NewReader(""), stdoutTerminal: true,
		now: func() time.Time { return testNow },
		tty: func() (io.ReadWriteCloser, error) { return tty, nil },
	}
	if code := runEnv(append(tlsArgs(t, srv), "settings", "apply", "--set", "PID 1/Eco=79"), e); code != 0 {
		t.Fatalf("exit %d, stderr %s", code, errb.String())
	}
	if strings.Contains(out.String(), "plan "+testID) || strings.Contains(out.String(), "This resets") {
		t.Errorf("stdout repeats the plan:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "applied and verified\n") || len(tty.writes) != 1 || !strings.Contains(tty.writes[0], "plan "+testID) {
		t.Errorf("stdout %q, tty %q", out.String(), tty.writes)
	}
}

func TestApplyUnexpectedState(t *testing.T) {
	for _, state := range []string{"planned", "weird"} {
		t.Run(state, func(t *testing.T) {
			f, srv := newFake(t)
			f.polls = withPlan(record("running", "", "", goodSteps[:1]...), record(state, "", ""))
			code, _, stderr := execApply(t, srv, nil, "settings", "apply", "--confirm", testID, "--yes")
			want := "unexpected state " + state + "; see: medewictl settings apply --status"
			if code != 1 || !strings.Contains(stderr, want) {
				t.Errorf("exit %d, stderr %q", code, stderr)
			}
		})
	}
}

// The backup's two names take the plan's firmware, not each dump's header.
func TestApplyBackupFirmwareFromPlan(t *testing.T) {
	f, srv := newFake(t)
	f.plan.Firmware = "3.3"
	out := t.TempDir()
	code, stdout, stderr := execApply(t, srv, nil, "settings", "apply", "--dry-run", "--out", out, "--set", "a=1")
	if code != 0 {
		t.Fatalf("exit %d, stderr %s", code, stderr)
	}
	want := "2026-12-04T132710Z_3.3_pre-apply-" + testID
	if !strings.Contains(stdout, "pre-apply backup (the settings as they are now): "+filepath.Join(out, want)+".{mcu.txt,mcm.hex}\n") {
		t.Errorf("stdout %q", stdout)
	}
	n := dirNames(t, out)
	if len(n) != 2 || n[0] != want+".mcm.hex" || n[1] != want+".mcu.txt" {
		t.Errorf("files %v", n)
	}
}

func TestApplyUsage(t *testing.T) {
	notShape := filepath.Join(t.TempDir(), "list.json")
	if err := os.WriteFile(notShape, []byte(`["a","b"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	// The file holds strings only (issue #108): a JSON boolean or number
	// is refused, and the error says which value and what to write.
	boolean := filepath.Join(t.TempDir(), "bool.json")
	if err := os.WriteFile(boolean, []byte(`{"Eco/Eco": "45", "Profiles/Execute PI": true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	number := filepath.Join(t.TempDir(), "number.json")
	if err := os.WriteFile(number, []byte(`{"Eco/Eco": 45}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"yes with set", []string{"--set", "a=1", "--yes"}, "--yes needs --confirm ID, --retry ID or --rollback ID: a yes covers a plan that was shown"},
		{"yes with close", []string{"--close", "--yes"}, "--yes needs --confirm ID"},
		{"set and json", []string{"--set", "a=1", "--json", notShape}, "--set"},
		{"no equals", []string{"--set", "novalue"}, "novalue"},
		{"empty path", []string{"--set", "=1"}, "--set"},
		{"json not the shape", []string{"--json", notShape}, notShape},
		{"json missing", []string{"--json", filepath.Join(t.TempDir(), "none.json")}, "none.json"},
		{"json boolean", []string{"--json", boolean}, `"Profiles/Execute PI": the value must be a string, such as "on" or "45"`},
		{"json number", []string{"--json", number}, `"Eco/Eco": the value must be a string, such as "on" or "45"`},
		{"confirm dry-run", []string{"--confirm", testID, "--dry-run"}, "--dry-run"},
		{"two forms", []string{"--close", "--status"}, "--set"},
		{"three forms", []string{"--confirm", testID, "--retry", testID}, "--set"},
		{"none", nil, "--set"},
		{"out with close", []string{"--close", "--out", "x"}, "--out"},
		{"arguments", []string{"--status", "extra"}, "extra"},
		{"empty id", []string{"--confirm", ""}, "ID"},
		{"yes with dry-run", []string{"--set", "a=1", "--dry-run", "--yes"}, "--yes needs --confirm ID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, srv := newFake(t)
			code, _, stderr := execApply(t, srv, newTTY("apply\n"), append([]string{"settings", "apply"}, tc.args...)...)
			if code != 2 || !strings.Contains(stderr, tc.want) {
				t.Errorf("exit %d, stderr %q, want 2 and %q", code, stderr, tc.want)
			}
			if c := f.seen(); len(c) != 0 {
				t.Errorf("sent %v", c)
			}
		})
	}
}

func TestApplySetAndJSONSame(t *testing.T) {
	planBody := func(stdin string, args ...string) map[string]string {
		t.Helper()
		f, srv := newFake(t)
		code, _, stderr := execApplyIn(t, srv, nil, stdin, append([]string{"settings", "apply", "--dry-run"}, args...)...)
		if code != 0 {
			t.Fatalf("%v: exit %d, stderr %s", args, code, stderr)
		}
		var m map[string]string
		if err := json.Unmarshal(f.planBody, &m); err != nil {
			t.Fatalf("%v: body %s: %v", args, f.planBody, err)
		}
		return m
	}
	file := filepath.Join(t.TempDir(), "set.json")
	if err := os.WriteFile(file, []byte(`{"A/B":"1","C":"x=y"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"A/B": "1", "C": "x=y"}
	for name, got := range map[string]map[string]string{
		"set":   planBody("", "--set", "A/B=1", "--set", "C=x=y"),
		"json":  planBody("", "--json", file),
		"stdin": planBody(`{"A/B":"1","C":"x=y"}`, "--json", "-"),
	} {
		if len(got) != len(want) || got["A/B"] != "1" || got["C"] != "x=y" {
			t.Errorf("%s: body %v, want %v", name, got, want)
		}
	}
	// A value with a comma stays one value.
	if got := planBody("", "--set", "A=1,2"); got["A"] != "1,2" {
		t.Errorf("comma: %v", got)
	}
	// No --set at all is not a form, but an empty file is: {} plans no change.
	empty := filepath.Join(t.TempDir(), "empty.json")
	if err := os.WriteFile(empty, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := planBody("", "--json", empty); len(got) != 0 {
		t.Errorf("empty: %v", got)
	}
	// A repeated key in a file: the last one wins, as in medewid.
	dup := filepath.Join(t.TempDir(), "dup.json")
	if err := os.WriteFile(dup, []byte(`{"A":"1","A":"2"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := planBody("", "--json", dup); got["A"] != "2" {
		t.Errorf("dup: %v", got)
	}

	f, srv := newFake(t)
	if code, _, stderr := execApply(t, srv, nil, "settings", "apply", "--set", "a=1", "--set", "a=2"); code != 2 || !strings.Contains(stderr, `"a"`) {
		t.Errorf("twice: exit %d, stderr %q", code, stderr)
	}
	num := filepath.Join(t.TempDir(), "num.json")
	if err := os.WriteFile(num, []byte(`{"A":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := execApply(t, srv, nil, "settings", "apply", "--json", num); code != 2 || !strings.Contains(stderr, "strings") {
		t.Errorf("number: exit %d, stderr %q", code, stderr)
	}
	if c := f.seen(); len(c) != 0 {
		t.Errorf("sent %v", c)
	}
}

func TestApplyPlanRefused(t *testing.T) {
	f, srv := newFake(t)
	f.planCode = http.StatusBadRequest
	code, _, stderr := execApply(t, srv, newTTY("apply\n"), "settings", "apply", "--set", "Alpha/Gain=3")
	if code != 1 || !strings.Contains(stderr, "Alpha/Gain: unknown path") {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
}

func TestApplyPlanLines(t *testing.T) {
	f, srv := newFake(t)
	f.plan.Changes = []tChange{
		{Path: "PID 1/Eco", Old: "77.0°", New: "77.0°", AlreadySet: true},
		{Path: "Profile/Slot", Old: "Lever", New: "3"},
		{Path: "Alpha/New", Old: "", New: "12"},
		{Path: "Alpha/Mode", Old: "STOP", New: "1", Word: true},
		{Path: "Alpha/Kind", Old: "Auto", New: "2", AlreadySet: true, Word: true},
		// The menu's forms, where medewid sends them: in place of Old and
		// New, a word without the note.
		{Path: "Menu/End", Old: "STOP", New: "1", OldMenu: "STOP (0)", NewMenu: "SUSTAIN (1)", Word: true},
		{Path: "Menu/Switch", Old: "/", New: "0", OldMenu: "on", NewMenu: "off", Word: true},
		{Path: "Menu/On", Old: "/", New: "1", OldMenu: "on", NewMenu: "on", AlreadySet: true, Word: true},
		{Path: "Menu/Unset", Old: "-°", New: "0.0°", OldMenu: "93.3°", NewMenu: "-"},
		{Path: "Menu/Gone", Old: "", New: "5", OldMenu: "", NewMenu: "-"},
	}
	f.plan.Power, f.plan.Blind = "cold", true
	code, stdout, stderr := execApply(t, srv, nil, "settings", "apply", "--dry-run", "--set", "x=1")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	inOrder(t, stdout,
		"  PID 1/Eco      77.0° (already set)\n",
		"  Profile/Slot   Lever -> 3\n",
		"  Alpha/New      (not shown) -> 12\n",
		"  Alpha/Mode     STOP -> 1 (the number stored; the menu shows a word for it)\n",
		"  Alpha/Kind     Auto (already set: stored as 2)\n",
		"  Menu/End       STOP (0) -> SUSTAIN (1)\n",
		"  Menu/Switch    on -> off\n",
		"  Menu/On        on (already set)\n",
		"  Menu/Unset     93.3° -> -\n",
		"  Menu/Gone      (not shown) -> -\n",
		"The machine is in cold mode; cold mode will be lost.\n",
		"medewid cannot see whether a program runs.\n",
	)
	if strings.Contains(stdout, "nothing changes") {
		t.Errorf("real changes, but says nothing changes:\n%s", stdout)
	}

	f.plan.Changes = []tChange{{Path: "PID 1/Eco", Old: "77.0°", New: "77.0°", AlreadySet: true}}
	f.plan.Power, f.plan.Blind = "active", false
	_, stdout, _ = execApply(t, srv, nil, "settings", "apply", "--dry-run", "--set", "x=1")
	inOrder(t, stdout, "(already set)", "nothing changes; the image is written back as it is\n", "This resets")
	if strings.Contains(stdout, "Power is") || strings.Contains(stdout, "cold mode will be lost") ||
		strings.Contains(stdout, "cannot see") || strings.Contains(stdout, "not known") {
		t.Errorf("active, not blind:\n%s", stdout)
	}
	for _, power := range []string{"unknown", "", "turbo"} {
		f.plan.Power = power
		_, stdout, _ = execApply(t, srv, nil, "settings", "apply", "--dry-run", "--set", "x=1")
		if !strings.Contains(stdout, "The power state is not known; medewid does not switch it back.\n") {
			t.Errorf("power %q:\n%s", power, stdout)
		}
	}
	f.plan.Power = "active"
	f.plan.Changes = []tChange{}
	_, stdout, _ = execApply(t, srv, nil, "settings", "apply", "--dry-run", "--set", "x=1")
	if !strings.Contains(stdout, "nothing changes; the image is written back as it is\n") {
		t.Errorf("no changes:\n%s", stdout)
	}
}

func TestApplyOpenEnd(t *testing.T) {
	f, srv := newFake(t)
	reason := "partly written: the bootloader refused the image at block 40"
	open := record("open", reason, reason, goodSteps[:2]...)
	open.Advice = "rollback"
	f.polls = []any{record("running", "", "", goodSteps[:1]...), open}
	out := t.TempDir()
	code, stdout, stderr := execApply(t, srv, newTTY("apply\n"), "settings", "apply", "--out", out, "--set", "PID 1/Eco=79")
	if code != 1 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if n := strings.Count(stdout+stderr, reason); n != 1 {
		t.Errorf("reason printed %d times:\nstdout %s\nstderr %s", n, stdout, stderr)
	}
	inOrder(t, stderr,
		"The apply "+testID+" is open. The machine may show wrong settings.\n",
		"medewictl settings apply --rollback "+testID, "the bootloader refused the image",
		"medewictl settings apply --retry "+testID,
		"medewictl settings apply --close",
		"The old image: "+filepath.Join(out, stem)+".mcm.hex\n",
	)

	// Without advice the retry comes first; without a backup no old image.
	open.Advice = ""
	f.polls = withPlan(open)
	code, _, stderr = execApply(t, srv, nil, "settings", "apply", "--confirm", testID, "--yes")
	if code != 1 {
		t.Fatalf("exit %d", code)
	}
	inOrder(t, stderr, "--retry "+testID, "--rollback "+testID, "--close")
	if strings.Contains(stderr, "The old image") || strings.Contains(stderr, "refused") {
		t.Errorf("stderr %q", stderr)
	}
}

func TestApplyExitCodes(t *testing.T) {
	for _, tc := range []struct {
		result, message string
		findings        []string
		code            int
		stdout, stderr  string
	}{
		{"applied", "applied and verified", nil, 0, "applied and verified\n", ""},
		{"applied-unchecked", "applied; the settings as the machine shows them were not checked", nil, 0, "were not checked\n", "warning"},
		{"rolled-back", "rolled back and verified", nil, 0, "rolled back and verified\n", ""},
		{"applied-finding", "applied, with a finding", []string{"PID 1/Eco: asked 79.0°, shown 78.0°"}, 1, "PID 1/Eco: asked 79.0°, shown 78.0°\n", ""},
		{"not-applied", "not applied: nothing was sent (busy)", nil, 1, "not applied: nothing was sent (busy)\n", ""},
	} {
		t.Run(tc.result, func(t *testing.T) {
			f, srv := newFake(t)
			r := record("closed", tc.result, tc.message, goodSteps[:1]...)
			if tc.findings != nil {
				r.Findings = tc.findings
			}
			f.polls = withPlan(r)
			code, stdout, stderr := execApply(t, srv, nil, "settings", "apply", "--confirm", testID, "--yes")
			if code != tc.code || !strings.Contains(stdout, tc.stdout) || !strings.Contains(stderr, tc.stderr) {
				t.Errorf("exit %d (want %d)\nstdout %q\nstderr %q", code, tc.code, stdout, stderr)
			}
			if tc.stderr == "" && stderr != "" {
				t.Errorf("stderr %q", stderr)
			}
		})
	}
}

func TestApplyRetryRollback(t *testing.T) {
	for _, form := range []string{"retry", "rollback"} {
		t.Run(form, func(t *testing.T) {
			f, srv := newFake(t)
			tty := newTTY("apply\n")
			code, _, stderr := execApply(t, srv, tty, "settings", "apply", "--"+form, testID)
			if code != 0 {
				t.Fatalf("exit %d, stderr %q", code, stderr)
			}
			image := map[string]string{"retry": "the new image", "rollback": "the old image"}[form]
			if len(tty.writes) != 1 || !strings.Contains(tty.writes[0], image) ||
				!strings.Contains(tty.writes[0], "This resets the controller.") {
				t.Errorf("tty %q", tty.writes)
			}
			if c := posts(f.seen()); len(c) == 0 || c[0] != "POST /api/apply/"+testID+"/"+form {
				t.Errorf("calls %v", c)
			}
			// No: nothing is sent.
			f2, srv2 := newFake(t)
			if code, _, _ := execApply(t, srv2, newTTY("no\n"), "settings", "apply", "--"+form, testID); code != 1 || len(posts(f2.seen())) != 0 {
				t.Errorf("no: exit %d, calls %v", code, f2.seen())
			}
			// --yes asks nothing.
			f3, srv3 := newFake(t)
			if form == "confirm" {
				f3.polls = withPlan(goodPolls()...)
			}
			tty3 := newTTY("")
			if code, _, _ := execApply(t, srv3, tty3, "settings", "apply", "--"+form, testID, "--yes"); code != 0 || tty3.opened != 0 {
				t.Errorf("--yes: exit %d, tty opened %d, calls %v", code, tty3.opened, f3.seen())
			}
		})
	}
}

func TestApplyLostDaemon(t *testing.T) {
	f, srv := newFake(t)
	f.polls = withPlan(record("running", "", "", goodSteps[:1]...), 500, 500, 500, record("closed", "applied", "applied and verified"))
	code, _, stderr := execApply(t, srv, nil, "settings", "apply", "--confirm", testID, "--yes")
	if code != 1 || !strings.Contains(stderr, "lost medewid; the apply runs on: medewictl settings apply --status") {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	// Two failures in a row are not three.
	f.polls = withPlan(500, 500, record("closed", "applied", "applied and verified"))
	if code, _, stderr := execApply(t, srv, nil, "settings", "apply", "--confirm", testID, "--yes"); code != 0 {
		t.Errorf("two failures: exit %d, stderr %q", code, stderr)
	}
}

func TestApplyClose(t *testing.T) {
	f, srv := newFake(t)
	f.closed = record("closed", "closed-by-hand", "the machine holds the old settings")
	tty := newTTY("")
	code, stdout, stderr := execApply(t, srv, tty, "settings", "apply", "--close")
	if code != 0 || stdout != "the machine holds the old settings\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if tty.opened != 0 {
		t.Error("close asked")
	}
	if c := f.seen(); len(c) != 1 || c[0] != "POST /api/apply/close" {
		t.Errorf("calls %v", c)
	}
}

func TestApplyStatus(t *testing.T) {
	f, srv := newFake(t)
	reason := "MCm: 3 rows differ from the new image"
	f.polls = []any{record("open", reason, reason, goodSteps[:2]...)}
	out := t.TempDir()
	code, stdout, stderr := execApply(t, srv, nil, "settings", "apply", "--status", "--out", out)
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	inOrder(t, stdout, "apply "+testID+" (firmware 3.2): open", "PID 1/Eco   77.0° -> 79.0°",
		goodSteps[0], goodSteps[1], reason,
		"--retry "+testID, "--rollback "+testID, "--close",
		"pre-apply backup (the settings from before the apply): "+filepath.Join(out, stem)+".{mcu.txt,mcm.hex}\n")
	if n := dirNames(t, out); len(n) != 2 {
		t.Errorf("files %v", n)
	}

	// A plan shows as the plan.
	f.polls = []any{testPlan()}
	_, stdout, _ = execApply(t, srv, nil, "settings", "apply", "--status")
	inOrder(t, stdout, "plan "+testID+" (firmware 3.2), good until", "PID 1/Eco   77.0° -> 79.0°")

	// None.
	f.polls = nil
	code, stdout, _ = execApply(t, srv, nil, "settings", "apply", "--status")
	if code != 0 || stdout != "no apply\n" {
		t.Errorf("none: exit %d, stdout %q", code, stdout)
	}
}

func TestApplyNoOutDir(t *testing.T) {
	f, srv := newFake(t)
	code, stdout, stderr := execApply(t, srv, nil, "settings", "apply", "--dry-run", "--set", "PID 1/Eco=79")
	if code != 0 || !strings.Contains(stdout, "backup: kept in medewid; save it with medewictl settings apply --status --out DIR\n") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	for _, c := range f.seen() {
		if strings.Contains(c, "/backup/") {
			t.Errorf("fetched %q", c)
		}
	}
}

func TestApplyOutFromEnv(t *testing.T) {
	_, srv := newFake(t)
	dir := t.TempDir()
	clearEnv(t)
	t.Setenv(envBackupDir, dir)
	var out, errb bytes.Buffer
	e := env{
		stdout: &out, stderr: &errb, stdin: strings.NewReader(""), now: func() time.Time { return testNow },
		tty: func() (io.ReadWriteCloser, error) { return nil, errors.New("no tty") },
	}
	if code := runEnv(append(tlsArgs(t, srv), "settings", "apply", "--dry-run", "--set", "a=1"), e); code != 0 {
		t.Fatalf("exit %d, stderr %s", code, errb.String())
	}
	if n := dirNames(t, dir); len(n) != 2 {
		t.Errorf("files %v", n)
	}
	// --status saves only with --out, not from the variable.
	errb.Reset()
	e.now = func() time.Time { return testNow.Add(time.Hour) } // a write would add files
	if code := runEnv(append(tlsArgs(t, srv), "settings", "apply", "--status"), e); code != 0 {
		t.Fatalf("status: exit %d, stderr %s", code, errb.String())
	}
	if n := dirNames(t, dir); len(n) != 2 {
		t.Errorf("status wrote: %v", n)
	}
}

// --status names the first reason an apply was open, once a retry that
// sent nothing has replaced the result.
func TestApplyStatusFirstOpen(t *testing.T) {
	cut := "partly written: the transfer was cut after block 40 of 91"
	notSent := "retry not sent: the machine did not go idle; the apply is still open"
	f, srv := newFake(t)
	open := record("open", notSent, notSent, "session ended, entering the bootloader", cut, "retry: sending the new image again; it was open: "+cut)
	open.Action, open.FirstOpen = "retry", cut
	f.polls = []any{open}
	code, stdout, _ := execApply(t, srv, nil, "settings", "apply", "--status")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	inOrder(t, stdout, notSent+"\n", "first open because: "+cut+"\n", "is open.")

	// The first time open, the reason is the message: no second line.
	first := record("open", cut, cut, "session ended, entering the bootloader")
	first.FirstOpen = cut
	f.polls = []any{first}
	if _, stdout, _ := execApply(t, srv, nil, "settings", "apply", "--status"); strings.Contains(stdout, "first open because") {
		t.Errorf("first open, but the extra line:\n%s", stdout)
	}
}

func TestStatusShowsApply(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"connected":true,"power":"eco","firmware":"3.2","last_brew":null,` +
			`"apply":{"id":"k3f9x2","state":"open","message":"partly written"}}`))
	}))
	defer srv.Close()
	code, stdout, stderr := exec(t, srv, "machine", "status")
	if code != 0 || !strings.Contains(stdout, "apply: k3f9x2 open: partly written\n") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	srv2 := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"connected":true,"apply":null}`))
	}))
	defer srv2.Close()
	if _, stdout, _ := exec(t, srv2, "machine", "status"); strings.Contains(stdout, "apply") {
		t.Errorf("no apply, but: %q", stdout)
	}
}

// The settings page says where a setting's path comes from.
func TestSettingsPageTellsPaths(t *testing.T) {
	var buf bytes.Buffer
	writeGroup(&buf, "settings")
	inOrder(t, buf.String(),
		"restarts the controller",
		"levabak show",
		"settings backup --out DIR",
		"levabak show --path 'PID 1/' DIR",
		"levabak write --check --newest --set 'PATH=VALUE' DIR",
		"VALUE is a number as levabak show prints it; the unit may be left out\n",
		"(50 or 50min); - means \"not set\" where the setting has that.\n",
	)
}

// The help says where a setting's path comes from.
func TestApplyHelpTellsPaths(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want []string
	}{
		{"apply", []string{"settings", "apply", "--help"}, []string{"levabak show", "the unit tells them apart", "OUT OF RANGE", "--rollback", "--set"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, srv := newFake(t)
			code, _, stderr := execApply(t, srv, nil, tc.args...)
			if code != 0 {
				t.Fatalf("exit %d, stderr %q", code, stderr)
			}
			inOrder(t, stderr, tc.want...)
			if c := f.seen(); len(c) != 0 {
				t.Errorf("sent %v", c)
			}
		})
	}
}

// A refused plan for an unknown path points to where paths come from; other
// refusals do not.
func TestApplyPlanRefusedHint(t *testing.T) {
	const hint = "paths are those of \"levabak show\"; see medewictl settings apply --help\n"
	f, srv := newFake(t)
	f.planCode = http.StatusBadRequest
	code, _, stderr := execApply(t, srv, newTTY("apply\n"), "settings", "apply", "--set", "Alpha/Gain=3")
	if code != 1 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	inOrder(t, stderr, "Alpha/Gain: unknown path\n", "medewictl: "+hint)

	f.planCode = http.StatusConflict
	_, _, stderr = execApply(t, srv, newTTY("apply\n"), "settings", "apply", "--set", "Alpha/Gain=3")
	if strings.Contains(stderr, "levabak show") {
		t.Errorf("409: hint printed: %q", stderr)
	}
	// A refused confirm is no plan request: no hint.
	f.planCode = 0
	f.confirm, f.confErr = http.StatusBadRequest, "bad"
	f.polls = withPlan()
	_, _, stderr = execApply(t, srv, nil, "settings", "apply", "--confirm", testID, "--yes")
	if strings.Contains(stderr, "levabak show") {
		t.Errorf("confirm 400: hint printed: %q", stderr)
	}
}

// An id that does not have an id's form is refused before any request and
// before any question.
func TestApplyBadID(t *testing.T) {
	for _, flag := range []string{"confirm", "retry", "rollback"} {
		for _, id := range []string{"--help", "K3F9X2", "k3f9x", "k3f9x22", "k3f9x1", "k3f9xo", "k3f9x-"} {
			for _, yes := range []bool{false, true} {
				args := []string{"settings", "apply", "--" + flag, id}
				if yes {
					args = append(args, "--yes")
				}
				f, srv := newFake(t)
				tty := newTTY("apply\n")
				code, stdout, stderr := execApply(t, srv, tty, args...)
				want := "medewictl: --" + flag + " wants an apply id, such as k3f9x2 (see medewictl settings apply --status); got \"" + id + "\"\n"
				if code != 2 || stderr != want {
					t.Errorf("%v: exit %d, stderr %q, want 2 and %q", args, code, stderr, want)
				}
				if stdout != "" || tty.opened != 0 || len(f.seen()) != 0 {
					t.Errorf("%v: stdout %q, tty opened %d, calls %v", args, stdout, tty.opened, f.seen())
				}
			}
		}
	}
}

// The plan line gives the minutes left until the plan runs out, from the
// injected clock, rounded up; under one minute it says so, and a plan
// whose expiry has passed says it ran out.
func TestApplyPlanMinutesLeft(t *testing.T) {
	for _, tc := range []struct {
		left time.Duration
		want string
	}{
		{15*time.Minute - 3*time.Second, "(15 min)"}, // a fresh plan, read a moment after medewid made it
		{14*time.Minute + time.Second, "(15 min)"},
		{14 * time.Minute, "(14 min)"},
		{time.Minute, "(1 min)"},
		{59 * time.Second, "(under a minute)"},
		{time.Second, "(under a minute)"},
		{0, "(ran out)"},
		{-5 * time.Minute, "(ran out)"},
	} {
		f, srv := newFake(t)
		exp := testNow.Add(tc.left)
		f.plan.Expires = &exp
		_, stdout, stderr := execApply(t, srv, nil, "settings", "apply", "--dry-run", "--set", "PID 1/Eco=79")
		want := "plan " + testID + " (firmware 3.2), good until " + exp.Local().Format(time.TimeOnly) + " " + tc.want + "\n"
		if !strings.Contains(stdout, want) {
			t.Errorf("left %v: want %q in stdout %q (stderr %q)", tc.left, want, stdout, stderr)
		}
		// --status of a plan shows the same line.
		f.polls = []any{f.plan}
		if _, stdout, _ := execApply(t, srv, nil, "settings", "apply", "--status"); !strings.Contains(stdout, want) {
			t.Errorf("status, left %v: want %q in %q", tc.left, want, stdout)
		}
	}
}

// The client checks an id's form with the daemon's alphabet and length.
// The import is test-only: the medewictl binary does not link the daemon.
func TestApplyIDFormMatchesDaemon(t *testing.T) {
	if applyIDAlphabet != daemon.ApplyIDAlphabet || applyIDLen != daemon.ApplyIDLen {
		t.Fatalf("client id form %q/%d, daemon %q/%d", applyIDAlphabet, applyIDLen, daemon.ApplyIDAlphabet, daemon.ApplyIDLen)
	}
}

// No 400 hint on retry or rollback: they are no plan request.
func TestApplyRestartNoPathHint(t *testing.T) {
	for _, form := range []string{"retry", "rollback"} {
		f, srv := newFake(t)
		f.confirm, f.confErr = http.StatusBadRequest, "bad"
		code, _, stderr := execApply(t, srv, nil, "settings", "apply", "--"+form, testID, "--yes")
		if code != 1 || strings.Contains(stderr, "levabak show") {
			t.Errorf("%s 400: exit %d, stderr %q", form, code, stderr)
		}
	}
}

// The open apply's lines are absent for a closed and for a running apply.
func TestApplyGuidanceOnlyWhenOpen(t *testing.T) {
	for _, a := range []tApply{
		record("closed", "applied", "applied and verified", goodSteps...),
		record("running", "", "", goodSteps[:2]...),
	} {
		f, srv := newFake(t)
		f.polls = []any{a}
		_, stdout, stderr := execApply(t, srv, nil, "settings", "apply", "--status")
		if strings.Contains(stdout+stderr, "Either way works") || strings.Contains(stdout+stderr, "To see what the machine holds") {
			t.Errorf("%s: stdout %q, stderr %q", a.State, stdout, stderr)
		}
	}
	f, srv := newFake(t)
	f.polls = withPlan(goodPolls()...)
	code, stdout, stderr := execApply(t, srv, nil, "settings", "apply", "--confirm", testID, "--yes")
	if code != 0 || strings.Contains(stdout+stderr, "Either way works") || strings.Contains(stdout+stderr, "To see what the machine holds") {
		t.Errorf("good run: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

// Without advice (a cut transfer, a read-back that differs, a machine that
// did not come back) the open end says either way works, and it always
// says how to see what the machine holds.
func TestApplyOpenGuidance(t *testing.T) {
	const either = "Either way works here: --retry sends the new settings, --rollback the old ones.\n"
	const holds = "To see what the machine holds now: medewictl settings backup --out DIR, then levabak diff with the pre-apply backup.\n"
	reason := "partly written: the transfer was cut after block 40 of 91"
	open := record("open", reason, reason, goodSteps[:2]...)

	f, srv := newFake(t)
	f.polls = []any{open}
	out := t.TempDir()
	code, _, stderr := execApply(t, srv, newTTY("apply\n"), "settings", "apply", "--out", out, "--set", "PID 1/Eco=79")
	if code != 1 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	inOrder(t, stderr, "is open.", either, "--retry "+testID, "--rollback "+testID, "--close", holds, "The old image: ")

	f.polls = []any{open}
	_, stdout, _ := execApply(t, srv, nil, "settings", "apply", "--status")
	inOrder(t, stdout, "is open.", either, "--retry "+testID, "--rollback "+testID, "--close", holds)

	// Advised rollback: the advised line, not the either-way line.
	open.Advice = "rollback"
	f.polls = withPlan(open)
	_, _, stderr = execApply(t, srv, nil, "settings", "apply", "--confirm", testID, "--yes")
	inOrder(t, stderr, "(advised: the bootloader refused the image)", "--close", holds)
	f.polls = []any{open}
	_, stdout, _ = execApply(t, srv, nil, "settings", "apply", "--status")
	inOrder(t, stdout, "(advised: the bootloader refused the image)", "--close", holds)
	if strings.Contains(stderr+stdout, "Either way") {
		t.Errorf("advised rollback, but either-way line:\nstderr %s\nstdout %s", stderr, stdout)
	}
}
