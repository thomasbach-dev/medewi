// Command medewid is the always-on medewi daemon: it owns the connection to
// the machine, records brews, and serves the HTTP API, the ops panel and
// Prometheus metrics over mutual TLS, plus a plaintext /healthz listener.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/spf13/pflag"

	"github.com/thomasbach-dev/medewi/internal/cli"

	"github.com/thomasbach-dev/medewi/brew"
	"github.com/thomasbach-dev/medewi/daemon"
	"github.com/thomasbach-dev/medewi/leva"
	"github.com/thomasbach-dev/medewi/rawlog"
	"github.com/thomasbach-dev/medewi/restore"
	"github.com/thomasbach-dev/medewi/store"
	"github.com/thomasbach-dev/medewi/systime"
	"github.com/thomasbach-dev/medewi/watch"
)

const (
	defaultDB     = "/var/lib/medewid/medewi.db"
	defaultListen = ":8443"
	defaultHealth = "127.0.0.1:9114"

	defaultRawRetention = 168 * time.Hour
	defaultRawMaxMB     = 256
	maxRawMaxMB         = 1 << 20 // 1 TiB; larger values would overflow the byte count

	// The display shows READY for about 10 s and programs only there; see
	// docs/design/2026-11-05-display-sampling.md.
	defaultDisplayEvery = 5 * time.Second
	defaultDisplayFor   = 500 * time.Millisecond
	// maxDisplayFor keeps a sample below the brew recorder's 2 s
	// thresholds; reports pause meanwhile.
	maxDisplayFor = 2 * time.Second

	// A cold boiler reaches its setpoint in 3–4 min; the cap bounds how
	// much of that heat-up a late reconnect misses (issue #66).
	defaultReconnectMax = 10 * time.Second
	minReconnectMax     = time.Second // the daemon's first reconnect delay
	defaultWifiEvery    = 5 * time.Minute
	minWifiEvery        = 10 * time.Second // each poll adds a line to the chip's small debug log

	shutdownTimeout = 5 * time.Second
)

// rawDefault is the raw traffic log directory when none is configured; a
// variable so tests can point it somewhere unusable.
var rawDefault = "/var/lib/medewid/raw"

// settle is the daemon's settle time after the machine's banner; zero
// means the daemon's default. Tests shorten it.
var settle time.Duration

func main() {
	// SIGHUP too: a closed terminal must still stop the stream with "MC ".
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	code := run(os.Args[1:], os.Stderr, nil, ctx.Done())
	stop()
	os.Exit(code)
}

// boundAddrs are the addresses run's listeners are bound to, which differ
// from the flags when a port is 0.
type boundAddrs struct{ api, health string }

