# Wifi Signal Metrics Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** medewid exports the Wifi chip's signal strength and free memory, read from `GET /mqtt`.

**Architecture:** A poll loop in `daemon/` (`wifi.go`) runs beside the machine session and feeds a small Prometheus collector that has no series unless the last poll was good. `sim.WifiHandler` stands in for the chip. `cmd/medewid` derives the address and refuses the serial ports.

**Tech Stack:** Go standard library `net/http`, `client_golang`. No new module dependency.

**Spec:** `docs/superpowers/specs/2026-12-23-wifi-signal-design.md`

## Global Constraints

- Request: `GET /mqtt` and nothing else; no redirects followed, no proxy, no connection reuse, timeout 10 s, body limit 64 KiB, first poll at start.
- Default interval 5 min; `0` switches it off.
- Metrics: `medewi_wifi_rssi_dbm`, `medewi_wifi_heap_free_bytes`, `medewi_wifi_poll_errors_total`.
- Nothing from the reply body, and no `error` text from the HTTP client, in a log or label.
- No test contacts the real machine or port 80 of the test host.
- TDD, conventional commits, `nix develop --command gate` before every commit; `git -c commit.gpgsign=false commit`, trailer `Co-Authored-By: Claude Code <noreply@anthropic.com>`.
- Work in `../medewi-wifi-signal`, branch `feat/wifi-signal`.

## Review Focus

