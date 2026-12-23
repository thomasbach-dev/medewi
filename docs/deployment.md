# Deploying medewid on NixOS

From a checkout to a running, monitored, backed-up `medewid` on the
brewhost, in order: flake input → files and certificates → module
configuration → switch → verify → metrics and backups. The module's
option reference is in [nix/module.nix](../nix/module.nix); the daemon's
flags and environment variables are in the [README](../README.md#daemon).

## Before you start

- **One client only.** Close or uninstall the vendor Status-Monitor apps
  on phones and desktops, and stop any `levacap` session. Starting or
  stopping the report stream is global machine state; a second client
  fights the daemon over it.
- **The machine's power switch cuts the controller too.** Switched off,
  leva! drops off the network, so `medewi_machine_connected` is 0 and
  medewid retries every 30 s. That is normal, not a fault (see
  [Metrics](#metrics)).
- **Port 2323 is the bootloader.** Only `levarestore` and medewid's
  apply (`medewictl settings apply`) send bytes there, each after the barista's
  yes ([decision 0009](decisions/0009-bootloader-access.md)); point
  nothing else at it. `MEDEWID_MACHINE_ADDR` is the text interface,
  normally port 23, and medewid refuses port 2323 there. medewid takes
  the bootloader's address from the machine's host, with port 2323
  (see [Changing settings](#changing-settings-with-medewictl-settings-apply)).

## 1. Flake input

```nix
# flake.nix of the host configuration
inputs.medewi = {
  url = "github:thomasbach-dev/medewi";
  inputs.nixpkgs.follows = "nixpkgs";
};

# in the host's modules list
inputs.medewi.nixosModules.medewid
```

The flake and CI track `nixos-unstable`. `follows` onto a release branch
works as long as its Go is at least the `go` version in `go.mod`
(currently 1.26; `nixos-26.05` builds it with the same `vendorHash`), but
only `nixos-unstable` is tested.

## 2. Files

All of these may be root-owned `0600` anywhere outside the Nix store
(`/etc/medewid/`, `/run/secrets/`, …): systemd reads them as root and
hands the daemon copies (`LoadCredential`). Never use a path literal
(`./medewid.key`): it would copy the file into the world-readable store,
and the module refuses it.

- **Status-Monitor XML** (`xmlFile`). It ships with the firmware release
  (`leva-<version>/…/xml file for status monitor/`). Its base name without
  `.xml` must equal the machine's `MC?` reply (`XML=leva!-65FCB201` →
  `leva!-65FCB201.xml`); otherwise medewid connects, logs `machine XML
  does not match the loaded spec`, sets `medewi_spec_mismatch` and starts
  no reports. After a firmware flash, swap the XML too
  ([runbooks/firmware-update.md](runbooks/firmware-update.md)). The capture
  runbook shows how to read `MC?` without the daemon:
  [docs/runbooks/capture-session.md](runbooks/capture-session.md).
- **Environment file** (`environmentFile`):

  ```sh
  MEDEWID_MACHINE_ADDR=machine.lan:23
  # optional, see "Event hook" below
  MEDEWID_EVENT_EXEC=/etc/medewid/hook.sh
  ```

- **Certificates** (`tlsCert`, `tlsKey`, `tlsClientCA`): next section.

## 3. Certificates

The API, the ops panel and `/metrics` all sit behind one mutual-TLS
listener. Rules the code imposes:

- **Every certificate the client CA signs is an admin.** Any certificate
  that chains to `tlsClientCA` may switch the machine (`POST /api/power`)
  and download the controller settings with the license key
  (`/api/backup/*`). Use a CA dedicated to medewid and sign only
  certificates for medewid's own clients. Never reuse a household CA whose
  certificates serve other services: the handshake is the barrier that
  keeps everyone else away from medewid's code.
- **The metrics CA only scrapes.** A certificate that chains to the
  optional `tlsMetricsCA` (and not to `tlsClientCA`) may only
  `GET /metrics`; everything else answers 403. Use it for Prometheus,
  above all when Prometheus sits outside the machine's Wifi: with an admin
  certificate, a compromised monitoring host could switch the machine and
  read the license key through medewid, which it otherwise cannot reach.
  The metrics CA must be its own root: neither signed by the client CA
  nor signing it, or a client could pick its role by the chain it sends.
  medewid refuses to start with nested CAs. These are the only two roles;
  there is no per-subject authorization.
- **TLS 1.3 only**, on both the daemon and `medewictl`.
- **The server certificate's SAN must match the name clients use** (the
  host in `MEDEWID_URL`, Prometheus' `server_name`, the panel's URL).
- **`medewictl` trusts only `MEDEWICTL_CA`**, no system roots: that file
  must hold the CA that signed the *server* certificate.
- **Certificates are read once, at start.** systemd copies the credential
  files when the unit starts, so a renewed certificate takes effect only
  after `systemctl restart medewid`. Reading the files per handshake would
  not help: the daemon only sees the copies.

### A private CA (recommended)

Run this on an admin machine. The CA's name constraints permit the
brewhost's name and exclude every IP address (a constraint only covers
the name types it lists), so a phone that trusts it cannot be fooled for
any other site, by name or by IP. If clients must reach the brewhost by
IP, put that IP in the server certificate's SAN and replace the two
exclusions with `permitted;IP:192.0.2.10/255.255.255.255`.

```sh
HOST=brewhost.lan
PKI=$HOME/medewid-pki

mkdir -p "$PKI" && cd "$PKI" && umask 077
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes \
  -keyout ca.key -out ca.crt -days 3650 -subj "/CN=medewid CA" \
  -addext "basicConstraints=critical,CA:TRUE,pathlen:0" \
  -addext "keyUsage=critical,keyCertSign,cRLSign" \
  -addext "nameConstraints=critical,permitted;DNS:$HOST,excluded;IP:0.0.0.0/0.0.0.0,excluded;IP:::/::"
# signs only Prometheus' certificate; nothing trusts it but medewid
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes \
  -keyout metrics-ca.key -out metrics-ca.crt -days 3650 -subj "/CN=medewid metrics CA" \
  -addext "basicConstraints=critical,CA:TRUE,pathlen:0" \
  -addext "keyUsage=critical,keyCertSign,cRLSign"

issue() { # name, extensions, CA (default ca)
  openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes \
    -keyout "$1.key" -out "$1.csr" -subj "/CN=$1"
  openssl x509 -req -in "$1.csr" -CA "${3:-ca}.crt" -CAkey "${3:-ca}.key" -CAcreateserial \
    -days 825 -out "$1.crt" -extfile <(printf '%s\n' "$2")
  rm "$1.csr"
}
issue server "subjectAltName=DNS:$HOST
extendedKeyUsage=serverAuth"
for c in medewictl phone; do
  issue "$c" "extendedKeyUsage=clientAuth"
done
issue prometheus "extendedKeyUsage=clientAuth" metrics-ca
# for the phone or browser: certificate, key and CA in one file
openssl pkcs12 -export -inkey phone.key -in phone.crt -certfile ca.crt \
  -name "medewid phone" -out phone.p12
```

The same `ca.crt` is the server's client CA (`tlsClientCA`), `medewictl`'s
`MEDEWICTL_CA` and Prometheus' `ca_file`; `metrics-ca.crt` is
`tlsMetricsCA`. Only `server.crt`, `server.key`, `ca.crt` and
`metrics-ca.crt` go to the brewhost. Renew the server certificate
before its 825 days run out, then restart the unit.

**Phones and browsers.** The ops panel needs a client certificate in the
device's own store: import `phone.p12`. medewid checks no revocation
list, so retiring a lost device's certificate means a new CA and
re-issuing every certificate; keep the device count small. To avoid a certificate warning, also
install `ca.crt` as a trusted CA; the name constraint keeps that harmless.
If an older phone refuses the `.p12`, re-export it with `-legacy`.

### An ACME (Let's Encrypt) server certificate

Possible, with two consequences: the SAN is the public name, and every
client's CA file must hold the ACME root (for Let's Encrypt, ISRG Root X1
and X2 in one PEM) instead of your private CA. Client certificates still
come from a private CA (`tlsClientCA`). Restart on renewal:

```nix
security.acme.certs."brewhost.example.org".reloadServices = [ "medewid" ];
```

The unit has no reload action, so this restarts it, which also re-reads
the credentials.

## 4. Module configuration

```nix
services.medewid = {
  enable = true;
  environmentFile = "/etc/medewid/medewid.env";
  xmlFile = "/etc/medewid/leva!-65FCB201.xml";
  tlsCert = "/etc/medewid/server.crt";
  tlsKey = "/etc/medewid/server.key";
  tlsClientCA = "/etc/medewid/ca.crt";
  tlsMetricsCA = "/etc/medewid/metrics-ca.crt"; # optional: scrape-only certificates
  # bootloader = "machine.lan:2323"; # for an apply; default: the machine's host, port 2323
  # listen = ":8443";              # all interfaces
  # healthAddr = "127.0.0.1:9114"; # plaintext /healthz
  openFirewall = true;             # opens the listen port; off by default
  ipAddressAllow = [
    "192.168.178.0/24"             # machine, phones, DNS server
    "10.100.0.5/32"                # Prometheus
  ];
};
```

### Wifi signal

medewid reads signal strength and free memory from the web interface of
the machine's Wifi chip (`GET /mqtt`, the only request it makes there)
at start and every five minutes. By default it asks the machine's host
on port 80; `wifiAddr` changes that, and `wifiEvery = "0";` turns it
off. A port of the serial line (23, 2323) is refused. It pauses during a
release and an apply. Each request adds a line to the chip's small debug
log.

Whether the polling disturbs the serial link has not been measured.
After deploying, compare `medewi_decode_errors_total`,
`medewi_fragments_total` and `medewi_reconnects_total` over some days
with polling on and off.

### The sandbox

The unit runs as a `DynamicUser` with no capabilities, a read-only
system, no home directories, no devices, a system-call filter and only
IPv4/IPv6/Unix sockets; the VM test keeps `systemd-analyze security
medewid` at or below 1.5. Consequences:

- The only writable path is `/var/lib/medewid` (a symlink to
  `/var/lib/private/medewid`), so `MEDEWID_DB` and `MEDEWID_RAW_DIR` must
  stay below it.
- `listen` must use a port above 1023.
- With `ipAddressAllow` set, the daemon can exchange packets only with
  loopback and the listed networks; everything else is dropped, so a
  compromised daemon cannot explore the rest of the network. The list
  must cover the machine (its ports 23, 2323 and, for the Wifi signal,
  80), every API client, the DNS server if
  `MEDEWID_MACHINE_ADDR` is a name (unless the host resolves through
  `systemd-resolved` on loopback) and whatever the event hook talks to.
  Without the option no IP filter applies.

### Event hook

`MEDEWID_EVENT_EXEC` runs through `/bin/sh -c` per detector event, inside
the same sandbox, with:

| Variable | Value |
| --- | --- |
| `MEDEWI_EVENT` | `READY`, `STEAM_WINDOW`, `ECO` or `MACHINE_READY` |
| `MEDEWI_TEMP` | boiler temperature, e.g. `93.0` |
| `MEDEWI_SETPOINT` | setpoint, e.g. `93.0` |

The unit's `PATH` holds only coreutils, findutils, grep, sed and systemd;
add tools with `systemd.services.medewid.path = [ pkgs.curl ];`. The hook
cannot reach a desktop session's notification daemon (no home, no session
bus). Push notifications through a server the allowlist covers, e.g. an
ntfy instance on the brewhost:

