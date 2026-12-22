package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	profileTwo = `{"id":2,"name":"soak, 2 s shorter","label":"TEST B","origin":"slot","created_at":"2026-12-07T09:00:00Z",` +
		`"archived_at":null,"made_from_id":1,"fields":{"pi":[{"time_s":0,"bar":1.5},{"time_s":6,"bar":1.5}],` +
		`"shot":[{"time_s":null,"bar":1.5}],"pi_repeat":2,"pi_wait_s":3,"resize_pi_bar":0,"resize_s_bar":2,` +
		`"end":"stop","track_flow_ml_s":0,"track_s":0,"cue_s":4,"pid1_c":93,"pid2_c":null}}`
	profileTwoTail = `,"lineage":[{"id":2,"name":"soak, 2 s shorter","label":"TEST B"},` +
		`{"id":1,"name":"TEST B","label":"TEST B"},{"id":4,"name":"TEST A","label":"TEST A"}],"in_slots":[2]}`
)

// profileTwoShow is profileTwo with the lineage and slots the show route adds.
var profileTwoShow = strings.TrimSuffix(profileTwo, "}") + profileTwoTail

func TestProfileList(t *testing.T) {
	archived := strings.Replace(profileTwo, `"archived_at":null`, `"archived_at":"2026-12-07T20:00:00Z"`, 1)
	srv := newInvServer(t, map[string]string{"/api/profiles": `{"profiles":[` + profileTwo + `,` + archived + `]}`})
	code, out, errs := execAt(t, srv, "profile", "list", "--all")
	if code != 0 {
		t.Fatalf("exit %d, %s", code, errs)
	}
	if got := srv.seen()[0].path; got != "/api/profiles?all=1" {
		t.Errorf("requested %q", got)
	}
	line := "#2  soak, 2 s shorter  (label TEST B)  made from #1   " + local(t, "2026-12-07T09:00:00Z")[:10]
	want := line + "\n" + line + "  archived " + local(t, "2026-12-07T20:00:00Z")[:10] + "\n"
	if out != want {
		t.Errorf("stdout %q, want %q", out, want)
	}
	execAt(t, srv, "profile", "list")
	if got := srv.seen()[1].path; got != "/api/profiles" {
		t.Errorf("requested %q", got)
	}
	root := strings.Replace(profileTwo, `"made_from_id":1`, `"made_from_id":null`, 1)
	srv = newInvServer(t, map[string]string{"/api/profiles": `{"profiles":[` + root + `]}`})
	_, out, _ = execAt(t, srv, "profile")
	if want := "#2  soak, 2 s shorter  (label TEST B)   " + local(t, "2026-12-07T09:00:00Z")[:10] + "\n"; out != want {
		t.Errorf("no parent: %q, want %q", out, want)
	}
	srv = newInvServer(t, map[string]string{"/api/profiles": `{"profiles":[]}`})
	if _, out, _ := execAt(t, srv, "profile", "list"); out != "no profiles; run \"medewictl machine read\" to read them from the machine, or \"medewictl profile import FILE\"\n" {
		t.Errorf("empty: %q", out)
	}
	noLabel := strings.Replace(profileTwo, `"label":"TEST B"`, `"label":""`, 1)
	srv = newInvServer(t, map[string]string{"/api/profiles": `{"profiles":[` + noLabel + `]}`})
	if _, out, _ := execAt(t, srv, "profile", "list"); !strings.Contains(out, "  soak, 2 s shorter  (no label)  made from #1") {
		t.Errorf("no label: %q", out)
	}
}

