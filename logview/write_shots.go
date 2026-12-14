package logview

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
)

// ShotColumns are the columns of WriteShots, in order.
var ShotColumns = []string{
	"run", "start", "t", "duration", "profile", "pi_s", "pi_ml", "pi_gap_s", "skips", "main_s",
	"flow_start", "flow_end", "flow_rise", "bar_start", "bar_end", "temp_start", "temp_end",
	"ready", "ready_s", "notes",
}

// WriteShots lists shots: text (START in loc, nil meaning time.Local;
// an unknown value is -), csv (unknown empty, skips space-separated,
// notes joined by "; ") or jsonl (unknown null, skips and notes arrays).
func WriteShots(w io.Writer, f Format, shots []Shot, loc *time.Location) error {
	if loc == nil {
		loc = time.Local
	}
	opt := func(p *float64) string {
		if p == nil {
			return ""
		}
		return FormatNum(*p)
	}
	switch f {
	case FormatJSONL:
		for _, s := range shots {
			var o jsonObj
			start := ""
			if !s.Run.Start.IsZero() {
				start = utcWall(s.Run.Start)
			}
			o.raw("run", strconv.Itoa(s.Run.N))
			o.strOrNull("start", start)
			o.raw("t", seconds(s.Run.First.Offset))
			o.raw("duration", seconds(s.Run.Duration))
			o.strOrNull("profile", s.Profile)
			for _, c := range []struct {
				k string
				v *float64
			}{{"pi_s", s.PIS}, {"pi_ml", s.PIML}, {"pi_gap_s", s.PIGapS}} {
				o.raw(c.k, orNull(opt(c.v)))
			}
			skips := make([]string, len(s.Skips))
			for i, v := range s.Skips {
				skips[i] = FormatNum(round3(v))
			}
			o.raw("skips", "["+strings.Join(skips, ",")+"]")
			for _, c := range []struct {
				k string
				v *float64
			}{
				{"main_s", s.MainS},
				{"flow_start", s.FlowStart},
				{"flow_end", s.FlowEnd},
				{"flow_rise", s.FlowRise},
				{"bar_start", s.BarStart},
				{"bar_end", s.BarEnd},
				{"temp_start", s.TempStart},
				{"temp_end", s.TempEnd},
			} {
				o.raw(c.k, orNull(opt(c.v)))
			}
			o.strOrNull("ready", s.Ready)
			o.raw("ready_s", orNull(opt(s.ReadyS)))
			notes := s.Notes
			if notes == nil {
				notes = []string{}
			}
			b, err := json.Marshal(notes)
			if err != nil {
				return err
			}
			o.raw("notes", string(b))
			if _, err := w.Write(o.line()); err != nil {
				return err
			}
		}
		return nil
	case FormatCSV:
		cw := csv.NewWriter(w)
		_ = cw.Write(ShotColumns)
		for _, s := range shots {
			start := ""
			if !s.Run.Start.IsZero() {
				start = utcWall(s.Run.Start)
			}
			_ = cw.Write(shotCells(s, start, opt, " ", "; "))
		}
		cw.Flush()
		return cw.Error()
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, strings.ToUpper(strings.Join(ShotColumns, "\t")))
	for _, s := range shots {
		start := ""
		if !s.Run.Start.IsZero() {
			start = s.Run.Start.In(loc).Format(wallLayout)
		}
		cells := shotCells(s, start, opt, ",", "; ")
		cells[2] = fmt.Sprintf("%.3f", s.Run.First.Offset.Seconds())
		if len(s.Skips) > 0 {
			sk := make([]string, len(s.Skips))
			for i, v := range s.Skips {
				sk[i] = fmt.Sprintf("%.1f", v)
			}
			cells[8] = strings.Join(sk, ",")
		}
		for i, c := range cells {
			switch {
			case c == "":
				cells[i] = "-"
			case i == 4 || i == len(cells)-1:
				cells[i] = textQuote(c)
			}
		}
		_, _ = fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}
	return tw.Flush()
}

// shotCells are the cells of s in ShotColumns order, unknown values
// empty; skips and notes joined by sep and nsep.
func shotCells(s Shot, start string, opt func(*float64) string, sep, nsep string) []string {
	skips := make([]string, len(s.Skips))
	for i, v := range s.Skips {
		skips[i] = FormatNum(round3(v))
	}
	return []string{
		strconv.Itoa(s.Run.N), start, seconds(s.Run.First.Offset), seconds(s.Run.Duration), s.Profile,
		opt(s.PIS), opt(s.PIML), opt(s.PIGapS), strings.Join(skips, sep), opt(s.MainS),
		opt(s.FlowStart), opt(s.FlowEnd), opt(s.FlowRise), opt(s.BarStart), opt(s.BarEnd),
		opt(s.TempStart), opt(s.TempEnd), s.Ready, opt(s.ReadyS), strings.Join(s.Notes, nsep),
	}
}
