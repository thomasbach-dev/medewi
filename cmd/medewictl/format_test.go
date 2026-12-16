package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	roasterJSON = `{"id":7,"name":"Roaster One","location":"","website":"","notes":""}`
	coffeeJSON  = `{"id":8,"name":"medium roast A","roaster_id":7,"roaster_name":"Roaster One","roasted_on":null,"first_frozen_on":null,"notes":""}`
	drinkJSON   = `{"id":10,"name":"espresso"}`
	versionJSON = `{"id":3,"seq":3,"created_at":"2026-12-07T09:00:00Z","temperature_c":92,"grind":"2.4","target_out_g":45,` +
		`"dose":"Dbl Espresso","dose_volume_ml":62,"note":"","profile_id":2,"profile_name":"soak","profile_label":"TEST B"}`
	statusJSON = `{"connected":true,"spec_ok":true,"ready":false,"machine_ready":true,"brew_open":false,` +
		`"power":"eco","firmware":"3.2","temp":91.5,"setpoint":null,"last_brew":null,"display":null}`
)

// formatCase is one command that takes --format json: the server it needs,
// its arguments, whether it prints an object or an array, and a key whose
// value must be what the daemon answered.
type formatCase struct {
	name   string
	lists  map[string]string
	reply  string // the answer to a write
	args   []string
	array  bool
	key    string // a key of the object, or of the first element of the array
	value  any    // its value, as encoding/json decodes it
	length int    // for an array, how many elements
}