func TestProfileShow(t *testing.T) {
	srv := newInvServer(t, map[string]string{"/api/profiles/2": profileTwoShow})
	code, out, errs := execAt(t, srv, "profile", "show", "2")
	if code != 0 {
		t.Fatalf("exit %d, %s", code, errs)
	}
	want := "#2  soak, 2 s shorter  (label TEST B)  made from #1   " + local(t, "2026-12-07T09:00:00Z")[:10] + "\n" +
		"    PI: 0.0 s 1.5 bar, 6.0 s 1.5 bar\n" +
		"    shot: - s 1.5 bar\n" +
		"    PI repeat: 2   wait: 3 s\n" +
		"    end: stop\n" +
		"    resize shot: 2 bar\n" +
		"    cue: 4 s\n" +
		"    PID 1: 93.0 °C\n" +
		"    made from #1 \"TEST B\" ← #4 \"TEST A\"\n" +
		"    in slots: 2\n"
	if out != want {
		t.Errorf("stdout %q, want %q", out, want)
	}

	bare := `{"id":5,"name":"N","label":"","origin":"slot","created_at":"2026-12-07T09:00:00Z","archived_at":"2026-12-07T20:00:00Z",` +
		`"made_from_id":null,"fields":{"pi":[],"shot":[],"pi_repeat":0,"pi_wait_s":0,"resize_pi_bar":0,"resize_s_bar":0,` +
		`"end":"sustain","track_flow_ml_s":2,"track_s":3,"cue_s":0,"pid1_c":null,"pid2_c":88},` +
		`"lineage":[{"id":5,"name":"N","label":""}],"in_slots":[]}`
	srv = newInvServer(t, map[string]string{"/api/profiles/5": bare})
	_, out, _ = execAt(t, srv, "profile", "show", "5")
	want = "#5  N  (no label)   " + local(t, "2026-12-07T09:00:00Z")[:10] + "\n" +
		"    PI: -\n    shot: -\n    PI repeat: 0   wait: 0 s\n    end: sustain\n" +
		"    track flow: 2 ml/s\n    track: 3 s\n    PID 2: 88.0 °C\n" +
		"    in slots: none\n    archived " + local(t, "2026-12-07T20:00:00Z")[:10] + "\n"
	if out != want {
		t.Errorf("bare: stdout %q, want %q", out, want)
	}
}

func TestProfileSet(t *testing.T) {
	srv := newInvServer(t, map[string]string{"/api/profiles/2": profileTwoShow})
	srv.reply = profileTwoShow
	code, _, errs := execAt(t, srv, "profile", "set", "2")
	if code != 2 || !strings.Contains(errs, "profile set") || len(srv.seen()) != 0 {
		t.Errorf("no flag: exit %d, stderr %q, requests %d", code, errs, len(srv.seen()))
	}

	if code, _, errs = execAt(t, srv, "profile", "set", "2", "--name", "new name"); code != 0 {
		t.Fatalf("exit %d, %s", code, errs)
	}
	reqs := srv.seen()
	if len(reqs) != 2 || reqs[0].method != "GET" || reqs[1].method != "PUT" || reqs[1].path != "/api/profiles/2" ||
		strings.TrimSpace(reqs[1].body) != `{"name":"new name","made_from_id":1}` {
		t.Errorf("requests %+v", reqs)
	}

	execAt(t, srv, "profile", "set", "2", "--made-from", "none")
	if r, _ := srv.lastWrite(t); strings.TrimSpace(r.body) != `{"name":"soak, 2 s shorter","made_from_id":null}` {
		t.Errorf("none: %s", r.body)
	}
	execAt(t, srv, "profile", "set", "2", "--made-from", "3")
	if r, _ := srv.lastWrite(t); strings.TrimSpace(r.body) != `{"name":"soak, 2 s shorter","made_from_id":3}` {
		t.Errorf("3: %s", r.body)
	}
	n := len(srv.seen())
	if code, _, _ := execAt(t, srv, "profile", "set", "2", "--made-from", "x"); code != 2 || len(srv.seen()) != n {
		t.Errorf("bad --made-from: exit %d", code)
	}
}

func TestProfileArchive(t *testing.T) {
	srv := newInvServer(t, nil)
	srv.reply = profileTwoShow
	for _, a := range []string{"archive", "unarchive"} {
		code, out, errs := execAt(t, srv, "profile", a, "2")
		if code != 0 || !strings.HasPrefix(out, "#2  soak") {
			t.Fatalf("%s: exit %d, stdout %q, stderr %q", a, code, out, errs)
		}
		if r := srv.seen(); r[len(r)-1].method != "POST" || r[len(r)-1].path != "/api/profiles/2/"+a {
			t.Errorf("%s sent %+v", a, r[len(r)-1])
		}
	}
	srv.code = 409
	srv.reply = `{"error":"in slot 2 of the last machine read"}`
	code, _, errs := execAt(t, srv, "profile", "archive", "2")
	if code != 1 || errs != "medewictl: in slot 2 of the last machine read\n" {
		t.Errorf("409: exit %d, stderr %q", code, errs)
	}
}

