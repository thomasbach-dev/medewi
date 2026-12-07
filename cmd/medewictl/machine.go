package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
)

func init() {
	recordCommands["machine"] = machineMain
}

type readSlotRec struct {
	Slot        int    `json:"slot"`
	Label       string `json:"label"`
	ProfileID   *int64 `json:"profile_id"`
	ProfileName string `json:"profile_name"`
	Archived    bool   `json:"profile_archived"`
}

type readRec struct {
	ID         int64         `json:"id"`
	ReadAt     time.Time     `json:"read_at"`
	LastSeenAt time.Time     `json:"last_seen_at"`
	Origin     string        `json:"origin"`
	Firmware   string        `json:"firmware"`
	InUse      int           `json:"in_use"`
	SetpointC  *float64      `json:"setpoint_c"`
	Slots      []readSlotRec `json:"slots"`
	Shared     backup.Shared `json:"shared"`
	Doses      []backup.Dose `json:"doses"`
}

type refusalRec struct {
	At      time.Time `json:"at"`
	Message string    `json:"message"`
}

// minute is a time as the operator reads it: local, to the minute.
func minute(t time.Time) string { return t.In(time.Local).Format("2006-01-02 15:04") }

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func (r readRec) inUse() string {
	if r.InUse == 0 {
		return "in use: none (profiles off)"
	}
	return fmt.Sprintf("in use: slot %d", r.InUse)
}

func (r readRec) setpoint() string {
	if r.SetpointC == nil {
		return "unknown"
	}
	return fmt.Sprintf("%.1f °C", *r.SetpointC)
}

// lines is the read as machine read and show print it.
func (r readRec) lines() string {
	var b strings.Builder
	fmt.Fprintf(&b, "read #%d  %s  (%s)  firmware %s  last seen %s\n",
		r.ID, minute(r.ReadAt), r.Origin, r.Firmware, minute(r.LastSeenAt))
	fmt.Fprintf(&b, "    %s   setpoint: %s\n", r.inUse(), r.setpoint())
	for _, s := range r.Slots {
		switch {
		case s.ProfileID != nil:
			var arch string
			if s.Archived {
				arch = " (archived)"
			}
			fmt.Fprintf(&b, "    slot %d  %-10s profile #%d %q%s\n", s.Slot, s.Label, *s.ProfileID, s.ProfileName, arch)
		case s.Label != "":
			fmt.Fprintf(&b, "    slot %d  %s\n", s.Slot, s.Label)
		default:
			fmt.Fprintf(&b, "    slot %d  (empty)\n", s.Slot)
		}
	}
	sh := r.Shared
	fmt.Fprintf(&b, "    execute PI: %s   execute shot: %s   drop ends PI: %s (limit %s g)\n",
		onOff(sh.ExecutePI), onOff(sh.ExecuteShot), onOff(sh.DropEndsPI), num(sh.LimitG))
	flood, pump := "-", "-"
	if sh.FloodBar != 0 {
		flood = num(sh.FloodBar) + " bar"
	}
	if sh.FloodPumpDeg != 0 {
		pump = fmt.Sprintf("%d°", sh.FloodPumpDeg)
	}
	fmt.Fprintf(&b, "    flood: %s, pump power %s\n", flood, pump)
	doses := make([]string, len(r.Doses))
	for i, d := range r.Doses {
		doses[i] = d.Name + " " + num(d.VolumeML) + " ml"
	}
	if len(doses) == 0 {
		doses = []string{"-"}
	}
	fmt.Fprintf(&b, "    doses: %s\n", strings.Join(doses, ", "))
	return b.String()
}

// historyLine is the read as one line.
func (r readRec) historyLine() string {
	sp := "setpoint unknown"
	if r.SetpointC != nil {
		sp = "setpoint " + r.setpoint()
	}
	return fmt.Sprintf("#%d  %s  (%s)  %s  %s  last seen %s", r.ID, minute(r.ReadAt), r.Origin, r.inUse(), sp, minute(r.LastSeenAt))
}

func machineMain(cfg *config, args []string, e env) int {
	return recordMain("machine", cfg, args, e, map[string]func(*config, []string, env) int{
		"read": machineRead, "show": machineShow, "history": machineHistory,
	})
}

func machineRead(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "machine", "read", "machine read")
	if code, done := c.parse(args, 0); done {
		return code
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	var out struct {
		Read    readRec `json:"read"`
		Changed bool    `json:"changed"`
	}
	if code := apiCall(e, c.client, http.MethodPost, c.base+"/api/machine/read", struct{}{}, &out); code != 0 {
		return code
	}
	_, _ = fmt.Fprint(e.stdout, out.Read.lines())
	if out.Changed {
		_, _ = fmt.Fprintln(e.stdout, "changed")
	} else {
		_, _ = fmt.Fprintln(e.stdout, "unchanged since "+minute(out.Read.ReadAt))
	}
	return 0
}

func machineShow(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "machine", "show", "machine show")
	if code, done := c.parse(args, 0); done {
		return code
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	// A 404 is the normal "no read yet"; the daemon's text may add why the
	// last read was refused.
	resp, raw, err := get(c.client, c.base+"/api/machine")
	if err != nil {
		_, _ = fmt.Fprintf(e.stderr, "medewictl: %v\n", err)
		return 1
	}
	if resp.StatusCode == http.StatusNotFound {
		_, _ = fmt.Fprintln(e.stderr, `medewictl: no machine read yet; run "medewictl machine read"`)
		if _, why, ok := strings.Cut(errorText(raw), "no machine read yet; "); ok {
			_, _ = fmt.Fprintln(e.stderr, why)
		}
		return 1
	}
	var out struct {
		Read        readRec     `json:"read"`
		Stale       bool        `json:"stale"`
		StaleLabel  string      `json:"stale_label"`
		LastRefusal *refusalRec `json:"last_refusal"`
	}
	if resp.StatusCode != http.StatusOK {
		_, _ = fmt.Fprintf(e.stderr, "medewictl: %s\n", errorText(raw))
		return 1
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		_, _ = fmt.Fprintf(e.stderr, "medewictl: decode reply: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprint(e.stdout, out.Read.lines())
	if out.Stale {
		_, _ = fmt.Fprintf(e.stdout, "    STALE: the machine names profile %q, which is in no slot of this read\n", out.StaleLabel)
	}
	if out.LastRefusal != nil {
		_, _ = fmt.Fprintf(e.stdout, "    last refusal %s: %s\n", minute(out.LastRefusal.At), out.LastRefusal.Message)
	}
	return 0
}

func machineHistory(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "machine", "history", "machine history [--limit N]")
	limit := c.fs.Int("limit", 0, "how many reads, newest first (1-200; default: the daemon's, 20)")
	if code, done := c.parse(args, 0); done {
		return code
	}
	if c.fs.Changed("limit") && (*limit < 1 || *limit > 200) {
		return usageErr(e, "--limit wants an integer from 1 to 200")
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	path := "/api/machine/reads"
	if c.fs.Changed("limit") {
		path += fmt.Sprintf("?limit=%d", *limit)
	}
	var out struct {
		Reads []readRec `json:"reads"`
	}
	if code := c.listAll(path, &out); code != 0 {
		return code
	}
	lines := make([]string, len(out.Reads))
	for i, r := range out.Reads {
		lines[i] = r.historyLine()
	}
	return printList(e, "no machine reads", lines)
}

// errorText is the "error" of a JSON error body, or the body itself.
func errorText(raw []byte) string {
	var r struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &r) == nil && r.Error != "" {
		return r.Error
	}
	return strings.TrimSpace(string(raw))
}