```sh
#!/bin/sh
# /etc/medewid/hook.sh
curl -fsS -d "$MEDEWI_EVENT at $MEDEWI_TEMP °C" http://127.0.0.1:2586/espresso
```

The hook is killed when medewid stops; its output is logged only when
it fails.

## 5. Switch and verify

```sh
nixos-rebuild switch
journalctl -u medewid -f
```

Expected journal lines, in order:

1. `medewid serving addr=[::]:8443 … tls=true spec=leva!-65FCB201`
2. `connected addr=… firmware=3.2` (only while the machine is on)
3. `reports started`

Then:

```sh
MEDEWID_URL=https://brewhost.lan:8443
PKI=$HOME/medewid-pki

curl -fsS http://127.0.0.1:9114/healthz     # on the brewhost
MEDEWID_URL=$MEDEWID_URL MEDEWICTL_CA=$PKI/ca.crt \
  MEDEWICTL_CERT=$PKI/medewictl.crt MEDEWICTL_KEY=$PKI/medewictl.key \
  medewictl machine status
```

`connected: true` and `spec_ok: true` mean the daemon talks to the
machine with the right spec. Right after a connect, `spec_ok` is false
until the machine has answered `MC?` (about a second); requests are
refused as "not connected" meanwhile. If it stays false while
connected, the XML's name does not match the firmware (see
[Files](#2-files)); the daemon holds the connection without starting
reports until you fix it, and refuses power and apply requests with
"machine XML does not match the loaded spec".

The module also installs `levalog`, a wrapper that decodes the raw
traffic log with the module's `xmlFile` built in (root only: the
directory is `0700`):