// profileImported is the daemon's answer to an import.
var profileImported = strings.TrimSuffix(profileTwoShow, "}") + `,"created":true}`

func writeTemp(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "profile.json")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestProfileImport: the file is either a profile's fields or what
// profile show --format json prints; --label and --name win over the
// file's.
func TestProfileImport(t *testing.T) {
	fields := `{"shot":[{"time_s":1,"bar":9}],"end":"stop"}`
	for _, c := range []struct {
		name, file string
		args       []string
		want       string
	}{
		{"bare fields", fields, nil, `{"fields":` + fields + `,"label":""}`},
		{"bare fields, flags", fields, []string{"--label", "LEVER", "--name", "Lever 9"}, `{"fields":` + fields + `,"label":"LEVER","name":"Lever 9"}`},
		{"show output", profileTwoShow, nil, `{"fields":` + profileTwoFields(t) + `,"label":"TEST B","name":"soak, 2 s shorter"}`},
		{"show output, flags", profileTwoShow, []string{"--name", "N"}, `{"fields":` + profileTwoFields(t) + `,"label":"TEST B","name":"N"}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := newInvServer(t, nil)
			srv.reply = profileImported
			code, out, errs := execAt(t, srv, append([]string{"profile", "import", writeTemp(t, c.file)}, c.args...)...)
			if code != 0 {
				t.Fatalf("exit %d, %s", code, errs)
			}
			r := srv.seen()
			if len(r) != 1 || r[0].method != "POST" || r[0].path != "/api/profiles" || strings.TrimSpace(r[0].body) != c.want {
				t.Errorf("requests %+v\nwant body %s", r, c.want)
			}
			if !strings.HasPrefix(out, "imported: #2  soak, 2 s shorter") {
				t.Errorf("stdout %q", out)
			}
		})
	}
}

// profileTwoFields is the fields object of profileTwo, as sent on.
func profileTwoFields(t *testing.T) string {
	t.Helper()
	var p struct {
		Fields json.RawMessage `json:"fields"`
	}
	if err := json.Unmarshal([]byte(profileTwo), &p); err != nil {
		t.Fatal(err)
	}
	return string(p.Fields)
}

func TestProfileImportKnown(t *testing.T) {
	srv := newInvServer(t, nil)
	srv.reply = strings.TrimSuffix(profileTwoShow, "}") + `,"created":false}`
	code, out, _ := execAt(t, srv, "profile", "import", writeTemp(t, `{"shot":[{"time_s":1,"bar":9}],"end":"stop"}`))
	if code != 0 || !strings.HasPrefix(out, "already in the library: #2  soak, 2 s shorter") {
		t.Errorf("exit %d, stdout %q", code, out)
	}
}

func TestProfileImportStdin(t *testing.T) {
	srv := newInvServer(t, nil)
	srv.reply = profileImported
	clearEnv(t)
	var out, errb bytes.Buffer
	e := env{stdout: &out, stderr: &errb, stdin: strings.NewReader(`{"shot":[{"time_s":1,"bar":9}],"end":"stop"}`), now: time.Now}
	if code := runEnv(append(tlsArgs(t, srv.Server), "profile", "import", "-"), e); code != 0 {
		t.Fatalf("exit %d, %s", code, errb.String())
	}
	if r := srv.seen(); len(r) != 1 || !strings.Contains(r[0].body, `"fields":{"shot"`) {
		t.Errorf("requests %+v", r)
	}
}

func TestProfileImportBadFile(t *testing.T) {
	srv := newInvServer(t, nil)
	for _, c := range []struct {
		file string
		code int
		want string
	}{
		{"", 1, "no such file"},
		{"[1]", 2, "want one JSON object"},
		{"{", 2, "want one JSON object"},
		{`{"fields":3}`, 2, `"fields": want a JSON object`},
	} {
		path := filepath.Join(t.TempDir(), "missing.json")
		if c.file != "" {
			path = writeTemp(t, c.file)
		}
		code, _, errs := execAt(t, srv, "profile", "import", path)
		if code != c.code || !strings.Contains(errs, c.want) {
			t.Errorf("%q: exit %d, stderr %q", c.file, code, errs)
		}
	}
	if n := len(srv.seen()); n != 0 {
		t.Errorf("%d requests, want none", n)
	}
}

// TestProfileImportChecksFirst: bad fields, a bad label and unknown keys
// in a show-shaped file are usage errors, found before any request.
func TestProfileImportChecksFirst(t *testing.T) {
	srv := newInvServer(t, nil)
	ok := `{"shot":[{"time_s":1,"bar":9}],"end":"stop"}`
	for _, c := range []struct {
		file string
		args []string
		want string
	}{
		{`{"shot":[{"time_s":1,"bar":9}],"end":"halt"}`, nil, `end: "halt"`},
		{`{"shot":[{"time_s":1,"bar":9}],"end":"stop","pi_wait_s":0.25}`, nil, "pi_wait_s: 0.25"},
		{ok, []string{"--label", "1234567890"}, "label"},
		{`{"fields":` + ok + `,"lable":"X"}`, nil, `unknown key "lable"`},
	} {
		code, _, errs := execAt(t, srv, append([]string{"profile", "import", writeTemp(t, c.file)}, c.args...)...)
		if code != 2 || !strings.Contains(errs, c.want) {
			t.Errorf("%s %q: exit %d, stderr %q", c.file, c.args, code, errs)
		}
	}
	if n := len(srv.seen()); n != 0 {
		t.Errorf("%d requests, want none", n)
	}
}

// TestProfileImportEmptyName: an empty or null name means no name: the
// daemon names it after the label.
func TestProfileImportEmptyName(t *testing.T) {
	fields := `{"shot":[{"time_s":1,"bar":9}],"end":"stop"}`
	for _, c := range []struct {
		file string
		args []string
	}{
		{`{"fields":` + fields + `,"label":"L","name":null}`, nil},
		{`{"fields":` + fields + `,"label":"L","name":"  "}`, nil},
		{fields, []string{"--label", "L", "--name", ""}},
	} {
		srv := newInvServer(t, nil)
		srv.reply = profileImported
		if code, _, errs := execAt(t, srv, append([]string{"profile", "import", writeTemp(t, c.file)}, c.args...)...); code != 0 {
			t.Fatalf("%s: exit %d, %s", c.file, code, errs)
		}
		if b := srv.seen()[0].body; strings.Contains(b, `"name"`) {
			t.Errorf("%s %q: body %s sends a name", c.file, c.args, b)
		}
	}
}

// TestProfileImportHints: a profile found again says what the library
// kept that differs from the file, and that an archived one needs an
// unarchive; a name equal after trimming gives no hint.
func TestProfileImportHints(t *testing.T) {
	fields := `{"shot":[{"time_s":1,"bar":9}],"end":"stop"}`
	known := strings.TrimSuffix(profileTwoShow, "}") + `,"created":false}`
	archived := strings.Replace(known, `"archived_at":null`, `"archived_at":"2026-12-07T20:00:00Z"`, 1)
	for _, c := range []struct {
		reply string
		args  []string
		want  []string
		not   []string
	}{
		{known, []string{"--name", " soak, 2 s shorter "}, nil, []string{"rename", "label"}},
		{known, []string{"--name", "other", "--label", "OTHER"}, []string{"profile set 2 --name", `keeps the label "TEST B"`}, []string{"unarchive"}},
		{archived, nil, []string{"medewictl profile unarchive 2"}, nil},
	} {
		srv := newInvServer(t, nil)
		srv.reply = c.reply
		code, _, errs := execAt(t, srv, append([]string{"profile", "import", writeTemp(t, fields)}, c.args...)...)
		if code != 0 {
			t.Fatalf("exit %d, %s", code, errs)
		}
		for _, w := range c.want {
			if !strings.Contains(errs, w) {
				t.Errorf("%q: stderr %q lacks %q", c.args, errs, w)
			}
		}
		for _, w := range c.not {
			if strings.Contains(errs, w) {
				t.Errorf("%q: stderr %q has %q", c.args, errs, w)
			}
		}
	}
}