// run parses args, starts the daemon and its listeners and serves until done
// is closed, then shuts down and returns the exit code (0 ok, 1 runtime
// error, 2 usage or configuration error). ready, if non-nil, receives the
// bound addresses of the main and the health listener once they serve; it
// must be buffered or read promptly. done must be non-nil. Flags override
// environment variables.
func run(args []string, stderr io.Writer, ready chan<- boundAddrs, done <-chan struct{}) int {
	fset := pflag.NewFlagSet("medewid", pflag.ContinueOnError)
	fset.SetOutput(stderr)
	machine := fset.String("machine", cli.Env("", "MEDEWID_MACHINE_ADDR", "MEDEWI_MACHINE_ADDR"), "machine command address host:port (env MEDEWID_MACHINE_ADDR, MEDEWI_MACHINE_ADDR)")
	xmlPath := fset.String("xml", cli.Env("", "MEDEWID_XML_PATH", "MEDEWI_XML_PATH"), "vendor status-monitor XML path (env MEDEWID_XML_PATH, MEDEWI_XML_PATH)")
	bootloader := fset.String("bootloader", os.Getenv("MEDEWID_BOOTLOADER_ADDR"), "the machine's bootloader address host:port, for an apply (default: the machine's host, port 2323) (env MEDEWID_BOOTLOADER_ADDR)")
	dbPath := fset.String("db", cli.Env(defaultDB, "MEDEWID_DB"), "SQLite database path (env MEDEWID_DB)")
	listen := fset.String("listen", cli.Env(defaultListen, "MEDEWID_LISTEN"), "API listen address (env MEDEWID_LISTEN)")
	certFile := fset.String("tls-cert", os.Getenv("MEDEWID_TLS_CERT"), "server certificate PEM (env MEDEWID_TLS_CERT)")
	keyFile := fset.String("tls-key", os.Getenv("MEDEWID_TLS_KEY"), "server key PEM (env MEDEWID_TLS_KEY)")
	caFile := fset.String("tls-client-ca", os.Getenv("MEDEWID_TLS_CLIENT_CA"), "client CA PEM (env MEDEWID_TLS_CLIENT_CA)")
	metricsCAFile := fset.String("tls-metrics-ca", os.Getenv("MEDEWID_TLS_METRICS_CA"), "CA PEM whose client certificates may only scrape /metrics (env MEDEWID_TLS_METRICS_CA)")
	health := fset.String("health-addr", cli.Env(defaultHealth, "MEDEWID_HEALTH_ADDR"), "plaintext /healthz listen address (env MEDEWID_HEALTH_ADDR)")
	eventExec := fset.String("event-exec", os.Getenv("MEDEWID_EVENT_EXEC"), "shell command run per detector event (env MEDEWID_EVENT_EXEC)")
	rawDir := fset.String("raw-dir", cli.Env(rawDefault, "MEDEWID_RAW_DIR"), "raw traffic log directory (env MEDEWID_RAW_DIR)")
	rawRetention := defaultRawRetention
	fset.Var(systime.NewSpan(&rawRetention), "raw-retention", "raw traffic log retention, 0 disables it (env MEDEWID_RAW_RETENTION)")
	rawMaxMB := fset.Int64("raw-max-mb", defaultRawMaxMB, "raw traffic log size cap in MiB (env MEDEWID_RAW_MAX_MB)")
	displayEvery := defaultDisplayEvery
	fset.Var(systime.NewSpan(&displayEvery), "display-every", "sample the machine's display this often, not during a shot or flush; 0 disables it (env MEDEWID_DISPLAY_EVERY)")
	displayFor := defaultDisplayFor
	fset.Var(systime.NewSpan(&displayFor), "display-for", "length of one display sample (env MEDEWID_DISPLAY_FOR)")
	reconnectMax := defaultReconnectMax
	fset.Var(systime.NewSpan(&reconnectMax), "reconnect-max", "cap of the reconnect backoff, how late a power-on is noticed at worst (env MEDEWID_RECONNECT_MAX)")
	wifiEvery := defaultWifiEvery
	fset.Var(systime.NewSpan(&wifiEvery), "wifi-every", "read the signal strength from the Wifi chip's web interface (GET /mqtt) this often, at least 10s; 0 disables it (env MEDEWID_WIFI_EVERY)")
	wifiFlag := fset.String("wifi-addr", os.Getenv("MEDEWID_WIFI_ADDR"), "the Wifi chip's web interface host:port (default: the machine's host, port 80) (env MEDEWID_WIFI_ADDR)")
	logFlavour := fset.String("log-flavour", cli.Env("text", "MEDEWID_LOG_FLAVOUR"), "log format: text, or systemd (no timestamps, syslog priority prefixes) (env MEDEWID_LOG_FLAVOUR)")
	insecure := fset.Bool("insecure-http", false, "serve the API without TLS")
	exit := func(code int, format string, a ...any) int {
		_, _ = fmt.Fprintf(stderr, "medewid: "+format+"\n", a...)
		return code
	}
	// Environment defaults for the numbers; a bad value is a usage error
	// like a bad flag. Flags parsed below override them.
	for name, d := range map[string]*time.Duration{
		"MEDEWID_RAW_RETENTION": &rawRetention,
		"MEDEWID_DISPLAY_EVERY": &displayEvery,
		"MEDEWID_DISPLAY_FOR":   &displayFor,
		"MEDEWID_RECONNECT_MAX": &reconnectMax,
		"MEDEWID_WIFI_EVERY":    &wifiEvery,
	} {
		if v := os.Getenv(name); v != "" {
			p, err := systime.ParseSpan(v)
			if err != nil {
				return exit(2, "%s: %v", name, err)
			}
			*d = p
		}
	}
	if v := os.Getenv("MEDEWID_RAW_MAX_MB"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return exit(2, "MEDEWID_RAW_MAX_MB: %v", err)
		}
		*rawMaxMB = n
	}
	if code, done := cli.Parse("medewid", fset, args, stderr); done {
		return code
	}
	rawExplicit := os.Getenv("MEDEWID_RAW_DIR") != ""
	fset.Visit(func(f *pflag.Flag) {
		if f.Name == "raw-dir" {
			rawExplicit = true
		}
	})
	if *machine == "" {
		return exit(2, "--machine (or MEDEWID_MACHINE_ADDR / MEDEWI_MACHINE_ADDR) is required")
	}
	if *xmlPath == "" {
		return exit(2, "--xml (or MEDEWID_XML_PATH / MEDEWI_XML_PATH) is required")
	}
	blAddr, err := bootloaderAddr(*machine, *bootloader)
	if err != nil {
		return exit(2, "%v", err)
	}
	if !logFlavours[*logFlavour] {
		return exit(2, "--log-flavour must be text or systemd, not %q", *logFlavour)
	}
	if rawRetention < 0 {
		return exit(2, "--raw-retention must not be negative")
	}
	if *rawMaxMB <= 0 || *rawMaxMB > maxRawMaxMB {
		return exit(2, "--raw-max-mb must be between 1 and 1048576 (1 TiB)")
	}
	if displayEvery < 0 || (displayEvery > 0 && (displayFor <= 0 || displayFor >= displayEvery || displayFor > maxDisplayFor)) {
		return exit(2, "need --display-every 0 (off), or 0 < --display-for < --display-every and --display-for at most %v", maxDisplayFor)
	}
	if reconnectMax < minReconnectMax {
		return exit(2, "--reconnect-max must be at least %v", minReconnectMax)
	}
	if wifiEvery != 0 && wifiEvery < minWifiEvery {
		return exit(2, "--wifi-every must be 0 (off) or at least %v", minWifiEvery)
	}
	var wifi string // empty: not polled
	if wifiEvery > 0 {
		if wifi, err = wifiAddr(*machine, blAddr, *wifiFlag); err != nil {
			return exit(2, "%v", err)
		}
	}
	nTLS := 0
	for _, s := range []string{*certFile, *keyFile, *caFile} {
		if s != "" {
			nTLS++
		}
	}
	switch {
	case nTLS != 0 && nTLS != 3:
		return exit(2, "--tls-cert, --tls-key and --tls-client-ca must be set together")
	case nTLS == 0 && !*insecure:
		return exit(2, "refusing to serve without TLS (pass --insecure-http to override)")
	case nTLS == 3 && *insecure:
		return exit(2, "--insecure-http conflicts with the TLS settings")
	case nTLS == 0 && *metricsCAFile != "":
		return exit(2, "--tls-metrics-ca needs the TLS settings")
	}

	var tlsCfg *tls.Config
	var adminCAs []*x509.Certificate
	if nTLS == 3 {
		var err error
		if tlsCfg, adminCAs, err = loadTLS(*certFile, *keyFile, *caFile, *metricsCAFile); err != nil {
			return exit(1, "%v", err)
		}
	}
	spec, err := leva.LoadSpecFile(*xmlPath)
	if err != nil {
		return exit(1, "load spec: %v", err)
	}
	base := filepath.Base(*xmlPath)
	specName := strings.TrimSuffix(base, filepath.Ext(base))

	logger := slog.New(newLogHandler(*logFlavour, stderr, slog.LevelInfo))
	slog.SetDefault(logger)

	st, err := store.Open(*dbPath)
	if errors.Is(err, store.ErrOldSchema) {
		return exit(1, "%s holds a database of the old schema, which this version does not read.\n"+
			"medewid has not changed the file and will not delete it.\n"+
			"If an apply is open in it, close it first with the previous medewid version (medewictl settings apply --status shows it).\n"+
			"Then move the file away and start medewid again: it creates a new, empty database.", *dbPath)
	}
	if err != nil {
		return exit(1, "open store: %v", err)
	}
	defer func() {
		if err := st.Close(); err != nil {
			_, _ = fmt.Fprintf(stderr, "medewid: close store: %v\n", err)
		}
	}()

	// The raw log is opened after the store and closed after the daemon
	// stopped (defers run last-in first-out), so its sessions' partial lines
	// are flushed before the log shuts down.
	var raw *rawlog.Log
	if rawRetention > 0 {
		raw, err = rawlog.Open(rawlog.Config{
			Dir:       *rawDir,
			Retention: rawRetention,
			MaxBytes:  *rawMaxMB << 20,
		})
		switch {
		case err != nil && rawExplicit:
			return exit(1, "open raw traffic log: %v", err)
		case err != nil:
			logger.Warn("raw traffic log disabled", "dir", *rawDir, "err", err)
			raw = nil
		}
	}
	if raw != nil {
		defer func() {
			if err := raw.Close(); err != nil {
				_, _ = fmt.Fprintf(stderr, "medewid: close raw log: %v\n", err)
			}
		}()
	}

	mainLn, err := net.Listen("tcp", *listen)
	if err != nil {
		return exit(1, "listen: %v", err)
	}
	healthLn, err := net.Listen("tcp", *health)
	if err != nil {
		_ = mainLn.Close()
		return exit(1, "health listen: %v", err)
	}

	reg := prometheus.NewRegistry()
	// process_start_time_seconds makes restarts (counter resets) visible.
	reg.MustRegister(collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	if raw != nil {
		reg.MustRegister(
			prometheus.NewCounterFunc(prometheus.CounterOpts{
				Name: "medewi_rawlog_dropped_total",
				Help: "Raw-log events dropped because the queue was full.",
			}, func() float64 { return float64(raw.Dropped()) }),
			prometheus.NewCounterFunc(prometheus.CounterOpts{
				Name: "medewi_rawlog_write_errors_total",
				Help: "Raw-log write, flush or close errors.",
			}, func() float64 { return float64(raw.WriteErrors()) }),
			prometheus.NewCounterFunc(prometheus.CounterOpts{
				Name: "medewi_rawlog_redacted_lines_total",
				Help: "Received lines the raw log dropped by its allowlist (MCu/MCm replies, unsolicited lines).",
			}, func() float64 { return float64(raw.Redacted()) }),
			prometheus.NewGaugeFunc(prometheus.GaugeOpts{
				Name: "medewi_rawlog_bytes",
				Help: "Raw-log directory size after the last prune (at start and at each new file).",
			}, func() float64 { return float64(raw.Bytes()) }),
		)
	}
	d := daemon.New(daemon.Config{
		Addr:           *machine,
		BootloaderAddr: blAddr,
		Settle:         settle,
		Spec:           spec,
		SpecName:       specName,
		Store:          st,
		Brew:           brew.DefaultConfig(),
		Watch:          watch.DefaultConfig(),
		EventExec:      *eventExec,
		Registry:       reg,
		Raw:            raw,
		DisplayEvery:   displayEvery,
		DisplayFor:     displayFor,
		BackoffMax:     reconnectMax,
		WifiAddr:       wifi,
		WifiEvery:      wifiEvery,
	})

	handler := daemon.NewHandler(d, promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
	if *metricsCAFile != "" {
		handler = metricsOnlyUnlessAdmin(handler, adminCAs)
	}
	mainSrv := &http.Server{
		Handler:           handler,
		TLSConfig:         tlsCfg,
		ReadHeaderTimeout: 10 * time.Second,
	}
	healthMux := http.NewServeMux()
	healthMux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok\n")
	})
	healthSrv := &http.Server{Handler: healthMux, ReadHeaderTimeout: 10 * time.Second}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var wg sync.WaitGroup
	runErr := make(chan error, 1)
	serveErr := make(chan error, 2)
	wg.Go(func() { runErr <- d.Run(ctx) })
	wg.Go(func() {
		var err error
		if tlsCfg != nil {
			err = mainSrv.ServeTLS(mainLn, "", "")
		} else {
			err = mainSrv.Serve(mainLn)
		}
		if !errors.Is(err, http.ErrServerClosed) {
			serveErr <- fmt.Errorf("serve: %w", err)
		}
	})
	wg.Go(func() {
		if err := healthSrv.Serve(healthLn); !errors.Is(err, http.ErrServerClosed) {
			serveErr <- fmt.Errorf("health serve: %w", err)
		}
	})
	logger.Info("medewid serving", "addr", mainLn.Addr().String(), "health", healthLn.Addr().String(), "tls", tlsCfg != nil, "spec", specName)
	if ready != nil {
		ready <- boundAddrs{api: mainLn.Addr().String(), health: healthLn.Addr().String()}
	}

	code := 0
	runDone := false
	select {
	case <-done:
	case err := <-serveErr:
		code = exit(1, "%v", err)
	case err := <-runErr:
		runDone = true
		code = exit(1, "daemon: %v", err)
	}

	// Drain HTTP first, then stop the daemon; the deferred raw-log and store
	// closes run last. shutdownTimeout bounds only the HTTP drain: Run
	// finishes a running bootloader transfer (up to 5 minutes) before it
	// returns, and main waits for it below without a bound. The unit's
	// TimeoutStopSec allows for that.
	sctx, scancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer scancel()
	for _, s := range []*http.Server{mainSrv, healthSrv} {
		if err := s.Shutdown(sctx); err != nil {
			_ = s.Close()
		}
	}
	cancel()
	if !runDone {
		if err := <-runErr; err != nil && code == 0 {
			code = exit(1, "daemon: %v", err)
		}
	}
	wg.Wait()
	return code
}

