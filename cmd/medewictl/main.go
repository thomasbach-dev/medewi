// Command medewictl is the command-line client for the medewid HTTP API.
package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/pflag"

	"github.com/thomasbach-dev/medewi/internal/cli"

	"github.com/thomasbach-dev/medewi/systime"
)

const requestTimeout = 60 * time.Second

// envBackupDir names the directory backup writes to when --out is not given.
const envBackupDir = "MEDEWICTL_BACKUP_DIR"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// config holds the connection settings; flags override the environment.
type config struct {
	url, cert, key, ca string
	insecure           bool
}

func (c *config) register(fs *pflag.FlagSet) {
	fs.StringVar(&c.url, "url", c.url, "medewid base URL (env MEDEWID_URL)")
	fs.StringVar(&c.cert, "cert", c.cert, "client certificate (env MEDEWICTL_CERT)")
	fs.StringVar(&c.key, "key", c.key, "client key (env MEDEWICTL_KEY)")
	fs.StringVar(&c.ca, "ca", c.ca, "CA file trusted for the server (env MEDEWICTL_CA)")
	fs.BoolVar(&c.insecure, "insecure", c.insecure, "plain HTTP without certificates, for a medewid run with --insecure-http (needs an http:// URL)")
}

func usage(w io.Writer) { writeBare(w) }

// oldNames maps the retired certificate variables to their new names.
var oldNames = [][2]string{
	{"MEDEWID_CTL_CERT", "MEDEWICTL_CERT"},
	{"MEDEWID_CTL_KEY", "MEDEWICTL_KEY"},
	{"MEDEWID_CTL_CA", "MEDEWICTL_CA"},
}

// refuseOldNames fails when an old variable is set and its new name is not,
// so a stale environment is not silently ignored.
func refuseOldNames(getenv func(string) string) error {
	for _, p := range oldNames {
		if getenv(p[0]) != "" && getenv(p[1]) == "" {
			return fmt.Errorf("%s is now %s; rename it", p[0], p[1])
		}
	}
	return nil
}

// env is what the command takes from outside, so tests can replace it.
type env struct {
	stdout, stderr io.Writer
	stdin          io.Reader                          // for apply --json -
	stdoutTerminal bool                               // standard output is a terminal
	tty            func() (io.ReadWriteCloser, error) // opens /dev/tty
	pollEvery      time.Duration                      // apply: time between two polls
	now            func() time.Time
}

// run is the command with the real terminal and clock.
func run(args []string, stdout, stderr io.Writer) int {
	f, ok := stdout.(*os.File)
	return runEnv(args, env{
		stdout:         stdout,
		stderr:         stderr,
		stdin:          os.Stdin,
		stdoutTerminal: ok && cli.IsTerminal(f),
		tty: func() (io.ReadWriteCloser, error) {
			return os.OpenFile("/dev/tty", os.O_RDWR, 0)
		},
		pollEvery: time.Second,
		now:       time.Now,
	})
}

// isTerminal reports whether f is a character device, as a terminal is.

func runEnv(args []string, e env) int {
	if len(args) > 0 && args[0] == "__complete" { // hidden: the completion scripts call it
		return completeMain(args[1:], e)
	}
	stderr := e.stderr
	cfg := &config{
		url:  os.Getenv("MEDEWID_URL"),
		cert: os.Getenv("MEDEWICTL_CERT"),
		key:  os.Getenv("MEDEWICTL_KEY"),
		ca:   os.Getenv("MEDEWICTL_CA"),
	}
	fs := pflag.NewFlagSet("medewictl", pflag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.SetInterspersed(false) // "medewictl --url U status" stops at the subcommand
	fs.Usage = func() { usage(stderr) }
	cfg.register(fs)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			return 0
		}
		_, _ = fmt.Fprintf(stderr, "medewictl: %v\n", err)
		return 2
	}
	if err := refuseOldNames(os.Getenv); err != nil {
		_, _ = fmt.Fprintf(stderr, "medewictl: %v\n", err)
		return 2
	}
	rest := fs.Args()
	if len(rest) == 0 {
		usage(stderr)
		return 2
	}
	if hint, ok := movedHint(rest); ok {
		return usageErr(e, "%s", hint)
	}
	sub, rest := rest[0], rest[1:]
	if f, ok := recordCommands[sub]; ok {
		return f(cfg, rest, e)
	}
	_, _ = fmt.Fprintf(stderr, "medewictl: unknown subcommand %q\n", sub)
	usage(stderr)
	return 2
}

