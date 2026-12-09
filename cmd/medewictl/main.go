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
	"strconv"
	"strings"
	"time"

	"github.com/spf13/pflag"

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
  release [--until TIME]     free the machine (default +1h; e.g. +1h30min, 15:00)
  reclaim                    take it back now
  apply --set 'PATH=VALUE' [--set ...] [--dry-run] [--out DIR]
  apply --json FILE [--dry-run] [--out DIR]
                             change settings: shows the plan and its cost,
                             saves a backup (--out, default
                             $MEDEWICTL_BACKUP_DIR), asks on the terminal;
                             FILE (- for stdin) is one JSON object of strings,
                             {"PATH": "VALUE"}; a key given twice: the last wins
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
  brew show ID               one brew, with what it reported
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

  e.g. medewictl apply --out ~/backups --set 'PID 1/Eco=79'
       medewictl apply --dry-run --set 'PID 1/Eco=79'

  PATH is a setting's path as levabak show prints it. Take a backup
  and list it:
       medewictl backup --out DIR
       levabak show --path 'PID 1/' DIR    # the settings of one menu, with their paths
  Some names appear in more than one menu; the unit tells them apart
  (minutes, degrees).
  VALUE is a number as levabak show prints it; the unit may be left out
  (50 or 50min); - means "not set" where the setting has that.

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
		stdoutTerminal: ok && isTerminal(f),
		tty: func() (io.ReadWriteCloser, error) {
			return os.OpenFile("/dev/tty", os.O_RDWR, 0)
		},
		pollEvery: time.Second,
		now:       time.Now,
	})
}

// isTerminal reports whether f is a character device, as a terminal is.
func isTerminal(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

func runEnv(args []string, e env) int {
	stdout, stderr := e.stdout, e.stderr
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
	if sub == "apply" {
		return applyMain(cfg, rest, e)
	}
	if f, ok := recordCommands[sub]; ok {
		return f(cfg, rest, e)
	}
	sfs := pflag.NewFlagSet(sub, pflag.ContinueOnError)
	sfs.SetOutput(stderr)
	sfs.SetInterspersed(false) // mark TEXT... keeps dashes in its text
	cfg.register(sfs)
	var outDir, note string
	if sub == "backup" {
		sfs.StringVar(&outDir, "out", "", "output directory, or - for stdout (env "+envBackupDir+")")
		sfs.StringVar(&note, "note", "", "text appended to the file names (unsafe characters become _)")
	}
	var clearNote bool
	if sub == "note" {
		sfs.BoolVar(&clearNote, "clear", false, "remove the note instead of setting one")
	}
	untilArg := "+1h"
	if sub == "release" {
		sfs.StringVar(&untilArg, "until", untilArg, "release until this time: +SPAN (e.g. +1h30min), HH:MM or a date")
	}
	switch sub {
	case "status", "power", "mark", "note", "backup", "release", "reclaim":
	default:
		_, _ = fmt.Fprintf(stderr, "medewictl: unknown subcommand %q\n", sub)
		usage(stderr)
		return 2
	}
	if err := sfs.Parse(rest); err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			return 0
		}
		_, _ = fmt.Fprintf(stderr, "medewictl: %v\n", err)
		return 2
	}
	rest = sfs.Args()

	var state, text string
	var brewID int64
	var until time.Time
	switch sub {
	case "release":
		if len(rest) != 0 {
			usage(stderr)
			return 2
		}
		var err error
		if until, err = releaseUntil(untilArg, time.Now()); err != nil {
			_, _ = fmt.Fprintf(stderr, "medewictl: %v\n", err)
			return 2
		}
	case "status", "reclaim":
		if len(rest) != 0 {
			usage(stderr)
			return 2
		}
	case "power":
		if len(rest) != 1 || (rest[0] != "active" && rest[0] != "eco" && rest[0] != "standby") {
			_, _ = fmt.Fprintln(stderr, "medewictl: power needs one of active, eco, standby")
			return 2
		}
		state = rest[0]
	case "mark":
		if text = strings.Join(rest, " "); text == "" {
			_, _ = fmt.Fprintln(stderr, "medewictl: mark needs a text")
			return 2
		}
	case "note":
		var err error
		if brewID, text, err = noteArgs(rest, clearNote); err != nil {
			_, _ = fmt.Fprintf(stderr, "medewictl: %v\n", err)
			return 2
		}
	case "backup":
		if outDir == "" {
			outDir = os.Getenv(envBackupDir)
		}
		if len(rest) != 0 || outDir == "" {
			_, _ = fmt.Fprintln(stderr, "medewictl: backup needs --out DIR (or --out -), or "+envBackupDir)
			return 2
		}
		if note != "" && strings.Trim(safeName(note, '_'), "._") == "" {
			_, _ = fmt.Fprintln(stderr, "medewictl: --note: nothing usable left")
			return 2
		}
	}

	client, err := cfg.client()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "medewictl: %v\n", err)
		return 2
	}
	base := strings.TrimRight(cfg.url, "/")

	switch sub {
	case "status":
		return cmdStatus(client, base, stdout, stderr)
	case "power":
		return cmdPower(client, base, state, stdout, stderr)
	case "mark":
		return cmdMark(client, base, text, stderr)
	case "note":
		return cmdNote(client, base, brewID, text, stdout, stderr)
	case "release":
		return cmdRelease(client, base, until, stdout, stderr)
	case "reclaim":
		return cmdReclaim(client, base, stdout, stderr)
	default:
		return cmdBackup(client, base, outDir, note, stdout, stderr)
	}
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

