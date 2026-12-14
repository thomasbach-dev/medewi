package main

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

const settingsReply = `{"settings":[{"path":"PID 1/Ramp&Soak/Warm-Up/1/Target","value":"110.0°"},` +
	`{"path":"Eco/Eco","value":"45"},{"path":"Warm-Up/1/Time","value":"2.5s"}],` +
	`"notes":["Warm-Up/2/PumpPwr: raw 200 at 0x06C9 is no value the menu sets; left out"]}`

const settingsFile = "{\n" +
	"  \"PID 1/Ramp&Soak/Warm-Up/1/Target\": \"110.0°\",\n" +
	"  \"Eco/Eco\": \"45\",\n" +
	"  \"Warm-Up/1/Time\": \"2.5s\"\n" +
	"}\n"

func TestSettings(t *testing.T) {
	srv := newInvServer(t, map[string]string{"/api/settings": settingsReply})
	code, out, errs := execAt(t, srv, "settings")
	if code != 0 || out != settingsFile {
		t.Fatalf("exit %d, stdout\n%s\nwant\n%s\nstderr %s", code, out, settingsFile, errs)
	}
	if errs != "medewictl: Warm-Up/2/PumpPwr: raw 200 at 0x06C9 is no value the menu sets; left out\n" {
		t.Errorf("stderr %q", errs)
	}
	if r := srv.seen()[0]; r.method != "GET" || r.path != "/api/settings" {
		t.Errorf("sent %+v", r)
	}

	code, _, _ = execAt(t, srv, "settings", "--path", "PID 1/")
	if r := srv.seen()[1]; code != 0 || r.path != "/api/settings?path="+url.QueryEscape("PID 1/") {
		t.Errorf("--path: exit %d, sent %+v", code, r)
	}
}

// What settings prints is what apply --json takes: the same object.
func TestSettingsIntoApply(t *testing.T) {
	f, srv := newFake(t)
	code, _, stderr := execApplyIn(t, srv, nil, settingsFile, "apply", "--dry-run", "--json", "-")
	if code != 0 {
		t.Fatalf("exit %d, stderr %s", code, stderr)
	}
	var got, want map[string]string
	_ = json.Unmarshal(f.planBody, &got)
	var reply struct {
		Settings []struct{ Path, Value string }
	}
	_ = json.Unmarshal([]byte(settingsReply), &reply)
	want = map[string]string{}
	for _, s := range reply.Settings {
		want[s.Path] = s.Value
	}
	if len(got) != len(want) {
		t.Fatalf("plan body %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %q, want %q", k, got[k], v)
		}
	}
}

func TestSettingsRefused(t *testing.T) {
	srv := newInvServer(t, map[string]string{"/api/settings": `{"ok":false,"error":"daemon: the machine is released"}`})
	srv.getCodes = map[string]int{"/api/settings": 409}
	code, out, errs := execAt(t, srv, "settings")
	if code != 1 || out != "" || !strings.Contains(errs, "released") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out, errs)
	}
	for _, args := range [][]string{{"--format", "json"}, {"extra"}} {
		if code, out, _ := execAt(t, srv, append([]string{"settings"}, args...)...); code != 2 || out != "" {
			t.Errorf("%v: exit %d, stdout %q", args, code, out)
		}
	}
}

func TestHelpNamesSettings(t *testing.T) {
	var b strings.Builder
	usage(&b)
	for _, want := range []string{"settings [--path PREFIX]", "medewictl settings > settings.json", "apply --json settings.json"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("the help lacks %q", want)
		}
	}
	for _, l := range strings.Split(b.String(), "\n") {
		if (strings.Contains(l, "settings ") || strings.Contains(l, "settings.json")) && !strings.Contains(l, "#") && len([]rune(l)) > 80 {
			t.Errorf("help line of %d columns: %q", len([]rune(l)), l)
		}
	}
}

func TestApplyHelpNamesSettings(t *testing.T) {
	srv := newInvServer(t, nil)
	_, _, errs := execAt(t, srv, "apply", "--help")
	if !strings.Contains(errs, "medewictl settings writes one") {
		t.Errorf("apply --help: %s", errs)
	}
}