func formatCases() []formatCase {
	rec := recipeOne
	return []formatCase{
		{name: "roaster list", lists: map[string]string{"/api/roasters": "[" + roasterJSON + "]"}, args: []string{"roaster", "list"}, array: true, key: "id", value: 7.0, length: 1},
		{name: "coffee list", lists: map[string]string{"/api/coffees": "[" + coffeeJSON + "]"}, args: []string{"coffee", "list"}, array: true, key: "id", value: 8.0, length: 1},
		{name: "drink list", lists: map[string]string{"/api/drinks": "[" + drinkJSON + "]"}, args: []string{"drink", "list"}, array: true, key: "id", value: 10.0, length: 1},
		{name: "roaster add", reply: roasterJSON, args: []string{"roaster", "add", "Roaster One"}, key: "id", value: 7.0},
		{name: "roaster set", lists: map[string]string{"/api/roasters": "[" + roasterJSON + "]"}, reply: roasterJSON, args: []string{"roaster", "set", "7", "--notes", "x"}, key: "id", value: 7.0},
		{name: "coffee add", reply: coffeeJSON, args: []string{"coffee", "add", "medium roast A"}, key: "id", value: 8.0},
		{name: "coffee set", lists: map[string]string{"/api/coffees": "[" + coffeeJSON + "]"}, reply: coffeeJSON, args: []string{"coffee", "set", "8", "--notes", "x"}, key: "id", value: 8.0},
		{name: "drink add", reply: drinkJSON, args: []string{"drink", "add", "espresso"}, key: "id", value: 10.0},
		{name: "drink rename", reply: drinkJSON, args: []string{"drink", "rename", "10", "espresso"}, key: "id", value: 10.0},
		{name: "batch list", lists: map[string]string{"/api/batches": "[" + batchPortioned + "]"}, args: []string{"batch", "list"}, array: true, key: "id", value: 3.0, length: 1},
		{name: "batch open", reply: batchOpened, args: []string{"batch", "open", "3"}, key: "id", value: 4.0},
		{name: "batch portion", reply: batchPortioned, args: []string{"batch", "portion", "3", "--grams-in", "18", "--basket", "b", "--doses", "16"}, key: "id", value: 3.0},
		{name: "batch set", lists: map[string]string{"/api/batches": "[" + batchPortioned + "]"}, reply: batchPortioned, args: []string{"batch", "set", "3", "--basket", "b"}, key: "id", value: 3.0},
		{name: "batch correct", lists: map[string]string{"/api/batches": "[" + batchPortioned + "]"}, reply: batchPortioned, args: []string{"batch", "correct", "3", "--by=1"}, key: "id", value: 3.0},
		{name: "batch finish", reply: strings.TrimSuffix(batchFinished, "}") + `,"cleared":{"default":true,"next":false}}`, args: []string{"batch", "finish", "2"}, key: "id", value: 2.0},
		{name: "batch reopen", reply: batchOpened, args: []string{"batch", "reopen", "4"}, key: "id", value: 4.0},
		{name: "recipe list", lists: map[string]string{"/api/recipes": "[" + rec + "," + recipeTwo + "]"}, args: []string{"recipe", "list"}, array: true, key: "id", value: 1.0, length: 2},
		{name: "recipe bare", lists: map[string]string{"/api/recipes": "[" + rec + "]"}, args: []string{"recipe"}, array: true, key: "id", value: 1.0, length: 1},
		{name: "recipe show", lists: map[string]string{"/api/recipes/1": recipeOneShow}, args: []string{"recipe", "show", "1"}, key: "id", value: 1.0},
		{name: "recipe add", reply: strings.TrimSuffix(rec, "}") + `,"warnings":["w"]}`, args: []string{"recipe", "add", "--batch", "3", "--drink", "1", "--temp", "92", "--grind", "2.4", "--out", "45", "--profile", "1"}, key: "id", value: 1.0},
		{name: "recipe set", lists: map[string]string{"/api/recipes/1": recipeOneShow}, reply: versionJSON, args: []string{"recipe", "set", "1", "--profile", "2"}, key: "seq", value: 3.0},
		{name: "recipe describe", reply: rec, args: []string{"recipe", "describe", "1", "sweet"}, key: "id", value: 1.0},
		{name: "profile list", lists: map[string]string{"/api/profiles": `{"profiles":[` + profileTwo + `]}`}, args: []string{"profile", "list"}, array: true, key: "id", value: 2.0, length: 1},
		{name: "profile show", lists: map[string]string{"/api/profiles/2": profileTwoShow}, args: []string{"profile", "show", "2"}, key: "id", value: 2.0},
		{name: "profile set", lists: map[string]string{"/api/profiles/2": profileTwoShow}, reply: profileTwo, args: []string{"profile", "set", "2", "--name", "n"}, key: "id", value: 2.0},
		{name: "profile archive", reply: profileTwo, args: []string{"profile", "archive", "2"}, key: "id", value: 2.0},
		{name: "machine read", reply: `{"read":` + readBody + `,"changed":true}`, args: []string{"machine", "read"}, key: "changed", value: true},
		{name: "machine show", lists: map[string]string{"/api/machine": `{"read":` + readBody + `,"stale":true,"stale_label":"TEST C","last_refusal":null}`}, args: []string{"machine", "show"}, key: "stale", value: true},
		{name: "machine history", lists: map[string]string{"/api/machine/reads": `{"reads":[` + readBody + `]}`}, args: []string{"machine", "history"}, array: true, key: "id", value: 3.0, length: 1},
		{name: "maintenance last", lists: map[string]string{"/api/maintenance/last": maintLast}, args: []string{"maintenance", "last"}, array: true, key: "kind", value: "backflush-water", length: 6},
		{name: "maintenance bare", lists: map[string]string{"/api/maintenance/last": maintLast}, args: []string{"maintenance"}, array: true, key: "kind", value: "backflush-water", length: 6},
		{name: "maintenance list", lists: map[string]string{"/api/maintenance": "[" + maintDescale + "]"}, args: []string{"maintenance", "list"}, array: true, key: "id", value: 3.0, length: 1},
		{name: "maintenance add", reply: maintDescale, args: []string{"maintenance", "add", "descale"}, key: "id", value: 3.0},
		{name: "maintenance set", lists: map[string]string{"/api/maintenance/3": maintDescale}, reply: maintDescale, args: []string{"maintenance", "set", "3", "--note", "x"}, key: "id", value: 3.0},
		{name: "maintenance remove", reply: maintDescale, args: []string{"maintenance", "remove", "3"}, key: "id", value: 3.0},
		{name: "machine status", lists: map[string]string{"/api/status": statusJSON}, args: []string{"machine", "status"}, key: "power", value: "eco"},
	}
}

