package main

import (
	"fmt"
	"net/http"
	"time"

	"github.com/thomasbach-dev/medewi/apijson"
)

func init() {
	recordCommands["status"] = statusMain
}

// statusDoc is status --format json: /api/status's fields as they are,
// then the overview's.
type statusDoc struct {
	apijson.Status
	apijson.Overview
}

// statusMain is status: the first glance, from /api/status and /api/overview.
// A medewid that cannot be reached prints its one line on stdout and exits 1,
// so that a liveness probe reads the line and the code.
func statusMain(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "status", "", "status [--format json]")
	c.formatFlag()
	if code, done := c.parse(args, 0); done {
		return code
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	resp, raw, err := get(c.client, c.base+"/api/status")
	if err != nil {
		_, _ = fmt.Fprintf(e.stdout, "medewid     not reachable: %v\n", err)
		return 1
	}
	var d statusDoc
	if code := decodeReply(e, resp, raw, &d.Status); code != 0 {
		return code
	}
	if code := c.call(http.MethodGet, "/api/overview", nil, &d.Overview); code != 0 {
		return code
	}
	if c.asJSON() {
		return c.emit(d)
	}
	w := e.stdout
	now := e.now()
	_, _ = fmt.Fprintf(w, "medewid     %s\n", map[bool]string{true: "connected", false: "running, machine not connected"}[d.Connected])
	_, _ = fmt.Fprintf(w, "machine     %s\n", machineLine(d.Status, now))
	recipe := "none set"
	if r := d.DefaultRecipe; r != nil {
		recipe = fmt.Sprintf("#%d %s %s (default)", r.ID, r.CoffeeName, r.DrinkName)
	}
	_, _ = fmt.Fprintf(w, "recipe      %s\n", recipe)
	brews := plural(d.Counts.Shots, "shot", "shots")
	if d.LastShot != nil {
		brews += ", last " + shotWhen(*d.LastShot, now)
	}
	_, _ = fmt.Fprintf(w, "brews       %s\n", brews)
	_, _ = fmt.Fprintf(w, "inventory   %s, %s open\n", plural(d.Counts.Coffees, "coffee", "coffees"), plural(d.Counts.OpenBatches, "batch", "batches"))
	if d.Attention > 0 {
		_, _ = fmt.Fprintf(w, "attention   %s: medewictl check\n", plural(d.Attention, "thing", "things"))
	}
	return 0
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// machineLine says in a few words what the machine is doing. It is "hot and
// ready" on Ready (the boiler settled) or MachineReady (the machine's own READY): see the
// machine status entry in the table.
func machineLine(s apijson.Status, now time.Time) string {
	temp := func(f *float64) string { return fmt.Sprintf("%g", *f) }
	switch {
	case s.ReleasedUntil != nil:
		return "released until " + s.ReleasedUntil.In(now.Location()).Format("15:04")
	case !s.Connected:
		return "not connected"
	case s.BrewOpen:
		return "brewing"
	case s.Power == "eco" || s.Power == "standby" || s.Power == "cold":
		return s.Power
	case s.Ready || s.MachineReady:
		return "hot and ready"
	case s.Temp != nil && s.Setpoint != nil:
		return fmt.Sprintf("heating %s/%s °C", temp(s.Temp), temp(s.Setpoint))
	case s.Temp != nil:
		return fmt.Sprintf("heating %s °C", temp(s.Temp))
	}
	return "heating"
}

// shotWhen renders a shot's start in the local time of now: "08:12 today",
// "yesterday 21:40", or the date.
func shotWhen(t, now time.Time) string {
	t = t.In(now.Location())
	y, m, d := now.Date()
	switch ty, tm, td := t.Date(); {
	case ty == y && tm == m && td == d:
		return t.Format("15:04") + " today"
	case now.AddDate(0, 0, -1).Format(time.DateOnly) == t.Format(time.DateOnly):
		return "yesterday " + t.Format("15:04")
	}
	return t.Format(time.DateOnly)
}
