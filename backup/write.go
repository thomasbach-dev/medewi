package backup

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"strings"
)

// Checksum describes the settings checksum of a layout: the byte at
// Offset is an XOR over the settings, and [From, To) is the part of the
// image known to be covered. The zero Checksum means none is known.
type Checksum struct{ Offset, From, To int }

// EncodeMCm writes img the way the machine sends an MCm dump: Intel HEX
// data records of 16 bytes from address 0, upper-case, one per line, and
// the firmware's end record (one digit short of the Intel HEX one), so an
// unedited image gives the backup file back byte for byte. With
// standardEOF the end record is the Intel HEX ":00000001FF".
func EncodeMCm(img []byte, standardEOF bool) []byte {
	var b bytes.Buffer
	for addr := 0; addr < len(img); addr += 16 {
		data := img[addr:min(addr+16, len(img))]
		rec := append([]byte{byte(len(data)), byte(addr >> 8), byte(addr), 0}, data...)
		var sum byte
		for _, c := range rec {
			sum += c
		}
		fmt.Fprintf(&b, ":%X%02X\n", rec, -sum)
	}
	if standardEOF {
		b.WriteString(hexEOF + "\n")
	} else {
		b.WriteString(hexEOFFirmware + "\n")
	}
	return b.Bytes()
}

// Encode turns a value as the MCu prints it (a number, a unit after it
// is ignored; a typed entry takes its own text form, see typed.go) into
// the entry's raw integer. "-" is "not set" (raw 0) for
// an entry with a Sub. The value must be a multiple of Scale, not
// negative, and fit the entry's width. Set takes the menu's words and
// "-" for more entries (Layout.Unset, Layout.Words, Layout.Switches).
func (e Entry) Encode(value string) (uint32, error) {
	w := e.Width()
	if w == 0 {
		return 0, fmt.Errorf("unknown type %q", e.Type)
	}
	if raw, ok, err := e.encodeTyped(value); ok {
		return raw, err
	}
	value = strings.TrimSpace(value)
	if value == "-" {
		if e.Sub == 0 {
			return 0, errors.New(`"-" (not set) is not known for this entry`)
		}
		return 0, nil
	}
	v, ok := leadingNumber(value)
	if !ok {
		return 0, fmt.Errorf("%q is not a number", value)
	}
	if v < 0 {
		return 0, fmt.Errorf("%s is negative", value)
	}
	steps := math.Round(v / e.Scale)
	if math.Abs(steps*e.Scale-v) > 1e-9 {
		return 0, fmt.Errorf("%s is not a multiple of %s", value, e.Format(e.Scale))
	}
	if limit := float64(uint64(1)<<(8*w) - 1); steps+float64(e.Sub) > limit {
		return 0, fmt.Errorf("%s does not fit %s (at most %s)", value, e.Type,
			e.Format((limit-float64(e.Sub))*e.Scale))
	}
	return uint32(steps) + e.Sub, nil
}

// Set writes value into the entry of img that has the MCu path, and
// XORs the change into the checksum byte. It refuses, leaving img as it
// was: a path without an entry, an entry of confidence "guess", a value
// Encode rejects, a value that would change the entry to one outside
// its Range (a *RangeError),
// and a change to a byte outside the region the checksum is known to
// cover (the state block lies outside it).
func (l Layout) Set(img []byte, path, value string) (Entry, error) {
	e, _, err := l.SetWith(img, path, value, false)
	return e, err
}

// SetWith is Set; with allowOutOfRange it writes a value outside the
// entry's Range too and returns its *RangeError as out (nil for a value
// inside). Every other refusal stays.
func (l Layout) SetWith(img []byte, path, value string, allowOutOfRange bool) (e Entry, out *RangeError, err error) {
	e, found := l.entry(img, path)
	if !found {
		return Entry{}, nil, fmt.Errorf("no EEPROM entry for the path %q", path)
	}
	fail := func(format string, a ...any) (Entry, *RangeError, error) {
		return Entry{}, nil, fmt.Errorf("%s: %s", path, fmt.Sprintf(format, a...))
	}
	if e.Confidence == "guess" {
		return fail("the entry at %#04x is a guess", e.Offset)
	}
	raw, err := l.encode(e, value)
	if err != nil {
		return fail("%v", err)
	}
	if e.Offset+e.Width() > len(img) {
		return fail("the entry at %#04x lies past the image", e.Offset)
	}
	// A value that leaves the bytes as they are is not put there by
	// this edit: no range check.
	if old, _, _ := e.Decode(img); old != raw {
		out = l.checkRange(e, path, raw)
	}
	if out != nil && !allowOutOfRange {
		return Entry{}, nil, out
	}
	cs := l.Checksum
	var sum byte
	for i := 0; i < e.Width(); i++ {
		off, b := e.Offset+i, byte(raw>>(8*i))
		if img[off] == b {
			continue
		}
		if off < cs.From || off >= cs.To || cs.Offset >= len(img) {
			return fail("byte %#04x is outside the region the checksum is known to cover", off)
		}
		sum ^= img[off] ^ b
	}
	for i := 0; i < e.Width(); i++ {
		img[e.Offset+i] = byte(raw >> (8 * i))
	}
	if sum != 0 {
		img[cs.Offset] ^= sum
	}
	return e, out, nil
}

// encode is Encode with the menu's forms the layout knows for the entry's
// path: "-" for 0 where Unset lists it, and a word of words (any case)
// for its value. A value that is no number and no such form is refused
// with the words there are.
func (l Layout) encode(e Entry, value string) (uint32, error) {
	v := strings.TrimSpace(value)
	if l.Unset[e.MCuPath] && e.Sub == 0 && IsUnset(v) {
		return 0, nil
	}
	words := l.words(e.MCuPath)
	for i, w := range words {
		if w != "" && strings.EqualFold(v, w) {
			return e.Encode(e.Format(float64(i)))
		}
	}
	raw, err := e.Encode(value)
	if _, isNumber := leadingNumber(v); err != nil && !isNumber && len(words) > 0 {
		var known []string
		for _, w := range words {
			if w != "" {
				known = append(known, w)
			}
		}
		return 0, fmt.Errorf("%q is no value: want a number or one of %s (any case)", v, strings.Join(known, ", "))
	}
	return raw, err
}

// switchWords are the words of a switch: 0 off, 1 on.
var switchWords = []string{"off", "on"}

// words returns the menu's words for the values of the entry with the
// MCu path: off and on for a switch, the Names of its range, or its
// Words.
func (l Layout) words(path string) []string {
	if l.Switches[path] {
		return switchWords
	}
	if r, ok := l.Ranges[path]; ok && r.Names != nil {
		return r.Names
	}
	return l.Words[path]
}

// entry returns the entry of img with the MCu path.
func (l Layout) entry(img []byte, path string) (Entry, bool) {
	for _, c := range l.At(img) {
		if path != "" && c.MCuPath == path {
			return c, true
		}
	}
	return Entry{}, false
}
