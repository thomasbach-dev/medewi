package logview

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
)

const wallLayout = "2006-01-02 15:04:05.000"

// linePrefix is the T WALL DIR EVENT part of a text line.
func linePrefix(e *Entry, loc *time.Location) string {
	return strings.Join([]string{
		leadCol("t", e, nil, loc), leadCol("wall", e, nil, loc),
		leadCol("dir", e, nil, loc), leadCol("event", e, nil, loc),
	}, " ")
}

// LeadKeys are the keys of the columns that lead a text line: by default
// T WALL DIR EVENT, and RUN RUN_T with RunCols. When Fields names any of
// them, those named lead instead, in Fields' order.
var LeadKeys = []string{"t", "wall", "dir", "event", "run", "run_t"}

// leadCol is one leading column of r's line, as the fixed prefix prints
// it (padded to its width).
func leadCol(key string, e *Entry, r *Row, loc *time.Location) string {
	switch key {
	case "t":
		return fmt.Sprintf("%10.3f", e.Offset.Seconds())
	case "wall":
		if !e.HasWall {
			return "-"
		}
		return e.Wall.In(loc).Format(wallLayout)
	case "dir":
		return fmt.Sprintf("%-4s", string(e.Dir))
	case "event":
		kind := string(e.Kind)
		if e.Glued {
			kind += "+"
		}
		return fmt.Sprintf("%-8s", kind)
	case "run":
		run := "-"
		if r != nil && r.Run != nil {
			run = strconv.Itoa(r.Run.N)
		}
		return fmt.Sprintf("%-3s", run)
	case "run_t":
		runT := "-"
		if r != nil && r.RunT != nil {
			runT = strconv.FormatFloat(roundMilli(*r.RunT), 'f', 3, 64)
		}
		return fmt.Sprintf("%6s", runT)
	}
	return ""
}

// leadFields are the keys of fields that are leading columns, in order.
func leadFields(fields []string) []string {
	var out []string
	for _, k := range fields {
		if slices.Contains(LeadKeys, k) {
			out = append(out, k)
		}
	}
	return out
}

func entryText(e *Entry) string {
	switch {
	case e.Err != nil:
		return strconv.Quote(string(e.Raw)) + "  # error: " + e.Err.Error()
	case e.Kind == KindRedacted:
		return redactedText(e)
	case e.Frame != nil:
		bkl := 0
		if e.Frame.Backlight {
			bkl = 1
		}
		return fmt.Sprintf("bkl=%d key=%s layout=%s |%s|%s|%s|%s|", bkl, frameByte(e.Frame.Key), frameByte(e.Frame.Layout),
			e.Frame.Rows[0], e.Frame.Rows[1], e.Frame.Rows[2], e.Frame.Rows[3])
	}
	return rawText(e.Raw)
}

// frameByte shows a frame's key or layout byte: a digit as itself, any
// other byte as its Latin-1 character.
func frameByte(c byte) string { return latin1([]byte{c}) }

func redactedText(e *Entry) string {
	return fmt.Sprintf("dump redacted (%d lines)", e.Count)
}

// rawText returns b as it is when every byte is printable ASCII or Latin-1
// (0xA0-0xFF, converted to runes so the output is valid UTF-8), else quoted.
func rawText(b []byte) string {
	for _, c := range b {
		if c < 0x20 || (c >= 0x7f && c < 0xa0) {
			return strconv.Quote(string(b))
		}
	}
	return latin1(b)
}

// writeNotes writes capture notes as "# notes: " comment lines, one per
// line of notes, continuation lines aligned under the first.
func writeNotes(b *strings.Builder, notes string) {
	for i, l := range strings.Split(strings.TrimRight(notes, "\n"), "\n") {
		if i == 0 {
			fmt.Fprintf(b, "# notes: %s\n", l)
		} else {
			fmt.Fprintf(b, "#        %s\n", l)
		}
	}
}

// textWriter writes T WALL DIR EVENT [RUN RUN_T], then src, src_end and xml
// when Fields names them, then the entry's text; reports as key=value. A
// "# PATH" line precedes a change of source, followed by "# notes: …" for
// a capture with notes; "# xml: NAME" precedes a change of XML (none of
// them with NoHeader).
type textWriter struct {
	base
	w       io.Writer
	started bool
	path    string
	xml     string
	src     SourceInfo // the source announced last
	lead    []string   // the leading columns Fields names (leadFields)
}

func (t *textWriter) Source(s SourceInfo) { t.src = s }

func (t *textWriter) Write(r Row) error {
	e := r.Entry
	var b strings.Builder
	if !t.started || e.Path != t.path {
		if !t.opt.NoHeader {
			fmt.Fprintf(&b, "# %s\n", e.Path)
			if t.src.Path == e.Path && t.src.Notes != "" {
				writeNotes(&b, t.src.Notes)
			}
		}
		t.path = e.Path
	}
	if e.XML != t.xml {
		if !t.opt.NoHeader {
			fmt.Fprintf(&b, "# xml: %s\n", orDash(e.XML))
		}
		t.xml = e.XML
	}
	t.started = true

	var parts []string
	for _, k := range t.lead {
		parts = append(parts, leadCol(k, e, &r, t.opt.Loc))
	}
	if len(t.lead) == 0 {
		parts = append(parts, linePrefix(e, t.opt.Loc))
	}
	if t.opt.RunCols && len(t.lead) == 0 {
		parts = append(parts, leadCol("run", e, &r, t.opt.Loc), leadCol("run_t", e, &r, t.opt.Loc))
	}
	for _, k := range t.opt.Fields {
		switch k {
		case "src":
			parts = append(parts, "src="+srcRef(e.Path, e.Src))
		case "src_end":
			end := "-"
			if e.SrcEnd != e.Src {
				end = srcRef(e.Path, e.SrcEnd)
			}
			parts = append(parts, "src_end="+end)
		case "xml":
			parts = append(parts, "xml="+orDash(e.XML))
		}
	}
	if e.Kind == KindReport && e.Record != nil && e.Spec != nil {
		fields, err := t.reportText(e)
		if err != nil {
			return err
		}
		parts = append(parts, fields...)
	} else {
		parts = append(parts, entryText(e))
	}
	line := strings.TrimRight(strings.Join(parts, " "), " ")
	if len(t.lead) > 0 { // named columns: no padding before the first
		line = strings.TrimLeft(line, " ")
	}
	b.WriteString(line)
	b.WriteByte('\n')
	_, err := io.WriteString(t.w, b.String())
	return err
}

func (t *textWriter) reportText(e *Entry) ([]string, error) {
	sc, err := t.specCols(e.Spec)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, k := range t.reportKeys(sc) {
		if k == "pump" {
			p := pumpByte(e)
			if p == '?' && t.opt.HideMasked {
				continue
			}
			out = append(out, "pump="+string(p))
			continue
		}
		v, ok := t.field(e, sc, k)
		switch {
		case !ok || v.masked && t.opt.HideMasked:
		case v.masked:
			out = append(out, k+"=?")
		case v.num:
			out = append(out, k+"="+v.s)
		default:
			out = append(out, k+"="+textQuote(v.s))
		}
	}
	return out, nil
}

// textQuote quotes s when it would not read back as one key=value token.
func textQuote(s string) string {
	if s == "" || strings.ContainsAny(s, " \t\"") {
		return strconv.Quote(s)
	}
	return s
}

func (t *textWriter) Close() error { return nil }
