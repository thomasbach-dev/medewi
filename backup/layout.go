package backup

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Entry is one known value in the EEPROM image (MCm).
type Entry struct {
	Offset     int
	Type       string // "u8", "u16", "u24", or a typed entry (typed.go)
	Scale      float64
	Sub        uint32 // value = (raw - Sub) * Scale; with Sub > 0, raw 0 means "not set"
	Name       string // our words
	MCuPath    string // "" if none
	Compare    bool   // MCu value is a number to check against the EEPROM
	Confidence string // "confirmed", "likely", "guess"
	Evidence   string // one line
}

// Layout is the set of known entries for one firmware version. Entries
// sit at fixed offsets; the entries of State sit in a block the firmware
// moves, and the entries of Tables hold data only once a test ran, so
// use At to get the entries of one image.
type Layout struct {
	Firmware string
	Entries  []Entry
	State    Block
	Tables   []Table
	Checksum Checksum
	Ordered  []Ordered
	Ranges   map[string]Range // by MCu path; see Range
	// Unset lists, by MCu path, the entries without a Sub whose raw 0
	// the menu shows as "-" (with its unit, "-°"): Set takes that form
	// for 0. An entry with a Sub takes "-" anyway.
	Unset map[string]bool
	// Words are, by MCu path, the menu's words for an entry's values
	// 0, 1, ... ("" where none is known): Set takes a word, in any case,
	// for its value. The Names of a Range are words too.
	Words map[string][]string
	// Switches lists, by MCu path, the entries the menu shows as a
	// switch: raw 1 is on, 0 off. Set takes "on" and "off", in any case,
	// for them (their words, see words).
	Switches map[string]bool
}

// Table is the curve a test program stores: one entry per phase angle,
// at fixed offsets, with the angle in the entry's name. The angles are
// not stored; they follow from the index. The entries hold data only
// when the flag byte at Flag reads 1.
type Table struct {
	Flag    int
	Entries []Entry
}

// Ran reports whether img holds the table's data: its flag byte reads 1.
func (t Table) Ran(img []byte) bool {
	return t.Flag >= 0 && t.Flag < len(img) && img[t.Flag] == 1
}

// Block is a group of entries the firmware keeps together and moves
// within the region [From, To) of the image; the rest of the region is
// zero. The Offset of its entries counts from the block's start. An
// entry of the block without an MCuPath is a counter, which the firmware
// changes as the machine runs; one with an MCuPath is a setpoint. The
// zero Block means the layout has none.
type Block struct {
	From, To int
	Size     int
	Entries  []Entry
}

// Find returns the offset of the block in img: the first non-zero byte
// of the region. ok is false when the region is empty, lies past the
// image, or holds non-zero bytes outside one block.
func (b Block) Find(img []byte) (base int, ok bool) {
	if b.Size == 0 || b.To > len(img) {
		return 0, false
	}
	base = b.From
	for base < b.To && img[base] == 0 {
		base++
	}
	if base+b.Size > b.To {
		return 0, false
	}
	for _, v := range img[base+b.Size : b.To] {
		if v != 0 {
			return 0, false
		}
	}
	return base, true
}

// at returns the block's entries with absolute offsets for a block at base.
func (b Block) at(base int) []Entry {
	out := make([]Entry, len(b.Entries))
	for i, e := range b.Entries {
		e.Offset += base
		out[i] = e
	}
	return out
}

// StateEntry returns the entry of the state block that starts at offset
// off of img, with off as its Offset, and whether it is a counter. ok is
// false when img holds no block or no entry of the block starts at off.
func (l Layout) StateEntry(img []byte, off int) (e Entry, counter, ok bool) {
	base, found := l.State.Find(img)
	if !found {
		return Entry{}, false, false
	}
	for _, e := range l.State.at(base) {
		if e.Offset == off {
			return e, e.MCuPath == "", true
		}
	}
	return Entry{}, false, false
}