// oneJSONValue decodes s as exactly one JSON value.
func oneJSONValue(t *testing.T, s string) any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(s))
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("stdout is no JSON: %v\n%s", err, s)
	}
	if _, err := dec.Token(); err != io.EOF {
		t.Fatalf("stdout holds more than one JSON value:\n%s", s)
	}
	return v
}

func TestFormatJSON(t *testing.T) {
	for _, c := range formatCases() {
		srv := newInvServer(t, c.lists)
		srv.reply = c.reply
		args := append(append([]string{}, c.args...), "--format", "json")
		code, out, errs := execAt(t, srv, args...)
		if code != 0 || (errs != "" && c.name != "recipe add") {
			t.Errorf("%s: exit %d, stderr %q", c.name, code, errs)
			continue
		}
		v := oneJSONValue(t, out)
		var obj map[string]any
		if c.array {
			arr, ok := v.([]any)
			if !ok || len(arr) != c.length {
				t.Errorf("%s: want an array of %d, got %s", c.name, c.length, out)
				continue
			}
			obj, _ = arr[0].(map[string]any)
		} else {
			var ok bool
			if obj, ok = v.(map[string]any); !ok {
				t.Errorf("%s: want an object, got %s", c.name, out)
				continue
			}
		}
		if obj[c.key] != c.value {
			t.Errorf("%s: %s is %v, want %v\n%s", c.name, c.key, obj[c.key], c.value, out)
		}
		// --format text is the default, byte for byte.
		_, plain, _ := execAt(t, srv, c.args...)
		if _, text, _ := execAt(t, srv, append(append([]string{}, c.args...), "--format", "text")...); text != plain {
			t.Errorf("%s: --format text differs from the default", c.name)
		}
		// The same flag in its --name=value form.
		args = append(append([]string{}, c.args...), "--format=json")
		if code, out2, _ := execAt(t, srv, args...); code != 0 || out2 != out {
			t.Errorf("%s: --format=json: exit %d, stdout differs", c.name, code)
		}
	}
}

// An empty list is [], never null or the text "no ...".
func TestFormatJSONEmptyList(t *testing.T) {
	for _, args := range [][]string{
		{"roaster", "list"},
		{"coffee", "list"},
		{"drink", "list"},
		{"batch", "list"},
		{"maintenance", "list"},
		{"recipe", "list"},
		{"profile", "list"},
		{"machine", "history"},
		{"brew", "list"},
	} {
		srv := newInvServer(t, map[string]string{"/api/profiles": `{"profiles":[]}`, "/api/machine/reads": `{"reads":[]}`})
		code, out, _ := execAt(t, srv, append(args, "--format", "json")...)
		if code != 0 || strings.TrimSpace(out) != "[]" {
			t.Errorf("%v: exit %d, stdout %q, want []", args, code, out)
		}
	}
}

func TestFormatJSONBrews(t *testing.T) {
	srv := newInvServer(t, map[string]string{"/api/brews": brewList(t), "/api/brews/412": brewOne(t, 412)})
	srv.reply = brewOne(t, 412)
	for _, c := range []struct {
		args  []string
		array bool
	}{
		{[]string{"brew", "list"}, true},
		{[]string{"brew", "show", "412"}, false},
		{[]string{"brew", "move", "412", "--none"}, false},
		{[]string{"brew", "weigh", "412", "--in", "18", "--out", "44"}, false},
		{[]string{"brew", "drop-suggestion", "412"}, false},
	} {
		code, out, errs := execAt(t, srv, append(c.args, "--format", "json")...)
		if code != 0 || errs != "" {
			t.Errorf("%v: exit %d, stderr %q", c.args, code, errs)
			continue
		}
		v := oneJSONValue(t, out)
		if _, isArray := v.([]any); isArray != c.array {
			t.Errorf("%v: array is %t, want %t", c.args, isArray, c.array)
		}
	}
}

