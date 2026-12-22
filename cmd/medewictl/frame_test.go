package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Every command reports a refusal of the daemon the same way: its error
// text after "medewictl: ", exit 1. power adds the state the machine is
// in, which the daemon sends after a failed verify.
func TestServerErrorOneWording(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		body := `{"ok":false,"error":"busy"}`
		if r.URL.Path == "/api/power" {
			body = `{"ok":false,"state":"active","error":"busy"}`
		}
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"status"}, "medewictl: busy\n"},
		{[]string{"machine", "power", "eco"}, "medewictl: busy, state: active\n"},
		{[]string{"machine", "mark", "x"}, "medewictl: busy\n"},
		{[]string{"brew", "note", "3", "x"}, "medewictl: busy\n"},
		{[]string{"machine", "release"}, "medewictl: busy\n"},
		{[]string{"machine", "reclaim"}, "medewictl: busy\n"},
		{[]string{"settings", "backup", "--out", t.TempDir()}, "medewictl: mcu: busy\n"},
	} {
		code, stdout, stderr := exec(t, srv, tc.args...)
		if code != 1 || stdout != "" || stderr != tc.want {
			t.Errorf("%q: exit %d, out %q, err %q; want 1, err %q", tc.args, code, stdout, stderr, tc.want)
		}
	}
}

// A wrong number of arguments prints the command's own usage line and
// flags, as the record commands do.
func TestArgCountShowsCommandUsage(t *testing.T) {
	for _, tc := range []struct {
		args []string
		line string
	}{
		{[]string{"status", "x"}, "usage: medewictl status [--format json]\n"},
		{[]string{"machine", "reclaim", "now"}, "usage: medewictl machine reclaim\n"},
		{[]string{"machine", "release", "x"}, "usage: medewictl machine release [--until TIME]\n"},
		{[]string{"settings", "backup", "--out", "d", "x"}, "usage: medewictl settings backup [--out DIR|-] [--note TEXT] [--only mcu|mcm]\n"},
	} {
		var out, errb bytes.Buffer
		code, stderr := run(tc.args, &out, &errb), errb.String()
		if code != 2 || !strings.Contains(stderr, tc.line) || !strings.Contains(stderr, "--url") {
			t.Errorf("%q: exit %d, stderr %q; want 2 and %q with the flags", tc.args, code, stderr, tc.line)
		}
	}
}
