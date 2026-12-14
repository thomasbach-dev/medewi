package main

import (
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/thomasbach-dev/medewi/apijson"
	"github.com/thomasbach-dev/medewi/maintenance"
)

func init() {
	recordCommands["maintenance"] = maintenanceMain
}

type maintenanceRec apijson.Maintenance

// maintenanceBody is what POST and PUT /api/maintenance take.
type maintenanceBody struct {
	Kind   string `json:"kind"`
	DoneAt string `json:"done_at"`
	Note   string `json:"note"`
}

func (m maintenanceRec) line() string {
	return fmt.Sprintf("#%d  %s", m.ID, join("  ", m.Kind, m.DoneAt.In(time.Local).Format("2006-01-02 15:04"), m.Note))
}

func maintenanceMain(cfg *config, args []string, e env) int {
	return recordMain("maintenance", cfg, args, e, map[string]func(*config, []string, env) int{
		"": maintenanceLast, "last": maintenanceLast, "list": maintenanceList,
		"add": maintenanceAdd, "set": maintenanceSet, "remove": maintenanceRemove,
	})
}

// kindArg reads a kind key; an unknown one is a usage error that lists them.
func kindArg(e env, s string) (maintenance.Kind, int) {
	k, err := maintenance.Parse(s)
	if err != nil {
		return "", usageErr(e, "%v", err)
	}
	return k, 0
}

// daysAgo is how many calendar days (local) done lies before now.
func daysAgo(done, now time.Time) int {
	day := func(t time.Time) time.Time {
		y, m, d := t.In(time.Local).Date()
		return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	}
	return int(day(now).Sub(day(done)).Hours() / 24)
}

func ago(n int) string {
	switch n {
	case 0:
		return "today"
	case 1:
		return "1 day ago"
	}
	return fmt.Sprintf("%d days ago", n)
}

func maintenanceLast(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "maintenance", "last", "maintenance [last]")
	c.formatFlag()
	if code, done := c.parse(args, 0); done {
		return code
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	var ls []apijson.MaintenanceLast
	if code := c.listAll("/api/maintenance/last", &ls); code != 0 {
		return code
	}
	if c.asJSON() {
		return c.emit(orEmpty(ls))
	}
	width := 0
	for _, l := range ls {
		width = max(width, len(l.Kind))
	}
	for _, l := range ls {
		when := "never"
		if l.Last != nil {
			when = l.Last.DoneAt.In(time.Local).Format(time.DateOnly) + "  " + ago(daysAgo(l.Last.DoneAt, e.now()))
		}
		_, _ = fmt.Fprintf(e.stdout, "%-*s  %s\n", width, l.Kind, when)
	}
	return 0
}

func maintenanceList(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "maintenance", "list", "maintenance list [--kind KIND] [--since T] [--until T] [--limit N]")
	c.formatFlag()
	kind := c.fs.String("kind", "", "only this kind: "+maintenance.List())
	since := c.fs.StringP("since", "s", "", "only entries done from this time on (inclusive)")
	until := c.fs.StringP("until", "u", "", "only entries done before this time (exclusive)")
	limit := c.fs.Int("limit", 20, "the most entries to list")
	if code, done := c.parse(args, 0); done {
		return code
	}
	if *limit < 1 || *limit > maxBrews {
		return usageErr(e, "--limit: want a number from 1 to %d", maxBrews)
	}
	q := "?limit=" + strconv.Itoa(*limit)
	if c.fs.Changed("kind") {
		k, code := kindArg(e, *kind)
		if code != 0 {
			return code
		}
		q += "&kind=" + string(k)
	}
	for _, o := range []struct{ name, val string }{{"since", *since}, {"until", *until}} {
		if !c.fs.Changed(o.name) {
			continue
		}
		t, err := timeOpt(o.name, o.val, e.now())
		if err != nil {
			return usageErr(e, "%v", err)
		}
		q += "&" + o.name + "=" + t
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	var ms []maintenanceRec
	if code := c.listAll("/api/maintenance"+q, &ms); code != 0 {
		return code
	}
	if c.asJSON() {
		return c.emit(orEmpty(ms))
	}
	var lines []string
	for _, m := range ms {
		lines = append(lines, m.line())
	}
	return printList(e, "no maintenance entries", lines)
}

// printMaintenance prints the record a call answered with.
func (c *recordCmd) printMaintenance(m maintenanceRec, prefix string) int {
	if c.asJSON() {
		return c.emit(m)
	}
	_, _ = fmt.Fprintln(c.e.stdout, prefix+m.line())
	return 0
}

func maintenanceAdd(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "maintenance", "add", "maintenance add KIND [--at TIME] [--note TEXT]\n  KIND is one of "+maintenance.List())
	c.formatFlag()
	at := c.fs.String("at", "now", "when it was done, e.g. 2026-12-01 09:30, yesterday, 2d ago")
	note := c.fs.String("note", "", "free text, one line")
	if code, done := c.parse(args, 1); done {
		return code
	}
	kind, code := kindArg(e, c.args[0])
	if code != 0 {
		return code
	}
	done, err := timeOpt("at", *at, e.now())
	if err != nil {
		return usageErr(e, "%v", err)
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	var m maintenanceRec
	if code := c.call(http.MethodPost, "/api/maintenance", maintenanceBody{string(kind), done, *note}, &m); code != 0 {
		return code
	}
	return c.printMaintenance(m, "")
}

func maintenanceSet(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "maintenance", "set", "maintenance set ID [--kind KIND] [--at TIME] [--note TEXT]")
	c.formatFlag()
	kind := c.fs.String("kind", "", "the kind: "+maintenance.List())
	at := c.fs.String("at", "", "when it was done")
	note := c.fs.String("note", "", "free text, one line; \"\" clears it")
	if code, done := c.parse(args, 1); done {
		return code
	}
	id, err := idArg(c.args[0])
	if err != nil {
		return usageErr(e, "%v", err)
	}
	if !anyChanged(c.fs, "kind", "at", "note") {
		return usageErr(e, "maintenance set needs at least one of --kind, --at, --note")
	}
	var doneAt string
	if c.fs.Changed("kind") {
		if _, code := kindArg(e, *kind); code != 0 {
			return code
		}
	}
	if c.fs.Changed("at") {
		if doneAt, err = timeOpt("at", *at, e.now()); err != nil {
			return usageErr(e, "%v", err)
		}
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	path := fmt.Sprintf("/api/maintenance/%d", id)
	var cur maintenanceRec
	if code := c.listAll(path, &cur); code != 0 {
		return code
	}
	body := maintenanceBody{cur.Kind, cur.DoneAt.UTC().Format(time.RFC3339Nano), cur.Note}
	if c.fs.Changed("kind") {
		body.Kind = *kind
	}
	if c.fs.Changed("at") {
		body.DoneAt = doneAt
	}
	if c.fs.Changed("note") {
		body.Note = *note
	}
	var m maintenanceRec
	if code := c.call(http.MethodPut, path, body, &m); code != 0 {
		return code
	}
	return c.printMaintenance(m, "")
}

func maintenanceRemove(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "maintenance", "remove", "maintenance remove ID")
	c.formatFlag()
	if code, done := c.parse(args, 1); done {
		return code
	}
	id, err := idArg(c.args[0])
	if err != nil {
		return usageErr(e, "%v", err)
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	var m maintenanceRec
	if code := c.call(http.MethodDelete, fmt.Sprintf("/api/maintenance/%d", id), nil, &m); code != 0 {
		return code
	}
	return c.printMaintenance(m, "removed ")
}
