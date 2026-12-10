package main

import (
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
)

// The commands that watch and steer medewid and the machine: status,
// power, mark, note, backup, release and reclaim.
func init() {
	recordCommands["status"] = statusMain
	recordCommands["power"] = powerMain
	recordCommands["mark"] = markMain
	recordCommands["note"] = noteMain
	recordCommands["backup"] = backupMain
	recordCommands["release"] = releaseMain
	recordCommands["reclaim"] = reclaimMain
}

// statusReply is the part of GET /api/status that status prints.
type statusReply struct {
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

func statusMain(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "status", "", "status")
	if code, done := c.parse(args, 0); done {
		return code
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	var s statusReply
	if code := c.call(http.MethodGet, "/api/status", nil, &s); code != 0 {
		return code
	}
	printStatus(e.stdout, &s)
	return 0
}

func printStatus(w io.Writer, s *statusReply) {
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
	c := newAction(cfg, e, "power", "", "power active|eco|standby")
	if code, done := c.parse(args, 1); done {
		return code
	}
	state := c.args[0]
	if state != "active" && state != "eco" && state != "standby" {
		return usageErr(e, "power needs one of active, eco, standby")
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
	c := newAction(cfg, e, "mark", "", "mark TEXT...")
	c.fs.SetInterspersed(false)
	if code, done := c.parse(args, -1); done {
		return code
	}
	text := strings.Join(c.args, " ")
	if text == "" {
		return usageErr(e, "mark needs a text")
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	return c.call(http.MethodPost, "/api/mark", map[string]string{"text": text}, nil)
}

// noteMain sets or clears the note of a brew. Like mark, flags only
// before the text.
func noteMain(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "note", "", "note ID TEXT... | note --clear ID")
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

func releaseMain(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "release", "", "release [--until TIME]")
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
		return runErr(e, "release: the reply names no end")
	}
	_, _ = fmt.Fprintf(e.stdout, "released until %s (local time)\n", r.Until.Local().Format(time.DateTime))
	if r.Banner != nil && !*r.Banner {
		_, _ = fmt.Fprintln(e.stderr, "medewictl: warning: the idle banner did not return before the port was freed; the machine is released anyway")
	}
	return 0
}

func reclaimMain(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "reclaim", "", "reclaim")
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

// backupKinds lists the dumps in fetch order.
var backupKinds = []struct{ name, endpoint, ext string }{
	{"mcu", "/api/backup/mcu", "mcu.txt"},
	{"mcm", "/api/backup/mcm", "mcm.hex"},
}

// backupMain saves MCu and MCm, as files in a directory or to stdout.
func backupMain(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "backup", "", "backup [--out DIR|-] [--note TEXT]")
	outDir := c.fs.String("out", "", "output directory, or - for stdout (env "+envBackupDir+")")
	note := c.fs.String("note", "", "text appended to the file names (unsafe characters become _)")
	if code, done := c.parse(args, 0); done {
		return code
	}
	if *outDir == "" {
		*outDir = os.Getenv(envBackupDir)
	}
	if *outDir == "" {
		return usageErr(e, "backup needs --out DIR (or --out -), or "+envBackupDir)
	}
	if *note != "" && strings.Trim(safeName(*note, '_'), "._") == "" {
		return usageErr(e, "--note: nothing usable left")
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	now := time.Now() // one timestamp: both files of a run share it
	for _, k := range backupKinds {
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
			if _, err := fmt.Fprintf(e.stdout, "==> %s <==\n%s", name, body); err != nil {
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
