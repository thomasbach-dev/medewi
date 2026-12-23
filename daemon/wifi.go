package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"
)

// The Wifi chip's web interface has no login, and its POST endpoints reset
// the controller and change settings. readWifi's request is the only one
// the daemon makes there (GET /mqtt).

const (
	wifiTimeout = 10 * time.Second
	wifiMaxBody = 64 << 10
)

// The ways a poll fails. They are all a log says about it: the reply may
// hold a password, and the client's own errors may quote the reply.
var (
	errWifiNoAnswer = errors.New("no answer")
	errWifiReply    = errors.New("unexpected reply")
)

func newWifiClient() *http.Client {
	return &http.Client{
		Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// readWifi gets the signal strength (dBm) and the free memory (bytes) of
// the chip at addr. Both are in the chip's MQTT status, a JSON text inside
// the JSON of GET /mqtt, filled even while MQTT is off.
func readWifi(ctx context.Context, c *http.Client, addr string) (rssi, heapFree int, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/mqtt", nil)
	if err != nil {
		return 0, 0, errWifiNoAnswer
	}
	resp, err := c.Do(req)
	if err != nil {
		return 0, 0, errWifiNoAnswer
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return 0, 0, fmt.Errorf("status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, wifiMaxBody+1))
	if err != nil || len(body) > wifiMaxBody {
		return 0, 0, errWifiReply
	}
	var outer struct {
		Status string `json:"mqtt-status-value"`
	}
	var status struct {
		RSSI     *int `json:"rssi"`
		HeapFree *int `json:"heap_free"`
	}
	if json.Unmarshal(body, &outer) != nil || json.Unmarshal([]byte(outer.Status), &status) != nil {
		return 0, 0, errWifiReply
	}
	// The chip reports a positive number (31) while it has no signal to
	// measure.
	if status.RSSI == nil || status.HeapFree == nil || *status.RSSI > 0 || *status.HeapFree < 0 {
		return 0, 0, errWifiReply
	}
	return *status.RSSI, *status.HeapFree, nil
}

// wifiLoop polls the Wifi chip at once and then every Config.WifiEvery
// until ctx is done. It does nothing without an address and an interval.
// A failed poll drops the gauges and counts; nothing else reacts to it.
func (d *Daemon) wifiLoop(ctx context.Context) {
	if d.cfg.WifiAddr == "" || d.cfg.WifiEvery <= 0 {
		return
	}
	ticks, stop := d.tn.wifiTicks(d.cfg.WifiEvery)
	defer stop()
	client := newWifiClient()
	failing := false
	for {
		d.pollWifi(ctx, client, &failing)
		d.tn.wifiPolled()
		select {
		case <-ctx.Done():
			return
		case <-ticks:
		}
	}
}

// pollWifi makes one poll, unless the daemon has given the machine up (a
// release or an apply). failing says whether the poll before failed, so
// that only a change is logged.
func (d *Daemon) pollWifi(ctx context.Context, client *http.Client, failing *bool) {
	running := d.applyRunning()
	d.mu.RLock()
	paused := running || d.releasedNow() || d.applyHold
	d.mu.RUnlock()
	if paused {
		d.met.wifi.clear()
		return
	}
	rctx, cancel := context.WithTimeout(ctx, d.tn.wifiTimeout)
	rssi, heapFree, err := readWifi(rctx, client, d.cfg.WifiAddr)
	cancel()
	if ctx.Err() != nil {
		return // shutting down, not a failed poll
	}
	if err != nil {
		d.met.wifi.clear()
		d.met.wifiErrors.Inc()
		if !*failing {
			slog.Warn("reading the Wifi signal failed", "addr", d.cfg.WifiAddr, "reason", err)
			*failing = true
		}
		return
	}
	if *failing {
		slog.Info("the Wifi signal is read again", "addr", d.cfg.WifiAddr)
		*failing = false
	}
	// A release or an apply may have begun during the request: they drop
	// the gauges under mu, so check and set under mu too.
	running = d.applyRunning()
	d.mu.Lock()
	defer d.mu.Unlock()
	if !running && !d.releasedNow() && !d.applyHold {
		d.met.wifi.set(rssi, heapFree)
	}
}
