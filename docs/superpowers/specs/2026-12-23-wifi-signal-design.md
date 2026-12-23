# Wifi signal metrics (#96)

Approved by the barista on 2026-12-23.

## Intent

A connection to the machine can drop, and a weak signal is one possible
cause. The exporter shall show how well the machine's Wifi chip hears the
network, so that such drops can be told apart from other faults.

## Goals

- medewid reads signal strength and free memory from the Wifi chip and
  exports both.
- It is on by default, every five minutes, and can be switched off.

Not goals: reading the chip's debug log or `/system/info`, syslog, MQTT,
the panel or the API showing the values, alerts.

Anti-goals: a request that writes anything; anything from the reply body
in a log, a metric label or the repository; a failed poll affecting the
machine connection.

## Approaches

| Approach | For | Against |
|---|---|---|
| Poll `GET /mqtt` (picked) | Seen on the machine; signal and memory in one reply | Each poll adds a line to the chip's debug log (about 1400 characters) |
| Read `GET /log/text` | Wifi events with their reason | Events are overwritten in the small buffer; private names in the text |
| Syslog from the chip | The chip sends its events itself | Needs a setting changed by hand; entries sent while Wifi is down are probably lost |

`GET /wifi/info` was also set aside: not read on the machine, and it
carries the network name. At five minutes the polls leave a couple of
hours of history in the debug log.

## The reply

Read on the machine on 2026-12-23: HTTP/1.0, `Content-Type:
application/json`, not compressed although gzip was offered. The body is
an object of MQTT settings (which may hold a user name and password).
`mqtt-status-value` is a string holding a JSON text:

    { "mqtt-status-value":"{\"rssi\":-70, \"heap_free\":20000}" }

## Design

- **Flags** of medewid: `--wifi-every` (`MEDEWID_WIFI_EVERY`, a span,
  default 5 min, `0` off) and `--wifi-addr` (`MEDEWID_WIFI_ADDR`,
  host:port, default the machine's host with port 80). The NixOS module
  gets matching options.
- **Guard:** with polling on, medewid refuses to start if the address
  names port 23 or 2323, or the machine's or bootloader's address: an
  HTTP request there would type into the controller or reset it.
  The interval is at least 10 s.
- **Request:** `GET /mqtt` and nothing else. No redirects followed, no
  proxy, no connection reuse, a timeout of 10 s, the body read up to a
  fixed limit. The first poll is at start.
- **Metrics:** `medewi_wifi_rssi_dbm`, `medewi_wifi_heap_free_bytes`,
  `medewi_wifi_poll_errors_total`. The two gauges have no series before
  the first good poll, after a failed one, and while polling pauses.
- **Failures** (no answer, status other than 200, a body without the two
  numbers) count as a failed poll. The log names the kind of failure,
  never the body, once when polls start to fail and once when they work
  again.
- **Pauses:** no request during a release or an apply. A restore by hand
  happens in a release. Polling goes on while port 23 is down.
- **Simulator:** serves `GET /mqtt` with made-up values; `levasim` takes
  an optional listen address for it. Tests never reach the machine.

## Disturbance of port 23

Whether polling disturbs the serial bridge cannot be tested with the
simulator. It is checked after deployment, by comparing
`medewi_decode_errors_total`, `medewi_fragments_total` and
`medewi_reconnects_total` with polling on and off.

## Left to the builder (my calls)

- Two panels in `nix/grafana/medewi.json` for the two gauges.
- Docs: `docs/machine-behaviour.md` (only the pages are compressed; the
  debug log's size; its times wrap; what `reset cause` and `h=` showed,
  without private values), `docs/deployment.md`, `docs/architecture.md`,
  `CLAUDE.md`.
