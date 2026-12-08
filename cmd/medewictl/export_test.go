package main

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const exportReply = `{"format":"medewi-export/1","coffees":[{"id":1,"name":"medium roast A","batches":[]}],"profiles":[]}`

const exportIndented = `{
  "format": "medewi-export/1",
  "coffees": [
    {
      "id": 1,
      "name": "medium roast A",
      "batches": []
    }
  ],
  "profiles": []
}
`

func exportServer(t *testing.T) *invServer {
	t.Helper()
	return newInvServer(t, map[string]string{"/api/export": exportReply})
}

func TestExportStdout(t *testing.T) {
	srv := exportServer(t)
	code, out, errs := execAt(t, srv, "export")
	if code != 0 || errs != "" || out != exportIndented {
		t.Errorf("exit %d, stderr %q, stdout:\n%s", code, errs, out)
	}
	var got, want any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal([]byte(exportReply), &want)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the indented document differs from the daemon's: %v", got)
	}
	if r := srv.seen(); len(r) != 1 || r[0].path != "/api/export" {
		t.Errorf("requests = %+v", r)
	}
}

func TestExportQuery(t *testing.T) {
	srv := exportServer(t)
	code, _, errs := execAt(t, srv, "export", "--batch", "3", "-s", "2026-12-01", "--until", "2026-12-02", "--curve")
	if code != 0 {
		t.Fatalf("exit %d, %s", code, errs)
	}
	r := srv.seen()
	u, err := url.Parse(r[len(r)-1].path)
	if err != nil {
		t.Fatal(err)
	}
	midnight := func(day int) string {
		return time.Date(2026, 12, day, 0, 0, 0, 0, time.Local).UTC().Format(time.RFC3339Nano)
	}
	want := url.Values{"batch": {"3"}, "curve": {"1"}, "since": {midnight(1)}, "until": {midnight(2)}}
	if u.Path != "/api/export" || !reflect.DeepEqual(u.Query(), want) {
		t.Errorf("requested %q, want the query %v", r[len(r)-1].path, want)
	}

	for flag, param := range map[string]string{"--coffee": "coffee", "--recipe": "recipe"} {
		if code, _, errs := execAt(t, srv, "export", flag, "7"); code != 0 {
			t.Fatalf("%s: exit %d, %s", flag, code, errs)
		}
		r := srv.seen()
		if got := r[len(r)-1].path; got != "/api/export?"+param+"=7" {
			t.Errorf("%s requested %q", flag, got)
		}
	}
}

func TestExportOutput(t *testing.T) {
	srv := exportServer(t)
	path := filepath.Join(t.TempDir(), "export.json")
	code, out, errs := execAt(t, srv, "export", "-o", path)
	if code != 0 || errs != "" || out != "wrote "+path+"\n" {
		t.Errorf("exit %d, stderr %q, stdout %q", code, errs, out)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != exportIndented {
		t.Errorf("file:\n%s", got)
	}

	code, out, errs = execAt(t, srv, "export", "--output", filepath.Join(t.TempDir(), "no such dir", "x.json"))
	if code != 1 || out != "" || !strings.HasPrefix(errs, "medewictl: ") {
		t.Errorf("unwritable file: exit %d, stdout %q, stderr %q", code, out, errs)
	}
}

func TestExportUsage(t *testing.T) {
	srv := exportServer(t)
	for _, args := range [][]string{
		{"--coffee", "1", "--batch", "2"},
		{"--batch", "1", "--recipe", "2"},
		{"--recipe", "0"},
		{"--coffee", "-3"},
		{"--since", "nonsense"},
		{"extra"},
		{"--output", ""},
	} {
		code, out, errs := execAt(t, srv, append([]string{"export"}, args...)...)
		if code != 2 || out != "" || errs == "" {
			t.Errorf("%v: exit %d, stdout %q, stderr %q; want a usage error", args, code, out, errs)
		}
	}
	if r := srv.seen(); len(r) != 0 {
		t.Errorf("a usage error sent requests: %+v", r)
	}
}

func TestExportRefused(t *testing.T) {
	srv := newInvServer(t, map[string]string{"/api/export": `{"error":"recipe: no such recipe"}`})
	srv.getCodes = map[string]int{"/api/export": 404}
	code, out, errs := execAt(t, srv, "export", "--recipe", "99")
	if code != 1 || out != "" || errs != "medewictl: recipe: no such recipe\n" {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out, errs)
	}
}