1. `--wifi-addr` naming port 23 or 2323: an HTTP request there types into the controller or resets it. Start must be refused (Task 2).
2. A reply with `rssi` above 0 (the chip's "not connected" value is 31): a failed poll, not a signal (Task 1).
3. A server that redirects (e.g. to `/console/reset`): not followed (Task 1).
4. A server that accepts and never answers: the poll ends at the timeout and medewid still shuts down promptly (Task 1).
5. A release or apply starting while a request is in flight: the late reply must not bring the gauges back (Task 1).

---

### Task 1: Poll loop, metrics and simulated endpoint

**Files:**
- Create: `daemon/wifi.go`, `daemon/wifi_test.go`, `sim/wifi.go`, `sim/wifi_test.go`
- Modify: `daemon/daemon.go` (`Config`, `tuning`, `Run`), `daemon/metrics.go`, `daemon/release.go` (`Release`), `daemon/apply_run.go` (`hold`)

**Interfaces — Produces:**
- `func sim.WifiHandler(rssi, heapFree int) http.Handler`: `GET /mqtt` replies with `Content-Type: application/json` and `{"mqtt-enable":0, "mqtt-password":"", "mqtt-status-value":"{\"rssi\":R, \"heap_free\":H}"}`; other paths 404, other methods 405.
- `daemon.Config.WifiAddr string` (host:port) and `WifiEvery time.Duration`; either one zero disables polling.
- `tuning.wifiTicks func(time.Duration) (<-chan time.Time, func())`, `tuning.wifiPolled func()` (after each tick and the first poll, skipped ones too), `tuning.wifiTimeout time.Duration` (10 s).

- [ ] **Step 1: Failing sim test** `TestWifiHandler`: through `httptest`, `GET /mqtt` for `(-70, 20000)` decodes to those two numbers via both JSON layers; `POST /mqtt` is 405; `GET /wifi/info` is 404.
- [ ] **Step 2:** `go test ./sim/ -run TestWifiHandler` fails (undefined). Implement; it passes.
- [ ] **Step 3: Failing daemon tests** in `daemon/wifi_test.go`. Ticks come from a hand-driven channel and `wifiPolled` signals completion, as the display tests do. No sleeps; exact request counts.

| Test | Asserts |
|---|---|
| `TestWifiPollExports` | after the first poll: rssi -70, heap 20000, errors 0; the one request was `GET /mqtt` |
| `TestWifiFailedPoll` | table: status 500; body `nope`; missing `heap_free`; `rssi` 31; body over 64 KiB; 302 to `/console/reset`; connection refused. Each: both gauges absent (`testutil.CollectAndCount` is 0), errors +1, the redirect target never requested |
| `TestWifiRecovers` | good, bad, good: gauges present, absent, present; exactly one WARN and one recovery INFO over three bad polls followed by a good one; a marker string in the bad body is not in the log |
| `TestWifiHangingServer` | `wifiTimeout` shortened: counts as an error; cancelling `Run` during a hanging request returns and counts nothing |
| `TestWifiPausesWhileReleased` | after `Release` both gauges are gone at once; a tick makes no request; after `Reclaim` a tick polls |
| `TestWifiPausesDuringApply` | same, with `applyHold` set through `d.hold()` and `d.unhold()` |
| `TestWifiLateReply` | handler blocks, `Release` runs, handler answers: gauges stay absent |
| `TestWifiOff` | empty `WifiAddr`, and `WifiEvery` 0: no request, no gauge series |

- [ ] **Step 4:** `go test ./daemon/ -run Wifi` fails.
- [ ] **Step 5: Implement.**
  - `daemon/wifi.go`: `func readWifi(ctx context.Context, c *http.Client, addr string) (rssi, heapFree int, err error)`; its errors are fixed strings (`no answer`, `status N`, `unexpected reply`). `func (d *Daemon) wifiLoop(ctx context.Context)`, started by `Run` and waited for before it returns.
  - The client: `Transport{Proxy: nil, DisableKeepAlives: true}`, `CheckRedirect` returning `http.ErrUseLastResponse`.
  - `metrics.go`: `wifiGauges`, a `prometheus.Collector` with its own mutex, `set(rssi, heapFree int)`, `clear()`; plus the counter.
  - Paused means `d.releasedNow() || d.applyHold || d.applyRunning()`. Check it before the request and again, under `d.mu`, before `set`. `Release` and `hold` call `clear()` under `d.mu`.
- [ ] **Step 6:** `go test -race ./daemon/ ./sim/` passes; gate; commit `feat(daemon): export the Wifi chip's signal and free memory`.

### Task 2: medewid flags, address guard, dashboard

**Files:**
- Modify: `cmd/medewid/main.go`, `cmd/medewid/main_test.go`, `cmd/medewid/dashboard_test.go`, `nix/grafana/medewi.json`

**Interfaces:**
- Consumes: `Config.WifiAddr`, `Config.WifiEvery`, `sim.WifiHandler`.
- Produces: flags `--wifi-every` (`MEDEWID_WIFI_EVERY`, default 5 min) and `--wifi-addr` (`MEDEWID_WIFI_ADDR`); `func wifiAddr(machine, bootloader, explicit string) (string, error)`.

- [ ] **Step 1:** `baseArgs` gets `--wifi-every 0` so that no existing test calls port 80; add both variables to `clearEnv`.
- [ ] **Step 2: Failing tests.**
  - `TestWifiAddr`: `("m:23","m:2323","")` gives `m:80`; an explicit `h:8080` is kept; errors for no port, port `23`, `2323`, `telnet`, the machine's own address and the bootloader's.
  - `TestWifiFlagErrors` (exit 2): `--wifi-every -1s`, `5s`, `x`; `--wifi-addr m:2323` with polling on. The same via the environment variables.
  - `TestWifiMetrics`: `--wifi-every 5m --wifi-addr <httptest>`; `/metrics` shows `medewi_wifi_rssi_dbm -70`.
  - `--help` shows `(default 5m0s)` or the form the other spans use.
- [ ] **Step 3: Implement.** Minimum interval 10 s apart from 0. The guard resolves the port with `net.LookupPort` and runs only when polling is on. Parse the variable in the existing span loop.
- [ ] **Step 4:** Add dashboard panels id 20 "Wifi signal" (unit `dBm`, `medewi_wifi_rssi_dbm`) and id 21 "Wifi chip free memory" (unit `bytes`, `medewi_wifi_heap_free_bytes`), timeseries, `h` 8, `w` 12, `y` 54, `x` 0 and 12; a description says they are empty during a release, an apply and after a failed poll. Make `scrapeExported` serve `sim.WifiHandler` and wait for the gauge.
- [ ] **Step 5:** `go test -race ./cmd/medewid/` passes; gate; commit `feat(medewid): --wifi-every and --wifi-addr`.

### Task 3: levasim, NixOS module, VM test

**Files:**
- Modify: `cmd/levasim/main.go`, `cmd/levasim/main_test.go`, `nix/module.nix`, `nix/vm-test.nix`

**Interfaces — Produces:** `levasim --wifi ADDR` (off by default) serving `sim.WifiHandler(-70, 20000)`; module options `services.medewid.wifiAddr` and `wifiEvery` (`nullOr str`, default null, flag omitted when null).

- [ ] **Step 1: Failing test** `TestWifiListener`: `run` with `--wifi 127.0.0.1:0` prints `levasim: wifi on <addr>`, `GET /mqtt` there answers, and `run` returns 0 on `done`.
- [ ] **Step 2: Implement**, and check the test passes.
- [ ] **Step 3:** Module options; in the VM test give levasim `--wifi 127.0.0.1:8080`, set `wifiAddr`, and assert `medewi_wifi_rssi_dbm -70` in the scrape.
- [ ] **Step 4:** `git add -A && nix flake check -L` passes; commit `feat(nix): Wifi polling options, simulated in levasim`.

### Task 4: Docs

**Files:**
- Modify: `docs/machine-behaviour.md`, `docs/deployment.md`, `docs/architecture.md`, `README.md` (variable table), `CLAUDE.md`

- [ ] **Step 1:** machine-behaviour, "Web interface": the JSON endpoints came uncompressed, HTTP/1.0 (2026-12-23); `/log/text` holds about 1400 characters, its times wrap, each other request adds a line; `reset cause` read `6=external`; free memory depends on the page served. No network name, address or MAC.
- [ ] **Step 2:** deployment: the two options, `ipAddressAllow` must cover port 80 of the chip (same host as the machine), and the disturbance check after deployment (spec, "Disturbance of port 23").
- [ ] **Step 3:** architecture, README table and `CLAUDE.md` overview: one sentence each; under the port 80 rule, name `GET /mqtt` as medewid's one request.
- [ ] **Step 4:** Commit `docs: Wifi signal metrics`. Push and open the PR (`Closes #96`) when the barista says so.