// bootloaderAddr checks --machine and --bootloader with
// restore.CheckAddrs, the rules levarestore uses too, and returns the
// bootloader address: the flag, or for none the machine's host with port
// 2323. A refusal names the flag.
func bootloaderAddr(machine, flag string) (string, error) {
	addr, err := restore.CheckAddrs(machine, flag)
	if ae := (*restore.AddrError)(nil); errors.As(err, &ae) {
		name := "--machine"
		if ae.Bootloader {
			name = "--bootloader"
		}
		return "", fmt.Errorf("%s %w", name, err)
	}
	return addr, err
}

// wifiAddr returns the address of the Wifi chip's web interface: explicit,
// or for none the machine's host with port 80. It refuses the ports of the
// serial line: an HTTP request sent there would be typed into the
// controller, and on the bootloader port it resets it. bootloader is the
// apply's address; machine and bootloader have passed bootloaderAddr.
func wifiAddr(machine, bootloader, explicit string) (string, error) {
	addr := explicit
	if addr == "" {
		host, _, err := net.SplitHostPort(machine)
		if err != nil {
			return "", fmt.Errorf("--wifi-addr: no default from --machine: %w", err)
		}
		addr = net.JoinHostPort(host, "80")
	}
	host, service, err := net.SplitHostPort(addr)
	if err != nil || host == "" {
		return "", fmt.Errorf("--wifi-addr %q: not host:port", addr)
	}
	port, err := net.LookupPort("tcp", service)
	if err != nil {
		return "", fmt.Errorf("--wifi-addr %q: %w", addr, err)
	}
	serial := []int{23, 2323}
	for _, a := range []string{machine, bootloader} {
		if _, s, err := net.SplitHostPort(a); err == nil {
			if p, err := net.LookupPort("tcp", s); err == nil {
				serial = append(serial, p)
			}
		}
	}
	if slices.Contains(serial, port) {
		return "", fmt.Errorf("--wifi-addr %q: port %d belongs to the serial line, where an HTTP request would type into the controller or reset it (--wifi-every 0 turns the polling off)", addr, port)
	}
	return addr, nil
}

