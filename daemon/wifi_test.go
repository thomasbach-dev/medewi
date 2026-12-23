package daemon

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/thomasbach-dev/medewi/sim"
)

// chip is the Wifi chip's web interface in a test: it records each request
// and answers with the handler set last.
type chip struct {
	srv *httptest.Server

	mu       sync.Mutex
	handler  http.Handler
	requests []string
}

func newChip(t *testing.T) *chip {
	t.Helper()
	c := &chip{handler: sim.WifiHandler(-70, 20000)}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		c.requests = append(c.requests, r.Method+" "+r.URL.Path)
		h := c.handler
		c.mu.Unlock()
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *chip) serve(h http.Handler) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.handler = h
}

func (c *chip) seen() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.requests...)
}

func (c *chip) addr() string { return c.srv.Listener.Addr().String() }

func reply(status int, body string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	})
}

// hang answers nothing until release is closed or the client gives up;
// entered gets one value per request.
func hang(entered chan<- struct{}, release <-chan struct{}, then http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		select {
		case <-release:
			then.ServeHTTP(w, r)
		case <-r.Context().Done():
		}
	})
}

// poller runs a daemon's Wifi loop alone, ticked by hand.
type poller struct {
	t      *testing.T
	d      *Daemon
	reg    *prometheus.Registry
	ticks  chan time.Time
	polled chan struct{}
}

func startPoller(t *testing.T, addr string, tune ...func(*tuning)) *poller {
	t.Helper()
	p := &poller{t: t, reg: prometheus.NewRegistry(), ticks: make(chan time.Time), polled: make(chan struct{}, 16)}
	cfg := daemonConfig("127.0.0.1:1", openStore(t))
	cfg.Registry = p.reg
	cfg.WifiAddr, cfg.WifiEvery = addr, 5*time.Minute
	p.d = New(cfg)
	p.d.tn.wifiTicks = func(time.Duration) (<-chan time.Time, func()) { return p.ticks, func() {} }
	p.d.tn.wifiPolled = func() { p.polled <- struct{}{} }
	for _, f := range tune {
		f(&p.d.tn)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.d.wifiLoop(ctx)
	}()
	t.Cleanup(func() { cancel(); <-done })
	return p
}

// wait waits for the end of one poll, or skipped one.
func (p *poller) wait() {
	p.t.Helper()
	select {
	case <-p.polled:
	case <-time.After(waitLong):
		p.t.Fatal("no poll")
	}
}

func (p *poller) tick() {
	p.t.Helper()
	p.ticks <- time.Time{}
	p.wait()
}

// series counts the series of the two gauges.
func (p *poller) series() int {
	p.t.Helper()
	n, err := testutil.GatherAndCount(p.reg, "medewi_wifi_rssi_dbm", "medewi_wifi_heap_free_bytes")
	if err != nil {
		p.t.Fatal(err)
	}
	return n
}

func (p *poller) errors() float64 { return val(p.t, p.reg, "medewi_wifi_poll_errors_total") }

func (p *poller) wantValues() {
	p.t.Helper()
	if got := val(p.t, p.reg, "medewi_wifi_rssi_dbm"); got != -70 {
		p.t.Errorf("rssi %v", got)
	}
	if got := val(p.t, p.reg, "medewi_wifi_heap_free_bytes"); got != 20000 {
		p.t.Errorf("heap %v", got)
	}
}

func TestWifiPollExports(t *testing.T) {
	t.Parallel()
	c := newChip(t)
	p := startPoller(t, c.addr())
	p.wait()
	p.wantValues()
	if got := p.errors(); got != 0 {
		t.Errorf("errors %v", got)
	}
	if got := strings.Join(c.seen(), ","); got != "GET /mqtt" {
		t.Errorf("requests %q", got)
	}
}

func TestWifiFailedPoll(t *testing.T) {
	t.Parallel()
	status := func(s string) string { return `{"mqtt-status-value":` + s + `}` }
	cases := map[string]http.Handler{
		"status 500":      reply(500, "boom"),
		"not JSON":        reply(200, "nope"),
		"no heap":         reply(200, status(`"{\"rssi\":-70}"`)),
		"no rssi":         reply(200, status(`"{\"heap_free\":1}"`)),
		"no status":       reply(200, `{}`),
		"not connected":   sim.WifiHandler(31, 20000),
		"negative heap":   sim.WifiHandler(-70, -1),
		"too large":       reply(200, strings.Repeat(" ", 64<<10)+status(`"{\"rssi\":-70,\"heap_free\":1}"`)),
		"redirect":        http.RedirectHandler("/console/reset", http.StatusFound),
		"nothing listens": nil,
	}
	for name, h := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newChip(t)
			if h == nil {
				c.srv.Close()
			} else {
				c.serve(h)
			}
			p := startPoller(t, c.addr())
			p.wait()
			if n := p.series(); n != 0 {
				t.Errorf("%d gauge series", n)
			}
			if got := p.errors(); got != 1 {
				t.Errorf("errors %v", got)
			}
			for _, r := range c.seen() {
				if r != "GET /mqtt" {
					t.Errorf("request %q", r)
				}
			}
		})
	}
}

