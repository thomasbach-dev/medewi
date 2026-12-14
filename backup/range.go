package backup

import (
	"fmt"
	"math"
	"strings"
)

// Range is what the machine's menu offers for an entry, in the entry's
// unit (the one Encode takes and Format prints): Min to Max, or with
// Names one of a few named values (value i is Names[i]). An entry
// without a Range takes every value its encoding can store.
type Range struct {
	Min, Max float64
	Off      string   // the menu's form of 0, which it offers besides Min-Max ("-"); "" if none
	Names    []string // named values from 0; Min and Max are then not used
	Unit     string   // for people: "g"
	Source   string   // the manual's page, or "menu, DATE": the lowest and highest value the encoder offered
}

// holds reports whether value lies in the range.
func (r Range) holds(value float64) bool {
	const eps = 1e-9
	if r.Names != nil {
		i := math.Round(value)
		return math.Abs(value-i) < eps && i >= 0 && int(i) < len(r.Names)
	}
	if r.Off != "" && math.Abs(value) < eps {
		return true
	}
	return value >= r.Min-eps && value <= r.Max+eps
}

// text is the range for people, its numbers formatted by e:
// "0.2–1.0 g", "0 (-), 0.1–1.0 bar", "0 STOP, 1 SUSTAIN".
func (r Range) text(e Entry) string {
	if r.Names != nil {
		parts := make([]string, len(r.Names))
		for i, n := range r.Names {
			parts[i] = fmt.Sprintf("%d %s", i, n)
		}
		return strings.Join(parts, ", ")
	}
	s := e.Format(r.Min) + "–" + e.Format(r.Max)
	if r.Off != "" {
		s = "0 (" + r.Off + "), " + s
	}
	return withUnit(s, r.Unit)
}

func withUnit(s, unit string) string {
	if unit == "" {
		return s
	}
	return s + " " + unit
}

// Range returns the range of the entry with the MCu path.
func (l Layout) Range(path string) (Range, bool) {
	r, ok := l.Ranges[path]
	return r, ok
}

// RangeText is the range of e for people ("0.2–1.0 g") and its source
// ("menu, 2026-12-07"); both "" when e has none.
func (l Layout) RangeText(e Entry) (text, source string) {
	r, ok := l.Ranges[e.MCuPath]
	if !ok || e.MCuPath == "" {
		return "", ""
	}
	return r.text(e), r.Source
}

// RangeError is a value outside its entry's Range.
type RangeError struct {
	Path  string
	Value float64
	Entry Entry
	Range Range
}

func (e *RangeError) Error() string {
	v := "-"
	if !math.IsNaN(e.Value) {
		v = withUnit(e.Entry.Format(e.Value), e.Range.Unit)
	}
	if e.Range.Names != nil {
		return fmt.Sprintf("%s: %s is not one of %s (%s)", e.Path, v, e.Range.text(e.Entry), e.Range.Source)
	}
	return fmt.Sprintf("%s: %s is outside %s (%s)", e.Path, v, e.Range.text(e.Entry), e.Range.Source)
}

// Text is the range with its source: "0.2–1.0 g (menu, 2026-12-07)".
func (e *RangeError) Text() string {
	return fmt.Sprintf("%s (%s)", e.Range.text(e.Entry), e.Range.Source)
}

// checkRange returns a *RangeError when raw, the entry's new raw value,
// lies outside the range of path; nil when it lies inside or the path
// has no range.
func (l Layout) checkRange(e Entry, path string, raw uint32) *RangeError {
	r, ok := l.Ranges[path]
	if !ok {
		return nil
	}
	v := math.NaN() // not set
	if raw >= e.Sub {
		v = float64(raw-e.Sub) * e.Scale
	}
	if math.IsNaN(v) && r.Off != "" || !math.IsNaN(v) && r.holds(v) {
		return nil
	}
	return &RangeError{Path: path, Value: v, Entry: e, Range: r}
}