func cmdStatus(client *http.Client, base string, stdout, stderr io.Writer) int {
	resp, body, err := get(client, base+"/api/status")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "medewictl: %v\n", err)
		return 1
	}
	if resp.StatusCode != http.StatusOK {
		_, _ = fmt.Fprintf(stderr, "medewictl: status: %s: %s\n", resp.Status, bytes.TrimSpace(body))
		return 1
	}
	var s struct {
		Connected     bool       `json:"connected"`
		SpecOK        bool       `json:"spec_ok"`
		Ready         bool       `json:"ready"`
		MachineReady  bool       `json:"machine_ready"`
		BrewOpen      bool       `json:"brew_open"`
		ReleasedUntil *time.Time `json:"released_until"`
		Power         string     `json:"power"`
		Firmware      string     `json:"firmware"`
		Temp          *float64   `json:"temp"`
		Setpoint      *float64   `json:"setpoint"`
		Display       *struct {
			Rows []string `json:"rows"`
		} `json:"display"`
		LastBrew *struct {
			ID        int64    `json:"id"`
			StartedAt string   `json:"started_at"`
			Kind      string   `json:"kind"`
			DurationS float64  `json:"duration_s"`
			PeakBar   float64  `json:"peak_bar"`
			VolumeML  *float64 `json:"volume_ml"`
			Notes     string   `json:"notes"`
			Link      string   `json:"link"`
		} `json:"last_brew"`
		Apply *struct {
			ID      string `json:"id"`
			State   string `json:"state"`
			Message string `json:"message"`
		} `json:"apply"`
		ReadStale  bool   `json:"machine_read_stale"`
		StaleLabel string `json:"stale_label"`
	}
	if err := json.Unmarshal(body, &s); err != nil {
		_, _ = fmt.Fprintf(stderr, "medewictl: decode status: %v\n", err)
		return 1
	}
	num := func(f *float64) string {
		if f == nil {
			return "unknown"
		}
		return fmt.Sprintf("%g", *f)
	}
	str := func(v string) string {
		if v == "" {
			return "unknown"
		}
		return v
	}
	released := "none"
	if s.ReleasedUntil != nil {
		released = s.ReleasedUntil.Local().Format(time.DateTime)
	}
	last := "none"
	if b := s.LastBrew; b != nil {
		last = fmt.Sprintf("id=%d kind=%s started=%s duration_s=%g peak_bar=%g volume_ml=%s",
			b.ID, b.Kind, b.StartedAt, b.DurationS, b.PeakBar, num(b.VolumeML))
		switch { // a flush belongs to no recipe
		case b.Link != "":
			last += " link=" + b.Link
		case b.Kind != "flush":
			last += " link=none"
		}
		if b.Notes != "" {
			last += fmt.Sprintf(" notes=%q", b.Notes)
		}
	}
	_, _ = fmt.Fprintf(stdout, "connected: %t\nspec_ok: %t\nready: %t\nmachine_ready: %t\nbrew_open: %t\npower: %s\nfirmware: %s\ntemp: %s\nsetpoint: %s\nreleased_until: %s\nlast_brew: %s\n",
		s.Connected, s.SpecOK, s.Ready, s.MachineReady, s.BrewOpen, str(s.Power), str(s.Firmware), num(s.Temp), num(s.Setpoint), released, last)
	if s.Display == nil {
		_, _ = fmt.Fprintln(stdout, "display: none")
	} else {
		for _, r := range s.Display.Rows {
			_, _ = fmt.Fprintf(stdout, "display: |%s|\n", r)
		}
	}
	if a := s.Apply; a != nil {
		_, _ = fmt.Fprintf(stdout, "apply: %s %s: %s\n", a.ID, a.State, a.Message)
	}
	if s.ReadStale {
		_, _ = fmt.Fprintf(stdout, "machine read: STALE (the machine names profile %q, which is in no slot of the last read)\n", s.StaleLabel)
	}
	return 0
}