// loadTLS builds the server config: TLS 1.3 and a verified client
// certificate that chains to the client CA or, if metricsCAFile is set, to
// the metrics CA. It returns the client CA's certificates: chains anchored
// there are admins.
func loadTLS(certFile, keyFile, caFile, metricsCAFile string) (*tls.Config, []*x509.Certificate, error) {
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, nil, fmt.Errorf("load server key pair: %w", err)
	}
	admins, err := readCAs(caFile)
	if err != nil {
		return nil, nil, fmt.Errorf("client CA: %w", err)
	}
	pool := x509.NewCertPool()
	for _, c := range admins {
		pool.AddCert(c)
	}
	if metricsCAFile != "" {
		metrics, err := readCAs(metricsCAFile)
		if err != nil {
			return nil, nil, fmt.Errorf("metrics CA: %w", err)
		}
		if nested(admins, metrics) || nested(metrics, admins) {
			return nil, nil, errors.New("the metrics CA and the client CA must be separate roots: one signs the other")
		}
		for _, c := range metrics {
			pool.AddCert(c)
		}
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    pool,
	}, admins, nil
}

// nested reports whether a certificate in inner, other than one also in
// outer, chains to outer. Such a nesting would let a client pick its role:
// a chain sent with the intermediate ends in outer, one without it in
// inner. The same certificate in both files is allowed; it is an admin.
func nested(outer, inner []*x509.Certificate) bool {
	roots, rest := x509.NewCertPool(), x509.NewCertPool()
	for _, c := range outer {
		roots.AddCert(c)
	}
	for _, c := range inner {
		rest.AddCert(c)
	}
	opts := x509.VerifyOptions{Roots: roots, Intermediates: rest, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}}
	for _, c := range inner {
		if slices.ContainsFunc(outer, c.Equal) {
			continue
		}
		if _, err := c.Verify(opts); err == nil {
			return true
		}
	}
	return false
}