```sh
sudo levalog events --since=-5min   # the last five minutes on the wire
sudo levalog runs -s yesterday      # the shots, flushes and wand draws since
```

Through ssh, quote the whole remote command: ssh joins its arguments
with spaces and the remote shell splits them again, so a timestamp with a
space breaks apart (levalog then names the stray time part):

```sh
ssh -t brewhost "sudo levalog summary --since='2026-11-13 05:06:33' --until='2026-11-13 05:07'"
```

Each session's raw log names the XML it was recorded with. After a
firmware update, keep the old XML next to the new one in a directory
(`leva!-65FCB201.xml`, `leva!-NEWID.xml`). The wrapper's built-in `--xml`
is only the default; `sudo levalog --xml DIR …` overrides it, so each old
log is read with its own XML.

To read the raw logs on another computer, mirror the directory with rsync
over ssh and point `levalog` at the copy with `MEDEWID_RAW_DIR` (or
`--dir`); which ssh keys may read it is up to the deployment (see
[decision 0006](decisions/0006-raw-log-access-via-ssh.md)).

When the connection drops later, follow
[runbooks/troubleshoot-connection.md](runbooks/troubleshoot-connection.md).

## Metrics

`/metrics` is served on the mTLS listener only, so Prometheus needs a
client certificate. Issue it from the metrics CA (`tlsMetricsCA`) so it
can scrape but not switch the machine or read the backups:

```yaml
scrape_configs:
  - job_name: medewid
    scheme: https
    static_configs:
      - targets: ["brewhost.lan:8443"]
    tls_config:
      ca_file: /etc/prometheus/medewid/ca.crt
      cert_file: /etc/prometheus/medewid/prometheus.crt
      key_file: /etc/prometheus/medewid/prometheus.key
      server_name: brewhost.lan
```

