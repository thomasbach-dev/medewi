package logview

import (
	"encoding/csv"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
)

// BucketLeadKeys are the keys --fields may name as leading columns of
// the --every text table.
var BucketLeadKeys = []string{"t", "wall", "run", "run_t"}

// BucketWriter writes bucket rows in one format; Close flushes.
type BucketWriter interface {
	Write(BucketRow) error
	Close() error
}

// NewBucketWriter returns a BucketWriter of format f on w. The columns
// are t, wall, then run and run_t when runCols, then reports and cols;
// jsonl and csv have src (the row's source path) after wall. Text is a
// table with a lowercase header, wall in loc ("-" without); a "# PATH"
// line (with "# notes: ..." for a capture with notes) when the source
// changes and "# xml: NAME" when the XML does start a new table, header
// repeated. csv has a header row; jsonl one object per row. jsonl and csv
// carry wall in UTC, null or empty without. noHeader (text only) leaves out
// the comment lines and the header row: the rows alone.
//
// lead, when not empty, names the text table's leading columns instead of
// t wall [run run_t] reports: any of BucketLeadKeys, in its order (run and
// run_t need runCols). csv and jsonl keep their columns.
func NewBucketWriter(w io.Writer, f Format, cols []BucketCol, runCols bool, loc *time.Location, noHeader bool, lead []string) BucketWriter {
	if loc == nil {
		loc = time.Local
	}
	header := []string{"t", "wall"}
	if runCols {
		header = append(header, "run", "run_t")
	}
	header = append(header, "reports")
	if f == FormatText && len(lead) > 0 {
		header = slices.Clone(lead)
	}
	for _, c := range cols {
		header = append(header, c.Name())
	}
	bw := &bucketWriter{f: f, w: w, header: header, runCols: runCols, loc: loc, noHeader: noHeader}
	if f == FormatText {
		bw.lead = lead
	}
	switch f {
	case FormatJSONL:
	case FormatCSV:
		bw.cw = csv.NewWriter(w)
		_ = bw.cw.Write(slices.Insert(slices.Clone(header), 2, "src"))
	default:
		bw.tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	}
	return bw
}

type bucketWriter struct {
	f        Format
	w        io.Writer
	tw       *tabwriter.Writer
	cw       *csv.Writer
	header   []string
	runCols  bool
	lead     []string // text: the named leading columns; nil: the fixed ones
	loc      *time.Location
	noHeader bool   // text: no comment lines, no header row
	started  bool   // text: a table is open
	path     string // text: the source and XML announced last
	xml      string
}

// textHead starts a new text table when r's source or XML differs from
// the last row's: the comment lines, then the header.
func (b *bucketWriter) textHead(r BucketRow) error {
	if b.started && r.Source.Path == b.path && r.XML == b.xml {
		return nil
	}
	if b.noHeader {
		b.started, b.path, b.xml = true, r.Source.Path, r.XML
		return nil
	}
	if err := b.tw.Flush(); err != nil { // the comments end a table
		return err
	}
	var s strings.Builder
	if !b.started || r.Source.Path != b.path {
		fmt.Fprintf(&s, "# %s\n", r.Source.Path)
		if r.Source.Notes != "" {
			writeNotes(&s, r.Source.Notes)
		}
	}
	if r.XML != b.xml {
		fmt.Fprintf(&s, "# xml: %s\n", orDash(r.XML))
	}
	b.started, b.path, b.xml = true, r.Source.Path, r.XML
	if _, err := io.WriteString(b.w, s.String()); err != nil {
		return err
	}
	_, err := fmt.Fprintln(b.tw, strings.Join(b.header, "\t"))
	return err
}

func (b *bucketWriter) Write(r BucketRow) error {
	run, runT := "", ""
	if r.Run != nil {
		run = strconv.Itoa(r.Run.N)
	}
	if r.RunT != nil {
		runT = seconds(*r.RunT)
	}
	reports := strconv.Itoa(r.Reports)
	nv := len(b.header) - len(r.Values)
	switch {
	case b.tw != nil:
		if err := b.textHead(r); err != nil {
			return err
		}
		wall := "-"
		if r.HasWall {
			wall = r.Wall.In(b.loc).Format(wallLayout)
		}
		if r.RunT != nil {
			runT = fmt.Sprintf("%.3f", roundMilli(*r.RunT))
		}
		lead := map[string]string{
			"t": fmt.Sprintf("%.3f", roundMilli(r.Start)), "wall": wall,
			"run": orDash(run), "run_t": orDash(runT), "reports": reports,
		}
		var cells []string
		if len(b.lead) > 0 {
			for _, k := range b.lead {
				cells = append(cells, lead[k])
			}
		} else {
			cells = []string{lead["t"], lead["wall"]}
			if b.runCols {
				cells = append(cells, lead["run"], lead["run_t"])
			}
			cells = append(cells, reports)
		}
		for _, v := range r.Values {
			cells = append(cells, aggTextCell(v))
		}
		_, err := fmt.Fprintln(b.tw, strings.Join(cells, "\t"))
		return err
	case b.cw != nil:
		wall := ""
		if r.HasWall {
			wall = utcWall(r.Wall)
		}
		rec := []string{seconds(r.Start), wall, r.Source.Path}
		if b.runCols {
			rec = append(rec, run, runT)
		}
		rec = append(rec, reports)
		for _, v := range r.Values {
			rec = append(rec, aggText(v))
		}
		return b.cw.Write(rec)
	}
	var o jsonObj
	o.raw("t", seconds(r.Start))
	if r.HasWall {
		o.str("wall", utcWall(r.Wall))
	} else {
		o.raw("wall", "null")
	}
	o.str("src", r.Source.Path)
	if b.runCols {
		o.raw("run", orNull(run))
		o.raw("run_t", orNull(runT))
	}
	o.raw("reports", reports)
	for i, v := range r.Values {
		o.agg(b.header[nv+i], v)
	}
	_, err := b.w.Write(o.line())
	return err
}

func (b *bucketWriter) Close() error {
	if b.tw != nil {
		if !b.started && !b.noHeader { // no row: the header alone
			_, _ = fmt.Fprintln(b.tw, strings.Join(b.header, "\t"))
		}
		return b.tw.Flush()
	}
	if b.cw != nil {
		b.cw.Flush()
		return b.cw.Error()
	}
	return nil
}