func TestFormatJSONApply(t *testing.T) {
	f, srv := newFake(t)
	dir := t.TempDir()
	code, out, errs := execApply(t, srv, nil, "settings", "apply", "--dry-run", "--format", "json", "--out", dir, "--set", "PID 1/Eco=79")
	if code != 0 {
		t.Fatalf("dry run: exit %d, %s", code, errs)
	}
	obj := oneJSONValue(t, out).(map[string]any)
	if obj["id"] != testID || obj["state"] != "planned" {
		t.Errorf("dry run: %s", out)
	}
	if !strings.Contains(errs, "pre-apply backup") {
		t.Errorf("the backup line belongs on stderr, got %q", errs)
	}
	// --json FILE stays the plan's input; --format json is the output.
	code, out, errs = execApplyIn(t, srv, nil, `{"PID 1/Eco":"79"}`, "settings", "apply", "--dry-run", "--format", "json", "--out", dir, "--json", "-")
	if code != 0 || oneJSONValue(t, out).(map[string]any)["id"] != testID {
		t.Errorf("--json - with --format json: exit %d, stdout %s, stderr %q", code, out, errs)
	}
	f.polls = []any{record("closed", "applied", "applied and verified", goodSteps...)}
	code, out, errs = execApply(t, srv, nil, "settings", "apply", "--status", "--format", "json")
	if code != 0 || errs != "" || oneJSONValue(t, out).(map[string]any)["result"] != "applied" {
		t.Errorf("status: exit %d, stdout %s, stderr %q", code, out, errs)
	}
	f.polls = nil
	code, out, _ = execApply(t, srv, nil, "settings", "apply", "--status", "--format", "json")
	if code != 0 || strings.TrimSpace(out) != "null" {
		t.Errorf("no apply: exit %d, stdout %q, want null", code, out)
	}
	// Only a plan (--dry-run) and --status print a record; the rest asks or
	// restores and is text.
	n := len(f.seen())
	for _, args := range [][]string{
		{"settings", "apply", "--set", "PID 1/Eco=79", "--format", "json"},
		{"settings", "apply", "--confirm", testID, "--format", "json"},
		{"settings", "apply", "--retry", testID, "--format", "json"},
		{"settings", "apply", "--rollback", testID, "--format", "json"},
		{"settings", "apply", "--close", "--format", "json"},
	} {
		code, out, errs := execApply(t, srv, nil, args...)
		if code != 2 || out != "" || !strings.Contains(errs, "--format json") {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", args, code, out, errs)
		}
	}
	if len(f.seen()) != n {
		t.Errorf("a refused form reached the daemon: %v", f.seen()[n:])
	}
}

func TestFormatUnknownIsUsageError(t *testing.T) {
	for _, c := range formatCases() {
		srv := newInvServer(t, c.lists)
		code, out, errs := execAt(t, srv, append(append([]string{}, c.args...), "--format", "xml")...)
		if code != 2 || out != "" || !strings.Contains(errs, "--format") || len(srv.seen()) != 0 {
			t.Errorf("%s: exit %d, stdout %q, stderr %q, requests %d", c.name, code, out, errs, len(srv.seen()))
		}
	}
	_, srv := newFake(t)
	if code, out, errs := execApply(t, srv, nil, "settings", "apply", "--status", "--format", "xml"); code != 2 || out != "" || !strings.Contains(errs, "--format") {
		t.Errorf("apply: exit %d, stdout %q, stderr %q", code, out, errs)
	}
}

// A failed command prints no partial document: stdout stays empty, the error
// goes to stderr as text and the exit code is 1.
func TestFormatJSONErrorsPrintNoDocument(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":"boom"}`)
	}))
	defer srv.Close()
	for _, c := range formatCases() {
		code, out, errs := exec(t, srv, append(append([]string{}, c.args...), "--format", "json")...)
		if code != 1 || out != "" || !strings.Contains(errs, "boom") {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", c.name, code, out, errs)
		}
	}
}
