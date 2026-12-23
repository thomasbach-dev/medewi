package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/sim"
)

func TestWifiAddr(t *testing.T) {
	for _, c := range []struct{ name, explicit, want string }{
		{"default", "", "m.example:80"},
		{"explicit", "h.example:8080", "h.example:8080"},
		{"no port", "h.example", ""},
		{"telnet port", "h.example:23", ""},
		{"telnet by name", "h.example:telnet", ""},
		{"bootloader port", "h.example:2323", ""},
		{"the machine's port", "m.example:2000", ""},
		{"the bootloader's port", "M.example:2400", ""},
	} {
		got, err := wifiAddr("m.example:2000", "m.example:2400", c.explicit)
		switch {
		case c.want == "" && (err == nil || !strings.Contains(err.Error(), "--wifi-addr")):
			t.Errorf("%s: %q, %v; want a refusal that names --wifi-addr", c.name, got, err)
		case c.want != "" && (err != nil || got != c.want):
			t.Errorf("%s: %q, %v; want %q", c.name, got, err, c.want)
		}
	}
	// A machine reached on port 80 leaves no default.
	if got, err := wifiAddr("m.example:80", "m.example:2323", ""); err == nil {
		t.Errorf("machine on port 80: %q", got)
	}
}

func TestWifiFlagErrors(t *testing.T) {
	clearEnv(t)
	xml := filepath.Join("..", "..", "testdata", "spec", "synthetic.xml")
	// --insecure-http is left out: a run that gets past the checks exits
	// with the TLS refusal, which names no Wifi flag.
	for _, c := range []struct {
		env, value string
		args       []string
		want       string
	}{
		{args: []string{"--wifi-every", "-1s"}, want: "--wifi-every"},
		{args: []string{"--wifi-every", "5s"}, want: "--wifi-every"},
		{args: []string{"--wifi-every", "x"}, want: "wifi-every"},
		{args: []string{"--wifi-every", "5m", "--wifi-addr", "m.example:2323"}, want: "--wifi-addr"},
		{env: "MEDEWID_WIFI_EVERY", value: "x", want: "MEDEWID_WIFI_EVERY"},
		{env: "MEDEWID_WIFI_ADDR", value: "m.example:23", args: []string{"--wifi-every", "5m"}, want: "--wifi-addr"},
	} {
		t.Run(c.want+" "+c.value+strings.Join(c.args, " "), func(t *testing.T) {
			args := baseArgs(t, "m.example:2000", xml)
			if c.env != "" {
				t.Setenv(c.env, c.value)
				args = args[:len(args)-2] // the variable, not the flag, sets it
			}
			code, stderr := runExit(t, append(args, c.args...)...)
			if code != 2 || !strings.Contains(stderr, c.want) || strings.Contains(stderr, "without TLS") {
				t.Errorf("exit %d, stderr %s", code, stderr)
			}
		})
	}
}

func TestWifiMetrics(t *testing.T) {
	clearEnv(t)
	chip := httptest.NewServer(sim.WifiHandler(-70, 20000))
	t.Cleanup(chip.Close)
	machine, xml := startSim(t)
	r := start(t, append(baseArgs(t, machine, xml), "--insecure-http",
		"--wifi-every", "5m", "--wifi-addr", chip.Listener.Addr().String())...)
	waitMetric(t, r, "medewi_wifi_rssi_dbm -70\n")
}

// waitMetric waits until /metrics holds want.
func waitMetric(t *testing.T, r *running, want string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !strings.Contains(metricsText(t, r), want) {
		if time.Now().After(deadline) {
			t.Fatalf("no %q in the metrics", want)
		}
		time.Sleep(20 * time.Millisecond)
	}
	http.DefaultClient.CloseIdleConnections()
}

func TestHelpShowsWifiDefault(t *testing.T) {
	clearEnv(t)
	code, se := runExit(t, "--help")
	if code != 0 || !strings.Contains(se, "--wifi-addr") || !strings.Contains(se, "(default 5min)") {
		t.Errorf("exit %d; help:\n%s", code, se)
	}
}