func cmdMark(client *http.Client, base, text string, stderr io.Writer) int {
	resp, body, err := postJSON(client, base+"/api/mark", map[string]string{"text": text})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "medewictl: %v\n", err)
		return 1
	}
	if resp.StatusCode != http.StatusOK {
		var r struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &r) != nil || r.Error == "" {
			r.Error = string(bytes.TrimSpace(body))
		}
		_, _ = fmt.Fprintf(stderr, "medewictl: mark failed (%s): %s\n", resp.Status, r.Error)
		return 1
	}
	return 0
}

// noteArgs checks the arguments of note: a brew ID and the text, or with
// clearNote only the ID (the text is then "").
func noteArgs(rest []string, clearNote bool) (int64, string, error) {
	switch {
	case clearNote && len(rest) != 1:
		return 0, "", errors.New("note --clear needs exactly one brew ID")
	case !clearNote && len(rest) < 2:
		return 0, "", errors.New("note needs a brew ID and a text (or --clear ID)")
	}
	id, err := strconv.ParseInt(rest[0], 10, 64)
	if err != nil || id < 1 {
		return 0, "", fmt.Errorf("note: bad brew ID %q: want a positive integer", rest[0])
	}
	return id, strings.Join(rest[1:], " "), nil
}

func cmdNote(client *http.Client, base string, id int64, text string, stdout, stderr io.Writer) int {
	resp, body, err := postJSON(client, base+"/api/brews/"+strconv.FormatInt(id, 10)+"/note", map[string]string{"text": text})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "medewictl: %v\n", err)
		return 1
	}
	if resp.StatusCode != http.StatusOK {
		var r struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &r) != nil || r.Error == "" {
			r.Error = string(bytes.TrimSpace(body))
		}
		_, _ = fmt.Fprintf(stderr, "medewictl: note on brew %d failed (%s): %s\n", id, resp.Status, r.Error)
		return 1
	}
	what := "set"
	if text == "" {
		what = "cleared"
	}
	_, _ = fmt.Fprintf(stdout, "brew %d: note %s\n", id, what)
	return 0
}

func cmdPower(client *http.Client, base, state string, stdout, stderr io.Writer) int {
	resp, body, err := postJSON(client, base+"/api/power", map[string]string{"state": state})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "medewictl: %v\n", err)
		return 1
	}
	var r struct {
		OK    bool   `json:"ok"`
		State string `json:"state"`
		Error string `json:"error"`
	}
	if jerr := json.Unmarshal(body, &r); jerr != nil {
		_, _ = fmt.Fprintf(stderr, "medewictl: power: %s: %s\n", resp.Status, bytes.TrimSpace(body))
		return 1
	}
	if resp.StatusCode == http.StatusOK && r.OK {
		_, _ = fmt.Fprintf(stdout, "power: %s\n", r.State)
		return 0
	}
	msg := fmt.Sprintf("medewictl: power %s failed (%s)", state, resp.Status)
	if r.State != "" {
		msg += ", state: " + r.State
	}
	if r.Error != "" {
		msg += ", error: " + r.Error
	}
	_, _ = fmt.Fprintln(stderr, msg)
	return 1
}

