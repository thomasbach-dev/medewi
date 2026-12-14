package daemon

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"
)

type settingsWire struct {
	Settings []struct {
		Path  string `json:"path"`
		Value string `json:"value"`
	} `json:"settings"`
	Notes []string `json:"notes"`
}

func TestAPISettings(t *testing.T) {
	t.Parallel()
	_, h, _ := applyAPI(t)
	rec := apiDo(t, h, "GET", "/api/settings", "")
	if rec.Code != 200 {
		t.Fatalf("code %d, body %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"notes":[]`) {
		t.Errorf("notes not an empty list: %s", rec.Body)
	}
	got := decode[settingsWire](t, rec)
	var paths []string
	body := map[string]string{}
	for _, s := range got.Settings {
		paths = append(paths, s.Path)
		body[s.Path] = s.Value
	}
	if strings.Join(paths, " ") != "Alpha/Level Alpha/Gain Alpha/Mode Alpha/Temp" {
		t.Errorf("paths %q", paths)
	}
	// The settings, sent back as a plan, change nothing.
	b, _ := json.Marshal(body)
	p := apiPlan(t, h, string(b))
	if len(p.Changes) != 4 {
		t.Errorf("changes %+v", p.Changes)
	}
	for _, c := range p.Changes {
		if !c.AlreadySet {
			t.Errorf("%+v is a change", c)
		}
	}

	rec = apiDo(t, h, "GET", "/api/settings?path="+url.QueryEscape("Alpha/G"), "")
	if got := decode[settingsWire](t, rec); rec.Code != 200 || len(got.Settings) != 1 || got.Settings[0].Path != "Alpha/Gain" {
		t.Errorf("?path=Alpha/G: code %d, %+v", rec.Code, got)
	}
}

func TestAPISettingsRefused(t *testing.T) {
	t.Parallel()
	e, h, _ := applyAPI(t)
	if _, err := e.d.Release(reqCtx(t), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if rec := apiDo(t, h, "GET", "/api/settings", ""); rec.Code != 409 || !strings.Contains(rec.Body.String(), "released") {
		t.Errorf("released: code %d, body %s", rec.Code, rec.Body)
	}
}