// readCAs parses every certificate in the PEM file name.
func readCAs(name string) ([]*x509.Certificate, error) {
	data, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	var certs []*x509.Certificate
	for {
		var b *pem.Block
		if b, data = pem.Decode(data); b == nil {
			break
		}
		if b.Type != "CERTIFICATE" {
			continue
		}
		c, err := x509.ParseCertificate(b.Bytes)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		certs = append(certs, c)
	}
	if len(certs) == 0 {
		return nil, fmt.Errorf("%s: no certificates found", name)
	}
	return certs, nil
}

// metricsOnlyUnlessAdmin lets a client whose certificate chain is anchored
// in one of admins through to next; every other client may only
// GET /metrics and gets 403 otherwise.
func metricsOnlyUnlessAdmin(next http.Handler, admins []*x509.Certificate) http.Handler {
	isAdmin := func(r *http.Request) bool {
		if r.TLS == nil {
			return false
		}
		for _, chain := range r.TLS.VerifiedChains {
			anchor := chain[len(chain)-1]
			for _, a := range admins {
				if anchor.Equal(a) {
					return true
				}
			}
		}
		return false
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isAdmin(r) || (r.Method == http.MethodGet && r.URL.Path == "/metrics") {
			next.ServeHTTP(w, r)
			return
		}
		http.Error(w, "forbidden: metrics-only certificate", http.StatusForbidden)
	})
}
