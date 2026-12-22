package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/thomasbach-dev/medewi/apijson"
)

// The commands that watch and steer medewid and the machine: machine
// status, power, mark, release and reclaim, note (under brew) and backup
// (under settings).

// machineStatusMain is machine status: the daemon's /api/status as it is.
func machineStatusMain(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "machine", "status", "machine status [--format json]")
	c.formatFlag()
	if code, done := c.parse(args, 0); done {
		return code
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	var s apijson.Status
	if code := c.call(http.MethodGet, "/api/status", nil, &s); code != 0 {
		return code
	}
	if c.asJSON() {
		return c.emit(s)
	}
	printStatus(e.stdout, &s)
	return 0
}

func printStatus(w io.Writer, s *apijson.Status) {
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
			b.ID, b.Kind, b.StartedAt.Format(time.RFC3339Nano), b.DurationS, b.PeakBar, num(b.VolumeML))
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
	_, _ = fmt.Fprintf(w, "connected: %t\nspec_ok: %t\nready: %t\nmachine_ready: %t\nbrew_open: %t\npower: %s\nfirmware: %s\ntemp: %s\nsetpoint: %s\nreleased_until: %s\nlast_brew: %s\n",
		s.Connected, s.SpecOK, s.Ready, s.MachineReady, s.BrewOpen, str(s.Power), str(s.Firmware), num(s.Temp), num(s.Setpoint), released, last)
	if s.Display == nil {
		_, _ = fmt.Fprintln(w, "display: none")
	} else {
		for _, r := range s.Display.Rows {
			_, _ = fmt.Fprintf(w, "display: |%s|\n", r)
		}
	}
	if a := s.Apply; a != nil {
		_, _ = fmt.Fprintf(w, "apply: %s %s: %s\n", a.ID, a.State, a.Message)
	}
	if s.ReadStale {
		_, _ = fmt.Fprintf(w, "machine read: STALE (the machine names profile %q, which is in no slot of the last read)\n", s.StaleLabel)
	}
}

// powerMain switches the machine's power. A failed switch also names the
// state the machine is in: the daemon reads it back after the write.
func powerMain(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "machine", "power", "machine power active|eco|standby")
	if code, done := c.parse(args, 1); done {
		return code
	}
	state := c.args[0]
	if state != "active" && state != "eco" && state != "standby" {
		return usageErr(e, "machine power needs one of active, eco, standby")
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	resp, raw, err := postJSON(c.client, c.base+"/api/power", map[string]string{"state": state})
	if err != nil {
		return runErr(e, "%v", err)
	}
	var r struct {
		State string `json:"state"`
	}
	if resp.StatusCode != http.StatusOK {
		msg := replyError(resp, raw)
		if json.Unmarshal(raw, &r) == nil && r.State != "" {
			msg += ", state: " + r.State
		}
		return runErr(e, "%s", msg)
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return runErr(e, "decode reply: %v", err)
	}
	_, _ = fmt.Fprintf(e.stdout, "power: %s\n", r.State)
	return 0
}

// markMain notes a text in medewid's raw traffic log. The text may hold
// dashes: flags only before it.
func markMain(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "machine", "mark", "machine mark TEXT...")
	c.fs.SetInterspersed(false)
	if code, done := c.parse(args, -1); done {
		return code
	}
	text := strings.Join(c.args, " ")
	if text == "" {
		return usageErr(e, "machine mark needs a text")
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	return c.call(http.MethodPost, "/api/mark", map[string]string{"text": text}, nil)
}

// noteMain sets or clears the note of a brew. Like mark, flags only
// before the text.
func noteMain(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "brew", "note", "brew note ID TEXT... | brew note --clear ID")
	c.fs.SetInterspersed(false)
	clearNote := c.fs.Bool("clear", false, "remove the note instead of setting one")
	if code, done := c.parse(args, -1); done {
		return code
	}
	id, text, err := noteArgs(c.args, *clearNote)
	if err != nil {
		return usageErr(e, "%v", err)
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	path := "/api/brews/" + strconv.FormatInt(id, 10) + "/note"
	if code := c.call(http.MethodPost, path, map[string]string{"text": text}, nil); code != 0 {
		return code
	}
	what := "set"
	if text == "" {
		what = "cleared"
	}
	_, _ = fmt.Fprintf(e.stdout, "brew %d: note %s\n", id, what)
	return 0
}

// noteArgs checks the arguments of note: a brew ID and the text, or with
// clearNote only the ID (the text is then "").
func noteArgs(rest []string, clearNote bool) (int64, string, error) {
	switch {
	case clearNote && len(rest) != 1:
		return 0, "", errors.New("brew note --clear needs exactly one brew ID")
	case !clearNote && len(rest) < 2:
		return 0, "", errors.New("brew note needs a brew ID and a text (or --clear ID)")
	}
	id, err := strconv.ParseInt(rest[0], 10, 64)
	if err != nil || id < 1 {
		return 0, "", fmt.Errorf("brew note: bad brew ID %q: want a positive integer", rest[0])
	}
	return id, strings.Join(rest[1:], " "), nil
}