func cmdRelease(client *http.Client, base string, until time.Time, stdout, stderr io.Writer) int {
	resp, body, err := postJSON(client, base+"/api/release", map[string]string{"until": until.UTC().Format(time.RFC3339)})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "medewictl: %v\n", err)
		return 1
	}
	var r struct {
		OK     bool       `json:"ok"`
		Until  *time.Time `json:"until"`
		Banner *bool      `json:"banner"`
		Error  string     `json:"error"`
	}
	if jerr := json.Unmarshal(body, &r); jerr != nil {
		_, _ = fmt.Fprintf(stderr, "medewictl: release: %s: %s\n", resp.Status, bytes.TrimSpace(body))
		return 1
	}
	if resp.StatusCode != http.StatusOK || !r.OK || r.Until == nil {
		_, _ = fmt.Fprintf(stderr, "medewictl: release failed (%s): %s\n", resp.Status, r.Error)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "released until %s (local time)\n", r.Until.Local().Format(time.DateTime))
	if r.Banner != nil && !*r.Banner {
		_, _ = fmt.Fprintln(stderr, "medewictl: warning: the idle banner did not return before the port was freed; the machine is released anyway")
	}
	return 0
}

func cmdReclaim(client *http.Client, base string, stdout, stderr io.Writer) int {
	resp, body, err := postJSON(client, base+"/api/reclaim", struct{}{})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "medewictl: %v\n", err)
		return 1
	}
	var r struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if jerr := json.Unmarshal(body, &r); jerr != nil {
		_, _ = fmt.Fprintf(stderr, "medewictl: reclaim: %s: %s\n", resp.Status, bytes.TrimSpace(body))
		return 1
	}
	if resp.StatusCode != http.StatusOK || !r.OK {
		_, _ = fmt.Fprintf(stderr, "medewictl: reclaim failed (%s): %s\n", resp.Status, r.Error)
		return 1
	}
	_, _ = fmt.Fprintln(stdout, "reclaimed")
	return 0
}

// backupKinds lists the dumps in fetch order.
var backupKinds = []struct{ name, endpoint, ext string }{
	{"mcu", "/api/backup/mcu", "mcu.txt"},
	{"mcm", "/api/backup/mcm", "mcm.hex"},
}

func cmdBackup(client *http.Client, base, outDir, note string, stdout, stderr io.Writer) int {
	now := time.Now() // one timestamp: both files of a run share it
	for _, k := range backupKinds {
		resp, body, err := get(client, base+k.endpoint)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "medewictl: %s: %v\n", k.name, err)
			return 1
		}
		if resp.StatusCode != http.StatusOK {
			_, _ = fmt.Fprintf(stderr, "medewictl: %s: %s: %s\n", k.name, resp.Status, bytes.TrimSpace(body))
			return 1
		}
		lines := resp.Header.Get("X-Medewi-Lines")
		name := backupName(now, resp.Header.Get("X-Medewi-Firmware"), note, k.ext)
		if outDir == "-" {
			if _, err := fmt.Fprintf(stdout, "==> %s <==\n%s", name, body); err != nil {
				_, _ = fmt.Fprintf(stderr, "medewictl: %v\n", err)
				return 1
			}
			continue
		}
		path := filepath.Join(outDir, name)
		if err := writeAtomic(path, body); err != nil {
			_, _ = fmt.Fprintf(stderr, "medewictl: %s: %v\n", k.name, err)
			return 1
		}
		_, _ = fmt.Fprintf(stderr, "%s (%s lines)\n", path, lines)
	}
	return 0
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