On NixOS, keep the client key root-owned `0600` and hand it to
Prometheus the way the module hands medewid its files, via systemd
credentials:

```nix
systemd.services.prometheus.serviceConfig.LoadCredential = [
  "medewid.crt:/etc/prometheus/medewid/prometheus.crt"
  "medewid.key:/etc/prometheus/medewid/prometheus.key"
];
services.prometheus.scrapeConfigs = [{
  job_name = "medewid";
  scheme = "https";
  static_configs = [{ targets = [ "brewhost.lan:8443" ]; }];
  tls_config = {
    ca_file = "/etc/prometheus/medewid/ca.crt"; # public, any mode
    cert_file = "/run/credentials/prometheus.service/medewid.crt";
    key_file = "/run/credentials/prometheus.service/medewid.key";
    server_name = "brewhost.lan";
  };
}];
# The build-time `promtool check config` stats cert_file/key_file, which
# exist only inside the running unit.
services.prometheus.checkConfig = "syntax-only";
```

| Metric | Type | Meaning | Machine off / standby |
| --- | --- | --- | --- |
| `medewi_machine_connected` | gauge | 1 while a machine connection is up | 0 when off |
| `medewi_machine_released_until_seconds` | gauge | Unix time the release ends, 0 when not released | 0 |
| `medewi_spec_mismatch` | gauge | 1 while the machine's XML name differs from the loaded spec | 0 |
| `medewi_power_state{state}` | gauge | 1 for the current state: `active`, `eco`, `standby`, `cold` (PID1 control off), `unknown` | `unknown` when off, `standby` in standby |
| `medewi_ready` | gauge | boiler settled on the setpoint, machine active | 0 |
| `medewi_machine_ready` | gauge | the machine's own `[READY]`, until eco, standby, cold or a disconnect | 0 |
| `medewi_boiler_celsius` | gauge | boiler temperature | **keeps its last value** |
| `medewi_setpoint_celsius` | gauge | boiler setpoint (drops in eco) | **keeps its last value** |
| `medewi_heater_percent` | gauge | heater output | **keeps its last value** |
| `medewi_shots_total` | counter | completed shots | — |
| `medewi_flushes_total` | counter | completed flushes | — |
| `medewi_pump_seconds_total` | counter | seconds of finished brews, truncated ones included | — |
| `medewi_volume_liters_total` | counter | liters of finished brews and wand draws (of a brew whose volume is unknown, the part seen) | — |
| `medewi_water_draws_total` | counter | wand water draws | — |
| `medewi_water_liters_total` | counter | liters drawn at the wand | — |
| `medewi_report_lines_total` | counter | report lines received (~4/s while connected) | flat |
| `medewi_decode_errors_total` | counter | report lines skipped (checksum or decode error) | flat |
| `medewi_reconnects_total` | counter | connection attempts after the first, failed ones included | about +6/min while off (10 s cap) |
| `medewi_fragments_total` | counter | report/frame pieces cut off at a stream switch | — |
| `medewi_wifi_rssi_dbm` | gauge | signal strength the machine's Wifi chip reported at the last poll; closer to 0 is stronger | no series after a failed poll; also none during a release or an apply |
| `medewi_wifi_heap_free_bytes` | gauge | free memory of the Wifi chip at the last poll | as above |
| `medewi_wifi_poll_errors_total` | counter | failed reads of the Wifi chip | about +12/h while off |
| `medewi_rawlog_dropped_total` | counter | raw-log events dropped, queue full | — |
| `medewi_rawlog_write_errors_total` | counter | raw-log write, flush or close errors | — |
| `medewi_rawlog_redacted_lines_total` | counter | received lines the raw log dropped by its allowlist | — |
| `medewi_rawlog_bytes` | gauge | raw-log directory size, measured at start and at each new file (hourly rotation, new session) | — |
| `medewi_apply_open` | gauge | 1 while an apply is open: it did not end verified; retry, roll back or close it | keeps its value |
| `medewi_applies_total{result}` | counter | applies closed, by result: `applied`, `applied-finding`, `applied-unchecked`, `not-applied`, `rolled-back`, `closed-by-hand` | — |
| `process_start_time_seconds` | gauge | daemon start (Go process collector, with the other `process_*` metrics) | — |

Gate temperature panels on `medewi_machine_connected == 1` and
`medewi_power_state{state="standby"} == 0`; the stale values otherwise
draw flat lines. `medewi_fragments_total` grows with display sampling and
is not an error signal; it counts the live connection too, not only
ended ones. All counters restart at 0 with the daemon:
`changes(process_start_time_seconds[1d])` shows restarts, and `rate()`
and `increase()` already handle the resets. Because switching the machine off disconnects
it, a disconnect alone is not alertable.

A release closes the connection, so panels gated on
`medewi_machine_connected == 1` go blank while the machine is released;
`medewi_machine_released_until_seconds > 0` tells that apart from a
failure. The `MedewidConnectionFlapping` alert below counts a release as
two changes (down on release, up on reclaim), so a few releases within an
hour can trip it.

### Suggested alerts

