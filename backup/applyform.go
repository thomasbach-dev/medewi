package backup

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
)

// FormValue is one setting of the apply form: an MCu path and its value
// as Set takes it.
type FormValue struct{ Path, Value string }

// ApplyForm lists the settings of img an apply can set, in the form
// medewictl apply --json takes: the entries with an MCu path starting
// with prefix, not a guess, and with a byte in the region the checksum
// is known to cover (Set changes no byte outside it). Each value is formed from the image's bytes so that Set
// encodes it back to the same bytes: applied again, it changes nothing.
// A path two entries share is listed once, with the entry Set writes.
// The order is the MCu's menu (u may be nil); paths u lacks come last,
// in the image's order. An entry whose bytes no value of Set gives back
// is left out, with a note "PATH: why".
func (l Layout) ApplyForm(u *MCu, img []byte, prefix string) (vals []FormValue, notes []string) {
	cs := l.Checksum
	seen := map[string]bool{}
	for _, e := range l.At(img) {
		p := e.MCuPath
		if p == "" || seen[p] || !strings.HasPrefix(p, prefix) || e.Confidence == "guess" ||
			e.Offset+e.Width() <= cs.From || e.Offset >= cs.To || e.Offset+e.Width() > len(img) {
			continue
		}
		seen[p] = true
		raw, v, _ := e.Decode(img)
		var candidates []string
		switch {
		case math.IsNaN(v) && raw == 0:
			candidates = []string{"-"}
		case math.IsNaN(v):
		case e.Type == "mmss16" && raw%10 != 0:
			// A time with tenths is written in seconds ("2.5s"), not as
			// Format shows it ("00m:02.5s"), which Encode takes too.
			candidates = []string{strconv.FormatFloat(v, 'f', 1, 64) + "s"}
		default:
			candidates = []string{e.Format(v)}
		}
		i := slices.IndexFunc(candidates, func(c string) bool {
			got, err := e.Encode(c)
			return err == nil && got == raw
		})
		if i < 0 {
			notes = append(notes, fmt.Sprintf("%s: raw %d at %#04x is no value the menu sets; left out", p, raw, e.Offset))
			continue
		}
		vals = append(vals, FormValue{Path: p, Value: candidates[i]})
	}
	line := func(path string) int {
		if u != nil {
			if s, ok := u.Lookup(path); ok {
				return s.Line
			}
		}
		return math.MaxInt
	}
	slices.SortStableFunc(vals, func(a, b FormValue) int { return cmp.Compare(line(a.Path), line(b.Path)) })
	return vals, notes
}

// WriteApplyForm writes vals as one JSON object of strings, in their
// order, one setting per line, indented by two spaces.
func WriteApplyForm(w io.Writer, vals []FormValue) error {
	if len(vals) == 0 {
		_, err := io.WriteString(w, "{}\n")
		return err
	}
	str := func(s string) []byte {
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(s) // a string always encodes
		return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
	}
	var b bytes.Buffer
	b.WriteString("{\n")
	for i, v := range vals {
		fmt.Fprintf(&b, "  %s: %s", str(v.Path), str(v.Value))
		if i < len(vals)-1 {
			b.WriteByte(',')
		}
		b.WriteByte('\n')
	}
	b.WriteString("}\n")
	_, err := w.Write(b.Bytes())
	return err
}
