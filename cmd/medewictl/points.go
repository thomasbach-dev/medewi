package main

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/thomasbach-dev/medewi/apijson"
	"github.com/thomasbach-dev/medewi/systime"
)

// pointCol is one column of brew points' table: its header (name and
// unit) and its cell; "-" when the value is not known.
type pointCol struct {
	head string
	cell func(apijson.Point) string
}

func fcell(v *float64, format string) string {
	if v == nil {
		return "-"
	}
	return fmt.Sprintf(format, *v)
}

var pointCols = []pointCol{
	{"t_s", func(p apijson.Point) string { return fmt.Sprintf("%.2f", float64(p.TMs)/1000) }},
	{"pressure_bar", func(p apijson.Point) string { return fcell(p.Pressure, "%.1f") }},
	{"pressure_sp_bar", func(p apijson.Point) string { return fcell(p.PressureSetpoint, "%.1f") }},
	{"flow_ml_s", func(p apijson.Point) string { return fcell(p.Flow, "%.1f") }},
	{"volume_ml", func(p apijson.Point) string { return fcell(p.Volume, "%.0f") }},
	{"ticks", func(p apijson.Point) string {
		if p.Ticks == nil {
			return "-"
		}
		return strconv.FormatInt(*p.Ticks, 10)
	}},
	{"temp_c", func(p apijson.Point) string { return fcell(p.Temp, "%.1f") }},
	{"setpoint_c", func(p apijson.Point) string { return fcell(p.Setpoint, "%.1f") }},
	{"heat_pct", func(p apijson.Point) string { return fcell(p.Heat, "%.0f") }},
}

// pointsTable is the points as right-aligned columns under a header.
func pointsTable(pts []apijson.Point) string {
	rows := [][]string{make([]string, len(pointCols))}
	widths := make([]int, len(pointCols))
	for i, c := range pointCols {
		rows[0][i], widths[i] = c.head, len(c.head)
	}
	for _, p := range pts {
		row := make([]string, len(pointCols))
		for i, c := range pointCols {
			row[i] = c.cell(p)
			widths[i] = max(widths[i], len(row[i]))
		}
		rows = append(rows, row)
	}
	var b strings.Builder
	for _, row := range rows {
		for i, s := range row {
			if i > 0 {
				b.WriteString("  ")
			}
			fmt.Fprintf(&b, "%*s", widths[i], s)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// bucketPoints folds pts into one point per span of run time, from 0:
// t_ms is the bucket's start, and every other field the last value the
// bucket has (a masked one is skipped), as levalog events --every does
// by default. Empty buckets are left out.
func bucketPoints(pts []apijson.Point, every time.Duration) []apijson.Point {
	var out []apijson.Point
	idx := int64(-1)
	last := func(cur, v *float64) *float64 {
		if v != nil {
			return v
		}
		return cur
	}
	for _, p := range pts {
		i := (time.Duration(p.TMs) * time.Millisecond).Nanoseconds() / every.Nanoseconds()
		if len(out) == 0 || i != idx {
			idx = i
			out = append(out, apijson.Point{TMs: (time.Duration(i) * every).Milliseconds()})
		}
		b := &out[len(out)-1]
		b.Temp, b.Setpoint, b.Pressure = last(b.Temp, p.Temp), last(b.Setpoint, p.Setpoint), last(b.Pressure, p.Pressure)
		b.Flow, b.Heat = last(b.Flow, p.Flow), last(b.Heat, p.Heat)
		b.PressureSetpoint, b.Volume = last(b.PressureSetpoint, p.PressureSetpoint), last(b.Volume, p.Volume)
		if p.Ticks != nil {
			b.Ticks = p.Ticks
		}
	}
	return out
}

func brewPoints(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "brew", "points", "brew points ID [--every SPAN]")
	c.fs.StringVar(&c.format, "format", "text", "output format: text, or json (one document: the array of points)")
	var every time.Duration
	c.fs.Var(systime.NewSpan(&every), "every", "one row per bucket of this systemd.time span of run time, each value the last one in it")
	if code, done := c.parse(args, 1); done {
		return code
	}
	id, err := idArg(c.args[0])
	if err != nil {
		return usageErr(e, "%v", err)
	}
	if c.fs.Changed("every") && every <= 0 {
		return usageErr(e, "--every: want a span above 0, not %q", systime.FormatSpan(every))
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	resp, raw, err := get(c.client, fmt.Sprintf("%s/api/brews/%d/points", c.base, id))
	if err != nil {
		return runErr(e, "%v", err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return noRecord(e, "brew", id)
	}
	var pts []apijson.Point
	if code := decodeReply(e, resp, raw, &pts); code != 0 {
		return code
	}
	if every > 0 {
		pts = bucketPoints(pts, every)
	}
	if c.asJSON() {
		return c.emit(orEmpty(pts))
	}
	if len(pts) == 0 {
		_, _ = fmt.Fprintln(e.stdout, "no points")
		return 0
	}
	_, _ = fmt.Fprint(e.stdout, pointsTable(pts))
	return 0
}