```yaml
groups:
  - name: medewid
    rules:
      - alert: MedewidDown            # the daemon itself, not the machine
        expr: up{job="medewid"} == 0
        for: 5m
      - alert: MedewidSpecMismatch    # firmware flashed, XML stale
        expr: medewi_spec_mismatch == 1
        for: 5m
      - alert: MedewidDecodeErrors
        expr: increase(medewi_decode_errors_total[15m]) > 10
      - alert: MedewidConnectionFlapping  # Wi-Fi trouble while the machine is on
        expr: changes(medewi_machine_connected[1h]) > 6
      - alert: MedewidRawLogFailing
        expr: increase(medewi_rawlog_write_errors_total[1h]) > 0 or increase(medewi_rawlog_dropped_total[1h]) > 0
      - alert: MedewidApplyOpen       # the machine may hold a partly written image
        expr: medewi_apply_open == 1
```

`MedewidApplyOpen` has no `for:`: an open apply does not go away by
itself. The barista retries, rolls back or closes it
([runbooks/eeprom-restore.md](runbooks/eeprom-restore.md), "An apply is
open").

### Grafana dashboard

[nix/grafana/medewi.json](../nix/grafana/medewi.json) is a dashboard for
these metrics, in three rows:

- **Machine now:** connection (with spec mismatch and release),
  reconnects, power state, readiness (`medewi_ready` and
  `medewi_machine_ready` side by side), boiler temperature with the
  setpoint, heater output.
- **Usage:** shots, flushes and wand draws per day, pump time and water
  per day, and the totals for the selected time range.
- **Data quality:** report lines per second, decode errors and fragments,
  daemon restarts, raw-log events and raw-log size.

The flake exports it as the package `grafana-dashboards`: a directory with
`medewi.json`, ready for Grafana's file provider. The medewid module does
not touch Grafana; add the provider to the host's Grafana configuration:

```nix
# in the host configuration, with `medewi` the flake input
services.grafana.provision = {
  enable = true;
  dashboards.settings.providers = [{
    name = "medewi";
    options.path = inputs.medewi.packages.${pkgs.stdenv.hostPlatform.system}.grafana-dashboards;
  }];
};
```

The dashboard has a `datasource` variable and picks the default
Prometheus data source; choose another one at the top of the dashboard.
Its uid is `medewi`, so links to it stay valid across updates. It expects
one medewid per data source: with several, each panel shows one series
per instance. A provisioned dashboard cannot be saved from the Grafana
UI; change the JSON in this repo instead. A test in `cmd/medewid` checks
that every metric and label value the queries use is one medewid
exports.

## Releasing the machine

To run something else against the machine (a conformance run, a
restore with `levarestore`, the vendor's Status Monitor), release it
instead of stopping the service. A firmware flash is the exception:
release, then stop the service as well, because a release ends at its
time and the flash's length is not known
([runbooks/firmware-update.md](runbooks/firmware-update.md)).

```sh
medewictl machine release              # default +1h; units h, min, s: --until=+90min
medewictl machine reclaim              # early, when you are done
```

`medewictl machine release` returns only after medewid has closed its
connection, so `medewictl machine release && levacap …` is safe. While released,
medewid sends nothing to the machine, not even at startup or shutdown,
and refuses power, backup and mark requests with 409. The release is
stored in the database, so it survives a restart of medewid and ends at
the given time by itself. A brew open at the moment of the release is
kept as `truncated-released`. If medewid cannot read the stored release
at startup, it refuses to start rather than risk grabbing the machine
(fail closed); fix or restore the database first.

| Endpoint | Body | Reply |
| --- | --- | --- |
| `POST /api/release` | `{"until": "<RFC 3339>"}` | `{"ok", "until", "banner"}`; `banner` is whether the machine's banner returned once freed (`null` if unknown) |
| `POST /api/reclaim` | `{}` | `{"ok"}` |

`GET /api/status` carries `released_until`. Both endpoints use the same
mTLS client-CA protection as `POST /api/power`, and answer 500 when the
release state cannot be stored (the connection then stays as it was).

### Upgrading to schema v2

The first start of a release containing this feature migrates the
database to schema v2. It **deletes all brews of the removed kind
`interrupted` together with their curve points**; this cannot be undone
(back up first). Brew kinds `truncated-lost`, `truncated-released`,
`truncated-shutdown` and `truncated-crash` replace it. To inspect or
copy the rows beforehand:

```sh
DB=/var/lib/medewid/medewi.db
sudo nix shell nixpkgs#sqlite --command sqlite3 -readonly -header -column "$DB" "
  SELECT b.id, b.started_at, b.ended_at, b.duration_s, b.peak_bar, b.volume_ml,
         (SELECT COUNT(*) FROM brew_points p WHERE p.brew_id = b.id) AS points,
         b.ended_at = b.started_at AS crash
  FROM brews b WHERE b.kind = 'interrupted' ORDER BY b.id;"
```

After the migration an older medewid refuses to start ("unsupported
schema version 2"), so rolling back needs the database copy taken before
the upgrade.

### Upgrading to schema v3 (`medewictl settings apply`)

The first start of the release with `medewictl settings apply` migrates the
database to schema v3. It adds the table `apply` for the apply record
and changes no existing rows. An older medewid refuses a v3 database
("unsupported schema version 3"). So going back to an older medewid
needs the database copy from before the upgrade, or a new, empty
database.

The same release renames medewictl's environment variables:
`MEDEWID_CTL_CERT`, `MEDEWID_CTL_KEY` and `MEDEWID_CTL_CA` are now
`MEDEWICTL_CERT`, `MEDEWICTL_KEY` and `MEDEWICTL_CA`. medewictl refuses
to run while an old name is set and the new one is not, and names the
new one: rename them in your shell profile, `.envrc` and scripts.
`MEDEWID_URL` keeps its name.

### Upgrading to the recipe store (schema starts again at version 1)

The release with the recipe store starts the database schema again at
version 1, without a migration
([decision 0010](decisions/0010-recipe-data-model.md)). The old brews
are not carried over. medewid does not read a database of the old
schema, does not change it and does not delete it. At start it stops
with this message:

```
medewid: <path> holds a database of the old schema, which this version does not read.
medewid has not changed the file and will not delete it.
If an apply is open in it, close it first with the previous medewid version (medewictl settings apply --status shows it).
Then move the file away and start medewid again: it creates a new, empty database.
```

What to do:

1. With the old medewid still running, run `medewictl settings apply --status`
   (it asks the running daemon). If an apply is open, retry, roll back
   or close it before you go on.
2. Stop medewid.
3. Move the database file away, for example to
   `/var/lib/medewid/medewi.db.old`. Keep it if you want the old brews.
4. Upgrade, then start medewid. It creates a new, empty database.

If the upgrade happened first and medewid stops with the message above,
go back to the previous version (NixOS: the previous generation), run
`medewictl settings apply --status` against it, close any open apply, and then
move the file away and upgrade again as in steps 2 to 4.

Going back to the old version needs the moved file. Before you go back
to an older medewid, move the new database file away: it holds the
recipes, and the old version would change it.

### Upgrading to schema version 2 (profiles and machine reads)

The release with profiles and machine reads upgrades the database from
schema version 1 to 2 at start, in one transaction. It adds the tables
`profiles` and `machine_reads` and a profile column on recipe versions,
and changes no existing rows. Copy the file first (stop medewid, then
`cp` the database file), because an older medewid refuses a version 2
file at start ("store: unsupported schema version 2 (want 1)"). Going
back to an older medewid needs that copy.

The library starts empty. After the upgrade, run `medewictl machine
read` once, before `recipe add` or `recipe set`: it stores the
machine's profiles, and `medewictl profile list` shows their ids.
Recipe versions made before the upgrade have no profile. `recipe set`
on such a recipe needs `--profile`.

### Upgrading to schema version 3 (linking shots to recipes)

The release that links shots to recipes upgrades the database from
schema version 2 (or 1) to 3 at start, in one transaction. It adds
columns to `brews` and the table `choice`, and changes no existing
rows. Copy the file first (stop medewid, then `cp` the database
file), because an older medewid refuses a version 3 file at start
("store: unsupported schema version 3 (want 2)"). Going back to an
older medewid needs that copy.

Brews from before the upgrade stay unlinked: they have no reported
values, so they show no deviation. Move one by hand with `medewictl
brew move ID --to RECIPE`. Set a default recipe after the upgrade
(`medewictl recipe default ID`), or new shots stay unlinked. A shot
that closed with nothing to link to stays unlinked, also when you set a
default later; move it by hand.

A pump run that is already going when medewid connects is not recorded:
medewid waits until the pump stops and logs one line. So a shot cut by a
lost connection is one brew, its first part, with a truncated kind and
too low a duration and volume. After a restart of medewid mid-shot that
first part is not linked; link it with `medewictl brew move ID --to
RECIPE`. A shot that was running when medewid started for the first
time leaves no brew at all.

Start times, the tap of a next recipe and the link use the host's
clock. A clock that steps back between a tap and the shot sends the
shot to the default and leaves the tap set.

### Upgrading to schema version 4 (the recipe panel)

The release with the recipe panel upgrades the database from schema
version 3 (or older) to 4 at start, in one transaction. It adds one
column, a recipe's description, and changes no existing rows. Copy the
file first (stop medewid, then `cp` the database file): an older
medewid refuses a version 4 file at start ("store: unsupported schema
version 4 (want 3)"), so going back needs that copy.

After the upgrade:

- **Every phone opens the regular's view.** The link "barista view" at
  the bottom switches; the choice is kept in a cookie on that phone for
  a year. Do this once on the barista's phone.
- **Describe the drinks,** on the barista's recipe card ("edit") or with
  `medewictl recipe describe ID "spicy, dark chocolate"`. A recipe
  without a description shows the coffee's name on the regular's
  button.
- **"ready" on the regular's top line is the machine's own READY.** It
  comes once after heating. After a restart of medewid with a hot
  machine it does not come again, and the line says "heating" until the
  machine has slept once.
- The panel's times and its "today" are in the time zone of the host
  medewid runs on.

### Upgrading to schema version 5 (pressure setpoint and volume per point)

The release with `medewictl brew points` upgrades the database from
schema version 4 (or older) to 5 at start, in one transaction. It adds
three columns to `brew_points`: the pressure setpoint, the volume and
the flow-meter ticks of each sample. It changes no existing rows: the
points of older brews have no value there, and `brew points` shows `-`.
Nothing else is to do. Copy the file first (stop medewid, then `cp`
the database file): an older medewid refuses a version 5 file at start
("store: unsupported schema version 5 (want 4)"), so going back needs
that copy.

### Upgrading to schema version 6 (the maintenance log)

The release with `medewictl maintenance` upgrades the database from
schema version 5 (or older) to 6 at start, in one transaction. It adds
one table, `maintenance`, and changes no existing rows. Nothing else is
to do. Copy the file first (stop medewid, then `cp` the database file):
an older medewid refuses a version 6 file at start ("store: unsupported
schema version 6 (want 5)"), so going back needs that copy.

## Brew notes

A recorded brew can carry one short note, for example a verdict after
tasting. It is never required.

```sh
medewictl machine status   # last_brew: id=42 …
medewictl brew note 42 a bit sour, grind finer
medewictl brew note --clear 42
```

| Endpoint | Body | Reply |
| --- | --- | --- |
| `POST /api/brews/{id}/note` | `{"text": "…"}`; `""` clears the note | `{"ok", "id", "notes"}` |

The text is one line of at most 200 bytes of UTF-8, without control
characters (tab, CR and LF included); anything else gets 400, an unknown
brew 404. The `text` key is required, so `{}` does not clear a note by
accident. The note is stored in the existing `notes` column of the
`brews` table (no schema change), and `GET /api/brews` and `last_brew` in
`GET /api/status` return it. The endpoint has the same mTLS client-CA
protection and cross-origin checks as `POST /api/power`. It touches only
the database, so it also works while the machine is released.

## Backups

**Brew database.** `medewi.db` runs in WAL mode: committed data can sit in
`medewi.db-wal` for a while, so copying `medewi.db` alone can lose it.
Use SQLite's online backup instead, which writes one consistent file:

```nix
systemd.services.medewid-db-backup = {
  startAt = "daily";
  serviceConfig.Type = "oneshot";
  script = ''
    install -d -m 0700 /var/backup/medewid
    ${pkgs.sqlite}/bin/sqlite3 /var/lib/private/medewid/medewi.db \
      ".backup '/var/backup/medewid/medewi.db'"
  '';
};
```

Point the host's backup tool at `/var/backup/medewid`. If it backs up the
state directory directly instead, include `/var/lib/private/medewid` (the
real directory; `/var/lib/medewid` is only a symlink) and snapshot
`medewi.db` and `medewi.db-wal` together. The raw traffic log under
`raw/` is a seven-day troubleshooting buffer and needs no backup.

**Controller settings.** `medewictl settings backup [--out DIR] [--note TEXT]` (DIR defaults to `$MEDEWICTL_BACKUP_DIR`) dumps the machine's
settings (license key inside; files `0600`). They change only when
someone edits them on the machine, so run it after such changes and
before every firmware flash. A schedule is optional; the daemon refuses
the dump while the machine is off or a brew is running, so a scheduled
run fails harmlessly then.

Settings backups, the procedure: take one before a change, check it, take
one after, diff. Both files of a run share one timestamp and the note;
the daemon refuses a damaged MCu dump, so a successful run is not proof
of a usable backup, `levabak check` is.

```sh
DIR=~/backups/leva    # any directory, kept out of the repo
medewictl settings backup --out "$DIR" --note pre-autotune
levabak check "$DIR"             # laptop or brewhost; exit 1 = damaged
# ... change something on the machine ...
medewictl settings backup --out "$DIR" --note post-autotune
levabak diff "$DIR"/*_pre-autotune.* "$DIR"/*_post-autotune.*   # two pairs by stem, A = pre
```

Name the files explicitly: `levabak diff "$DIR"` works only while DIR holds
exactly two backups (else a usage error lists them), and a note used twice
puts more than two there. `diff` ends with a summary of what it compared
(`settings: 3 rows differ; EEPROM: no differences`); in text it prints at
most 50 rows (`--limit 0` for all, `--section setting` for the settings
alone).

Files are named `TIMESTAMP_FIRMWARE[_NOTE].mcu.txt` and `.mcm.hex`. A
backup that fails `check` is not good for a restore; take another.
`levabak show` lists the settings (`--path 'PID 1/'` selects one menu, e.g.
`levabak show --path 'PID 1/' --format csv "$DIR" > pid1.csv`; text prints an
empty cell as `·`), `levabak layout` the known EEPROM entries. For a damaged
backup `check` names the damaged line regions, and `show` flags the settings
in them `damaged`.

**Restoring a backup.** The module also installs `levarestore`. It sends
a backup's EEPROM image to the bootloader and reads it back with `MCm`
([decision 0009](decisions/0009-bootloader-access.md)). It needs the
machine released from medewid, and the barista's yes for each run: the
controller resets and the machine comes back as after a power-on.

```sh
MACHINE=machine.example:23
DIR=~/backups/leva
SRC=$(ls "$DIR"/*_pre-autotune.mcm.hex | tail -1)
medewictl machine release --until=+1h
levarestore --machine "$MACHINE" "$SRC"   # asks: Type "restore" to go on:
medewictl machine reclaim
```

The whole procedure, and what to do when it fails:
[runbooks/eeprom-restore.md](runbooks/eeprom-restore.md).

## Changing settings with `medewictl settings apply`

medewid can change settings itself: it edits a fresh EEPROM image and
sends it through the bootloader, then reads it back
([decision 0009](decisions/0009-bootloader-access.md),
[design](superpowers/specs/2026-12-04-medewid-apply-design.md)). Like a
restore, an apply resets the controller, so each one needs the barista's
yes. The command, the outcomes and what to do with an open apply:
[runbooks/eeprom-restore.md](runbooks/eeprom-restore.md), "With
`medewictl settings apply`".

What the deployment needs:

- **The bootloader address.** medewid derives it from
  `MEDEWID_MACHINE_ADDR`: the same host, port 2323. Set it only if that
  is wrong, with the flag `--bootloader HOST:PORT`, the variable
  `MEDEWID_BOOTLOADER_ADDR`, or the module option
  `services.medewid.bootloader`. Its host must be the machine's host,
  and it must not be the machine's own address (port 23); otherwise
  medewid does not start (exit 2). Without a bootloader address a
  confirm, retry or rollback is refused with 409.
- **The stop timeout.** A stop of medewid (`systemctl stop`,
  `nixos-rebuild switch`, a reboot) waits for a running bootloader session; the session's own
  limit is 5 minutes. The module sets `TimeoutStopSec = "6min"` for
  that. Do not lower it: a cut transfer can leave a partly written
  image.
- **The network.** With `ipAddressAllow` set, the machine's address
  already covers port 2323.
- **A place for the backups.** Before the question, `medewictl settings apply`
  saves the plan's two dumps as an ordinary backup with the note
  `pre-apply-ID`. It writes them to `--out DIR`, or by default to
  `$MEDEWICTL_BACKUP_DIR`. `medewictl settings backup` takes the same default.
  Set it where `medewictl` runs:

  ```sh
  export MEDEWICTL_BACKUP_DIR=$HOME/backups/leva
  ```

  Without either, the dumps stay only in medewid:
  `medewictl settings apply --status --out DIR` saves them later.
- **The alert.** `medewi_apply_open` is 1 while an apply is open; add
  the alert `MedewidApplyOpen` from [Suggested alerts](#suggested-alerts).
  `medewi_applies_total{result}` counts the closed applies.

The API, all on the mTLS listener with the client-CA protection of
`POST /api/power`:

| Endpoint | Body | Reply |
| --- | --- | --- |
| `POST /api/apply/plan` | one flat JSON object `{"PATH": "VALUE"}`, both strings; `{}` for no change; `?allow_out_of_range=1` takes values outside their range | the plan: `id`, `changes` (each with `out_of_range`: the range it lies outside, or `""`), `allow_out_of_range`, `power`, `blind`, `expires` |
| `POST /api/apply/{id}/confirm` | `{}` | 202 `{"ok": true}`; the apply runs on in medewid |
| `POST /api/apply/{id}/retry` | `{}` | 202; open apply: sends the new image again |
| `POST /api/apply/{id}/rollback` | `{}` | 202; open apply: sends the old image |
| `POST /api/apply/close` | `{}` | the record, closed; `message` says what the machine holds |
| `GET /api/settings` | — (`?path=PREFIX` for one menu) | the settings an apply can set, read now (an `MCu` and an `MCm` dump, the plan's refusals; nothing kept): `settings`, a list of `path` and `value` in the menu's order, and `notes`, the entries left out |
| `GET /api/apply` | — | the current or last apply: state, changes, steps, result, findings; 404 `no apply` |
| `GET /api/apply/{id}/backup/mcu`, `…/mcm` | — | the plan's two dumps (license key inside) |

The plan's body is read with Go's standard JSON decoder: a key that
appears twice is not an error, the last one wins. A value that is not a
string gets 400. A wrong id gets 404 and does not name the right one. A
refused confirm, retry or rollback answers 409 with "the apply was not
started: …; nothing was sent", or with the refusal ("an apply is open; see:
medewictl settings apply --status", a brew is open, a program runs, the settings changed since the plan, no
bootloader address). `GET /api/status` carries the apply's id, state
and one line; the ops panel shows that line while an apply runs or is
open, on a coloured box: `Apply ID is open: LINE. See: medewictl settings apply
--status` (red), or `Apply ID is running: LINE` (yellow).

If medewid cannot read its apply record at start, it does not start;
the error names the apply record. See the runbook, "medewid does not
start: the apply record".
