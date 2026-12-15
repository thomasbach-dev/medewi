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

func usage(w io.Writer) {
	_, _ = fmt.Fprintln(w, `usage: medewictl [--url U] [--cert F] [--key F] [--ca F] [--insecure] <subcommand>

  status
  power active|eco|standby
  mark TEXT...              note TEXT in medewid's raw traffic log
  note ID TEXT...           set the note of brew ID (one line, at most 200
                             bytes; ID as in status' last_brew)
  note --clear ID           remove the note of brew ID
  backup [--out DIR|-] [--note TEXT]
                             save MCu and MCm; --out defaults to
                             $MEDEWICTL_BACKUP_DIR; --note TEXT is appended to both
                             file names (letters, digits, . - _ kept, others
                             become _)
  settings [--path PREFIX]   the settings an apply can set, read from the
                             machine now (an MCu and an MCm dump, like
                             backup: seconds on the line; it writes nothing),
                             printed as the JSON object apply --json takes,
                             one setting per line; applied unedited, every
                             line is "already set"; --path keeps one menu
  release [--until TIME]     free the machine (default +1h; e.g. +1h30min, 15:00)
  reclaim                    take it back now
  apply --set 'PATH=VALUE' [--set ...] [--dry-run [--format json]] [--out DIR]
  apply --json FILE [--dry-run [--format json]] [--out DIR]
                             change settings: shows the plan and its cost,
                             saves a backup (--out, default
                             $MEDEWICTL_BACKUP_DIR), asks on the terminal;
                             FILE (- for stdin) is one JSON object of strings,
                             {"PATH": "VALUE"}; a key given twice: the last wins;
                             settings writes one with every setting
                             --allow-out-of-range takes a value outside the
                             range the menu offers, marked in the plan
  apply --confirm ID [--yes] confirm a plan (--yes: the barista said yes to it);
                             prints the plan first, then asks or (--yes) goes on
  apply --retry ID [--yes]   open apply: send the new settings again
  apply --rollback ID [--yes]
                             open apply: send the old settings
  apply --close              close an open apply without a restore
  apply --status [--out DIR] show the current or last apply; with --out,
                             save its pre-apply backup: the settings from
                             before the apply, not a new read of the machine

  roaster list
  roaster add NAME [--location CITY] [--website URL] [--notes TEXT]
  roaster set ID [--name NAME] [--location CITY] [--website URL] [--notes TEXT]
  coffee list
  coffee add NAME [--roaster ID] [--roasted DATE] [--frozen DATE] [--notes TEXT]
  coffee set ID [--name NAME] [--roaster ID|none] [--roasted DATE|none]
                [--frozen DATE|none] [--notes TEXT]
  drink list
  drink add NAME
  drink rename ID NAME       the inventory records; set changes only the
                             fields given; DATE is 2026-11-24, today, ...
  batch list [--all]
  batch open COFFEE_ID [--opened DATE]
  batch portion ID --grams-in G --basket TEXT --doses N [--frozen DATE]
  batch set ID [--opened DATE] [--grams-in G] [--basket TEXT] [--doses N]
               [--frozen DATE]
  batch correct ID --by=N    add N (may be negative) to the correction
  batch finish ID
  batch reopen ID            a batch is one portioning of a coffee; --opened and
                             --frozen take a DATE too
                             add and open print the new record; its id is the
                             first #N on the first line
  recipe [list] [--all]
  recipe add --batch ID --drink ID --temp C --grind TEXT --out G
             --profile ID [--dose NAME] [--dose-ml ML] [--note TEXT]
  recipe set ID [--temp C] [--grind TEXT] [--out G] [--dose NAME]
             [--dose-ml ML|none] [--profile ID] [--note TEXT]
                             adds a version; without --profile it keeps the
                             current version's profile
  recipe show ID             the versions, newest first
  recipe default ID|none     the recipe a new shot links to
  recipe next ID|none        the recipe of the next shot, for 30 minutes
  recipe describe ID TEXT    one line on how the drink tastes, for the
                             panel; "" clears it

  brews [--since T] [--until T] [--limit N]
                             the newest brews (default 20) with their recipe
  brew show ID               one brew, with what it reported and a
                             levalog -s/-u line (UTC) for its raw log
  brew points ID [--every SPAN]
                             the brew's curve, one row per stored sample:
                             run time from pump start (s), pressure and its
                             setpoint (bar), flow (ml/s), volume (ml; - above
                             999 ml), flow-meter ticks, temperature and its
                             setpoint (°C), heat (%); - is not known. --every
                             (e.g. 0.5s): one row per bucket of run time,
                             each value the last one in it, as levalog
                             events --every; json is the array of points
  brew move ID (--to RECIPE | --suggested | --none)
  brew weigh ID [--in G|none] [--out G|none]
                             the one not given is kept
  brew drop-suggestion ID    a shot links once, when it ends; only brew move
                             changes it later

  export [--coffee ID | --batch ID | --recipe ID] [--since T] [--until T]
         [--curve] [--output FILE]
                             coffees, recipes with every version, their shots
                             and profiles as one JSON document, for an agent;
                             --since/--until limit the shots

  machine read               read the machine's profiles and doses now
  machine show               the last read; STALE when the machine has moved on
  machine history [--limit N]
                             one line per read, newest first
  profile [list] [--all]     the profile library (--all: with archived ones)
  profile show ID            the points, the lineage, the slots that hold it
  profile set ID [--name TEXT] [--made-from ID|none]
  profile archive ID
  profile unarchive ID       a profile is never changed or deleted; only its
                             name, its "made from" and its archive mark are

  maintenance [last]         the last time each kind was done, never if not
  maintenance list [--kind KIND] [--since T] [--until T] [--limit N]
                             the log, newest first (default 20)
  maintenance add KIND [--at TIME] [--note TEXT]
                             enter what was done (--at default: now)
  maintenance set ID [--kind KIND] [--at TIME] [--note TEXT]
  maintenance remove ID      correct an entry, or delete a wrong one
                             KIND is backflush-water, backflush-detergent,
                             descale, group-gasket, shower-screen or
                             water-filter

  --format json, after the action, on every command that prints a record
  or a list (not on power, mark, note, release, reclaim, backup, export,
  settings, recipe default|next, apply --confirm|--retry|--rollback|--close):
  one JSON document on stdout, in two-space indent, with the daemon's own
  field names; an object for one record, an array for a list ([] when
  empty); text stays the default. A failed command prints no document,
  only its error on stderr. The shapes: recipe show is the recipe with a
  "versions" array; recipe add|set and batch finish carry the daemon's
  "warnings" or "cleared"; machine read is {"read", "changed"} and
  machine show {"read", "stale", "stale_label", "last_refusal"};
  profile list and machine history are the arrays of profiles and reads;
  brew points is the array of points (with --every, of buckets);
  apply --dry-run is the plan and apply --status the apply (null if none).
  In apply, --json FILE is the plan's input, --format json the output.
  Every record has an "id": ID=$(medewictl batch open 3 --format json | jq .id)

  e.g. medewictl apply --out ~/backups --set 'PID 1/Eco=79'
       medewictl apply --dry-run --set 'PID 1/Eco=79'
       medewictl settings > settings.json   # edit it, then:
       medewictl apply --json settings.json

  PATH is a setting's path as levabak show prints it. Take a backup
  and list it:
       medewictl backup --out DIR
       levabak show --path 'PID 1/' DIR    # the settings of one menu, with their paths
  Some names appear in more than one menu; the unit tells them apart
  (minutes, degrees).
  To check a plan's paths and values offline, with no image written:
       levabak write --check --newest --set 'PATH=VALUE' DIR   # levabak write --help
  VALUE is a number as levabak show prints it; the unit may be left out
  (50 or 50min); - means "not set" where the setting has that.
  Some words stand for their number (End: STOP; see levabak write --help);
  a switch takes on and off (Profiles/Execute PI=off), not the MCu's /.
  Times take minutes and seconds (03m:30s, 3:30, 00m:02.5s) or seconds (2.5s);
  a pump power is a phase angle (88 or 88°), not a flow rate; a
  Ramp & Soak target is PID, -, an output (40%) or a setpoint (105.0°).
  medewictl settings writes the menu's forms (00m:02.5s, SUSTAIN, on, -),
  and the plan shows old and new values that way (SUSTAIN (1), on, -).
  The warm-up flushes and the Ramp & Soak points stay as the menu keeps
  them: active ones first, sorted by time; a plan that breaks that order
  is refused (set Duration 0 to switch a flush off).
  A value that would change the entry to one outside the range the menu
  offers is refused, where the layout knows one (levabak layout, column
  range); setting the value the machine already holds is no change. With --allow-out-of-range
  the plan takes it, marks its line OUT OF RANGE and warns: how the
  firmware treats it is not known. It lifts the range check only, and
  only for the plan it is given with; a retry or rollback sends the
  stored image as it is.

Defaults come from $MEDEWID_URL (e.g. https://brewhost:8443),
$MEDEWICTL_CERT, $MEDEWICTL_KEY and $MEDEWICTL_CA; unset cert,
key and ca fall back to client.crt, client.key and ca.crt in
$XDG_CONFIG_HOME/medewi (~/.config/medewi).
--insecure talks plain HTTP to a medewid started with --insecure-http
(e.g. --url http://127.0.0.1:8080); it never skips certificate checks.`)
}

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
