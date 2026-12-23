package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestWifiListener(t *testing.T) {
	r := start(t, "--addr", "127.0.0.1:0", "--tripwire", "", "--wifi", "127.0.0.1:0")
	// run prints the Wifi line before it reports ready.
	_, rest, ok := strings.Cut(r.stdout.String(), "levasim: wifi on ")
	if !ok {
		t.Fatalf("stdout %q", r.stdout.String())
	}
	addr, _, _ := strings.Cut(rest, "\n")
	resp, err := http.Get("http://" + addr + "/mqtt")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != 200 || !strings.Contains(string(body), "rssi") {
		t.Fatalf("status %d, body %s, %v", resp.StatusCode, body, err)
	}
	http.DefaultClient.CloseIdleConnections()
	if code := r.shutdown(); code != 0 {
		t.Fatalf("exit %d, stderr %s", code, r.stderr.String())
	}
}