func releaseMain(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "machine", "release", "machine release [--until TIME]")
	untilArg := c.fs.String("until", "+1h", "release until this time: +SPAN (e.g. +1h30min), HH:MM or a date")
	if code, done := c.parse(args, 0); done {
		return code
	}
	until, err := releaseUntil(*untilArg, time.Now())
	if err != nil {
		return usageErr(e, "%v", err)
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	var r struct {
		Until  *time.Time `json:"until"`
		Banner *bool      `json:"banner"`
	}
	body := map[string]string{"until": until.UTC().Format(time.RFC3339)}
	if code := c.call(http.MethodPost, "/api/release", body, &r); code != 0 {
		return code
	}
	if r.Until == nil {
		return runErr(e, "machine release: the reply names no end")
	}
	_, _ = fmt.Fprintf(e.stdout, "released until %s (local time)\n", r.Until.Local().Format(time.DateTime))
	if r.Banner != nil && !*r.Banner {
		_, _ = fmt.Fprintln(e.stderr, "medewictl: warning: the idle banner did not return before the port was freed; the machine is released anyway")
	}
	return 0
}

func reclaimMain(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "machine", "reclaim", "machine reclaim")
	if code, done := c.parse(args, 0); done {
		return code
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	if code := c.call(http.MethodPost, "/api/reclaim", struct{}{}, nil); code != 0 {
		return code
	}
	_, _ = fmt.Fprintln(e.stdout, "reclaimed")
	return 0
}

// backupKind is one dump: its --only name, its endpoint and its file
// name's extension.
type backupKind struct{ name, endpoint, ext string }

// backupKinds lists the dumps in fetch order.
var backupKinds = []backupKind{
	{"mcu", "/api/backup/mcu", "mcu.txt"},
	{"mcm", "/api/backup/mcm", "mcm.hex"},
}

// backupMain saves MCu and MCm, or one of them, as files in a directory
// or to stdout.
func backupMain(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "settings", "backup", "settings backup [--out DIR|-] [--note TEXT] [--only mcu|mcm]")
	outDir := c.fs.String("out", "", "output directory, or - for stdout (env "+envBackupDir+")")
	note := c.fs.String("note", "", "text appended to the file names (unsafe characters become _)")
	only := c.fs.String("only", "", "fetch this dump alone: mcu or mcm; with --out -, the bare dump (no ==> line, so no --note)")
	if code, done := c.parse(args, 0); done {
		return code
	}
	kinds := backupKinds
	if c.fs.Changed("only") {
		i := slices.IndexFunc(backupKinds, func(k backupKind) bool { return k.name == *only })
		if i < 0 {
			return usageErr(e, "--only: want mcu or mcm, not %q", *only)
		}
		kinds = backupKinds[i : i+1]
	}
	if *outDir == "" {
		*outDir = os.Getenv(envBackupDir)
	}
	if *outDir == "" {
		return usageErr(e, "settings backup needs --out DIR (or --out -), or "+envBackupDir)
	}
	if *note != "" && strings.Trim(safeName(*note, '_'), "._") == "" {
		return usageErr(e, "--note: nothing usable left")
	}
	if *note != "" && *outDir == "-" && len(kinds) == 1 {
		return usageErr(e, "--note: names files; --only with --out - writes none")
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	now := time.Now() // one timestamp: the files of a run share it
	for _, k := range kinds {
		resp, body, err := get(c.client, c.base+k.endpoint)
		if err != nil {
			return runErr(e, "%s: %v", k.name, err)
		}
		if resp.StatusCode != http.StatusOK {
			return runErr(e, "%s: %s", k.name, replyError(resp, body))
		}
		lines := resp.Header.Get("X-Medewi-Lines")
		name := backupName(now, resp.Header.Get("X-Medewi-Firmware"), *note, k.ext)
		if *outDir == "-" {
			head := fmt.Sprintf("==> %s <==\n", name)
			if len(kinds) == 1 {
				head = ""
			}
			if _, err := fmt.Fprintf(e.stdout, "%s%s", head, body); err != nil {
				return runErr(e, "%v", err)
			}
			continue
		}
		path := filepath.Join(*outDir, name)
		if err := writeAtomic(path, body); err != nil {
			return runErr(e, "%s: %v", k.name, err)
		}
		_, _ = fmt.Fprintf(e.stderr, "%s (%s lines)\n", path, lines)
	}
	return 0
}
