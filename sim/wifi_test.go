package sim_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/thomasbach-dev/medewi/sim"
)

func TestWifiHandler(t *testing.T) {
	s := httptest.NewServer(sim.WifiHandler(-70, 20000))
	defer s.Close()
	get := func(method, path string) (*http.Response, []byte) {
		t.Helper()
		req, err := http.NewRequest(method, s.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp, b
	}

	resp, body := get(http.MethodGet, "/mqtt")
	if ct := resp.Header.Get("Content-Type"); resp.StatusCode != 200 || ct != "application/json" {
		t.Fatalf("status %d, content type %q", resp.StatusCode, ct)
	}
	var outer struct {
		Status string `json:"mqtt-status-value"`
	}
	if err := json.Unmarshal(body, &outer); err != nil {
		t.Fatal(err)
	}
	var inner map[string]int
	if err := json.Unmarshal([]byte(outer.Status), &inner); err != nil {
		t.Fatal(err)
	}
	if inner["rssi"] != -70 || inner["heap_free"] != 20000 {
		t.Errorf("status %v", inner)
	}
	if resp, _ := get(http.MethodPost, "/mqtt"); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST /mqtt: %d", resp.StatusCode)
	}
	if resp, _ := get(http.MethodGet, "/wifi/info"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("GET /wifi/info: %d", resp.StatusCode)
	}
}