// Not parallel: it captures the default logger.
func TestWifiRecovers(t *testing.T) {
	logs := captureLogs(t)
	c := newChip(t)
	p := startPoller(t, c.addr())
	p.wait()
	p.wantValues()
	c.serve(reply(200, "SECRET-MARKER"))
	for range 3 {
		p.tick()
		if n := p.series(); n != 0 {
			t.Errorf("%d gauge series after a failed poll", n)
		}
	}
	c.serve(sim.WifiHandler(-70, 20000))
	p.tick()
	p.wantValues()
	out := logs.String()
	if n := strings.Count(out, "level=WARN"); n != 1 {
		t.Errorf("%d warnings:\n%s", n, out)
	}
	if n := strings.Count(out, "Wifi signal is read again"); n != 1 {
		t.Errorf("%d recovery lines:\n%s", n, out)
	}
	if strings.Contains(out, "SECRET") {
		t.Errorf("reply body in the log:\n%s", out)
	}
}

func TestWifiHangingServer(t *testing.T) {
	t.Parallel()
	c := newChip(t)
	c.serve(hang(make(chan struct{}, 1), nil, nil))
	p := startPoller(t, c.addr(), func(k *tuning) { k.wifiTimeout = 50 * time.Millisecond })
	p.wait()
	if got := p.errors(); got != 1 {
		t.Errorf("errors %v", got)
	}
}

func TestWifiStopsDuringPoll(t *testing.T) {
	t.Parallel()
	c := newChip(t)
	entered := make(chan struct{}, 1)
	c.serve(hang(entered, nil, nil))
	cfg := daemonConfig("127.0.0.1:1", openStore(t))
	reg := prometheus.NewRegistry()
	cfg.Registry = reg
	cfg.WifiAddr, cfg.WifiEvery = c.addr(), 5*time.Minute
	_, stop := runDaemon(t, cfg)
	<-entered
	stop() // fails the test if Run does not return
	if got := val(t, reg, "medewi_wifi_poll_errors_total"); got != 0 {
		t.Errorf("errors %v", got)
	}
}

func TestWifiPausesWhileReleased(t *testing.T) {
	t.Parallel()
	c := newChip(t)
	p := startPoller(t, c.addr())
	p.wait()
	if _, err := p.d.Release(context.Background(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if n := p.series(); n != 0 {
		t.Errorf("%d gauge series while released", n)
	}
	p.tick()
	if n := len(c.seen()); n != 1 {
		t.Errorf("%d requests while released", n)
	}
	if err := p.d.Reclaim(context.Background()); err != nil {
		t.Fatal(err)
	}
	p.tick()
	p.wantValues()
}

func TestWifiPausesDuringApply(t *testing.T) {
	t.Parallel()
	c := newChip(t)
	p := startPoller(t, c.addr())
	p.wait()
	p.d.hold()
	if n := p.series(); n != 0 {
		t.Errorf("%d gauge series during an apply", n)
	}
	p.tick()
	if n := len(c.seen()); n != 1 {
		t.Errorf("%d requests during an apply", n)
	}
	p.d.unhold()
	p.tick()
	p.wantValues()
}

func TestWifiLateReply(t *testing.T) {
	t.Parallel()
	c := newChip(t)
	entered, release := make(chan struct{}, 1), make(chan struct{})
	c.serve(hang(entered, release, sim.WifiHandler(-70, 20000)))
	p := startPoller(t, c.addr())
	<-entered
	if _, err := p.d.Release(context.Background(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	close(release)
	p.wait()
	if n := p.series(); n != 0 {
		t.Errorf("%d gauge series from a reply after the release", n)
	}
}

func TestWifiOff(t *testing.T) {
	t.Parallel()
	c := newChip(t)
	for name, set := range map[string]func(*Config){
		"no address":  func(cfg *Config) { cfg.WifiEvery = time.Minute },
		"no interval": func(cfg *Config) { cfg.WifiAddr = c.addr() },
	} {
		cfg := daemonConfig("127.0.0.1:1", openStore(t))
		reg := prometheus.NewRegistry()
		cfg.Registry = reg
		set(&cfg)
		New(cfg).wifiLoop(context.Background()) // returns at once
		if n, err := testutil.GatherAndCount(reg, "medewi_wifi_rssi_dbm"); err != nil || n != 0 {
			t.Errorf("%s: %d series, %v", name, n, err)
		}
	}
	if n := len(c.seen()); n != 0 {
		t.Errorf("%d requests", n)
	}
}