// At returns the entries of img ordered by offset: the fixed ones, the
// state block's entries where it sits (when img holds the block) and the
// entries of each table whose test ran.
func (l Layout) At(img []byte) []Entry {
	lists := [][]Entry{l.Entries}
	if base, ok := l.State.Find(img); ok {
		lists = append(lists, l.State.at(base))
	}
	for _, t := range l.Tables {
		if t.Ran(img) {
			lists = append(lists, t.Entries)
		}
	}
	if len(lists) == 1 {
		return l.Entries
	}
	return sorted(lists...)
}

// LayoutFor returns the known layout for a firmware version.
func LayoutFor(firmware string) (Layout, bool) {
	if firmware == "3.2" {
		return layout32, true
	}
	return Layout{}, false
}

// Width is the entry's size in bytes.
func (e Entry) Width() int {
	switch e.Type {
	case "u8":
		return 1
	case "u16":
		return 2
	case "u24":
		return 3
	}
	return typedWidth(e.Type)
}

// Decode reads the entry little-endian from img. ok is false when the
// entry lies (partly) past the image. value is NaN when the entry has a
// Sub and raw lies below it: 0 means "not set", anything else is an
// encoding the layout does not know.
func (e Entry) Decode(img []byte) (raw uint32, value float64, ok bool) {
	w := e.Width()
	if w == 0 || e.Offset < 0 || e.Offset+w > len(img) {
		return 0, 0, false
	}
	for i := w - 1; i >= 0; i-- {
		raw = raw<<8 | uint32(img[e.Offset+i])
	}
	if raw < e.Sub {
		return raw, math.NaN(), true
	}
	return raw, float64(raw-e.Sub) * e.Scale, true
}

// leadingNumber parses the number at the start of s, ignoring any unit.
func leadingNumber(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	end := 0
	for end < len(s) && (s[end] >= '0' && s[end] <= '9' || s[end] == '.' ||
		end == 0 && (s[end] == '-' || s[end] == '+')) {
		end++
	}
	f, err := strconv.ParseFloat(s[:end], 64)
	return f, err == nil
}

// CrossCheck compares the MCu value of each entry that has an MCuPath
// with the value decoded from the EEPROM image. Entries missing from
// either side, or with a non-numeric MCu value, are skipped; a typed
// entry compares the MCu's text with its own form (typed.go).
func CrossCheck(u *MCu, m *MCm, l Layout) []Problem {
	var probs []Problem
	for _, e := range l.At(m.Image) {
		if e.MCuPath == "" || !e.Compare {
			continue
		}
		s, ok := u.Lookup(e.MCuPath)
		if !ok {
			continue
		}
		raw, got, ok := e.Decode(m.Image)
		if !ok || math.IsNaN(got) && raw != 0 {
			continue
		}
		var bad bool
		if e.OwnUnit() {
			match, known := e.matchesTyped(s.Value, got)
			if !known {
				continue
			}
			bad = !match
		} else {
			want, ok := leadingNumber(s.Value)
			if !ok {
				continue
			}
			bad = math.IsNaN(got) || math.Abs(want-got) > e.Scale/2+1e-9
		}
		if bad {
			probs = append(probs, Problem{Line: s.Line, Kind: KindPair, Text: fmt.Sprintf(
				"%s: MCu says %s, EEPROM %#04x says %s", e.MCuPath, strings.TrimSpace(s.Value),
				e.Offset, orNotSet(e.Format(got)))})
		}
	}
	return probs
}

// Format prints value with the decimals implied by Scale (0.1 -> 1, 1 -> 0),
// and nothing for a value Decode could not give.
func (e Entry) Format(value float64) string {
	if math.IsNaN(value) {
		return ""
	}
	if s, ok := e.formatTyped(value); ok {
		return s
	}
	dec := 0
	for s := e.Scale; s > 0 && s < 1-1e-9 && dec < 6; s *= 10 {
		dec++
	}
	return strconv.FormatFloat(value, 'f', dec, 64)
}

func orNotSet(s string) string {
	if s == "" {
		return "it is not set"
	}
	return s
}