func (c *config) client() (*http.Client, error) {
	plain := strings.HasPrefix(c.url, "http://")
	switch {
	case c.insecure && !plain:
		return nil, errors.New("--insecure needs an http:// URL")
	case c.insecure:
		return &http.Client{Timeout: requestTimeout}, nil
	case plain:
		return nil, errors.New("an http:// URL needs --insecure (medewid serves mTLS unless run with --insecure-http)")
	}
	if c.url == "" {
		return nil, errors.New("url is required (--url or MEDEWID_URL)")
	}
	if err := c.defaultFiles(); err != nil {
		return nil, err
	}
	pair, err := tls.LoadX509KeyPair(c.cert, c.key)
	if err != nil {
		return nil, fmt.Errorf("client certificate: %w", err)
	}
	pemBytes, err := os.ReadFile(c.ca)
	if err != nil {
		return nil, fmt.Errorf("ca file: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemBytes) {
		return nil, fmt.Errorf("ca file %s: no certificates found", c.ca)
	}
	return &http.Client{
		Timeout: requestTimeout,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{pair},
			RootCAs:      pool,
		}},
	}, nil
}

// defaultFiles fills an unset cert, key or ca from the user's config
// directory: client.crt, client.key and ca.crt in $XDG_CONFIG_HOME/medewi
// (~/.config/medewi).
func (c *config) defaultFiles() error {
	if c.cert != "" && c.key != "" && c.ca != "" {
		return nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return fmt.Errorf("cert, key and ca unset and no default directory: %w", err)
	}
	dir := filepath.Join(base, "medewi")
	for _, f := range []struct {
		v    *string
		name string
	}{{&c.cert, "client.crt"}, {&c.key, "client.key"}, {&c.ca, "ca.crt"}} {
		if *f.v == "" {
			*f.v = filepath.Join(dir, f.name)
		}
	}
	return nil
}

// do performs a request and returns the status and fully read body.
func do(client *http.Client, req *http.Request) (*http.Response, []byte, error) {
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, err
	}
	return resp, body, nil
}

func get(client *http.Client, url string) (*http.Response, []byte, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, nil, err
	}
	return do(client, req)
}

// postJSON posts v as JSON. "<", ">" and "&" stay as they are, so a text
// full of them does not grow sixfold against medewid's 1 KiB body limit.
func postJSON(client *http.Client, url string, v any) (*http.Response, []byte, error) {
	return sendJSON(client, http.MethodPost, url, v)
}

// putJSON is postJSON with PUT.
func putJSON(client *http.Client, url string, v any) (*http.Response, []byte, error) {
	return sendJSON(client, http.MethodPut, url, v)
}

func sendJSON(client *http.Client, method, url string, v any) (*http.Response, []byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, nil, err
	}
	req, err := http.NewRequest(method, url, bytes.NewReader(bytes.TrimSuffix(b.Bytes(), []byte("\n"))))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return do(client, req)
}

// backupName is TIMESTAMP_FIRMWARE[_NOTE].EXT with the timestamp in UTC. The
// firmware part never contains "_" (unsafe characters become "-"); the note
// keeps "_" and maps unsafe characters to it.
func backupName(t time.Time, firmware, note, ext string) string {
	fw := safeName(firmware, '-')
	if strings.Trim(fw, ".") == "" {
		fw = "unknown"
	}
	name := t.UTC().Format("2006-01-02T150405Z") + "_" + fw
	if note != "" {
		name += "_" + safeName(note, '_')
	}
	return name + "." + ext
}

// safeName keeps letters, digits, "." and "-" and replaces every other
// character, "_" included, with repl, so s is usable as a file-name
// component. With repl "_" that keeps "_" as it is.
func safeName(s string, repl rune) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-':
			return r
		case r == '_' && repl == '_':
			return r
		}
		return repl
	}, s)
}

// writeAtomic writes data to path via a temp file in the same directory and a
// rename; the temp file is removed on any failure.
func writeAtomic(path string, data []byte) (err error) {
	f, err := os.CreateTemp(filepath.Dir(path), ".medewictl-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(tmp)
		}
	}()
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// releaseUntil resolves the --until argument to an absolute time in the
// future. Spans need a sign ("+1h30min"): a bare span is not a timestamp.
func releaseUntil(s string, now time.Time) (time.Time, error) {
	t, err := systime.ParseTimestamp(s, now, time.Local)
	if err != nil {
		return time.Time{}, fmt.Errorf("bad --until %q: want a time such as +1h30min, 15:00 or 2026-11-10 15:00 (%v)", s, err)
	}
	if !t.After(now) {
		return time.Time{}, fmt.Errorf("--until must be in the future, %q is %s", s, t.Format(time.DateTime))
	}
	return t, nil
}
