package restore

import (
	"bytes"
	"strconv"
	"strings"

	"github.com/thomasbach-dev/medewi/backup"
)

// Row is one differing EEPROM row of a compare.
type Row struct {
	Key, Label string // "0x0123", what it is
	Sent, Read string
	Counter    bool // a counter of the state block
}

// Comparison is the result of Compare.
type Comparison struct {
	Identical    bool
	OnlyCounters bool // not identical, and every row is a counter
	Rows         []Row
}

// Compare compares the image sent with the image read back, naming the
// rows with the layout for firmware when there is one.
func Compare(sent, read []byte, firmware string) Comparison {
	l, haveLayout := backup.LayoutFor(firmware)
	return CompareLayout(sent, read, l, haveLayout)
}

// CompareLayout is Compare with the layout given. OnlyCounters is true
// only when there is at least one row and every row is a counter. The
// "at least one row" is a guard: backup.Diff gives a row for every
// difference today (also "only in A/B" rows for images of unequal
// length), but images that differ must never pass as "only counters"
// should a difference ever yield no row.
func CompareLayout(sent, read []byte, l backup.Layout, haveLayout bool) Comparison {
	if bytes.Equal(sent, read) {
		return Comparison{Identical: true}
	}
	if !haveLayout {
		l = backup.Layout{}
	}
	a := &backup.Backup{MCm: &backup.MCm{Image: sent}}
	b := &backup.Backup{MCm: &backup.MCm{Image: read}}
	var cmp Comparison
	counters := true
	for _, c := range backup.Diff(a, b, l, haveLayout) {
		if c.Section != "eeprom" {
			continue
		}
		label, counter := rowLabel(c, l, sent, read)
		counters = counters && counter
		cmp.Rows = append(cmp.Rows, Row{Key: c.Key, Label: label, Sent: c.A, Read: c.B, Counter: counter})
	}
	cmp.OnlyCounters = len(cmp.Rows) > 0 && counters
	return cmp
}

// rowLabel names what a row of backup.Diff's EEPROM rows is, and says
// whether it is a counter of the state block. The rows of the block's
// entries carry the read image's offsets; Diff names them only when both
// images hold the block.
func rowLabel(c backup.Change, l backup.Layout, sent, read []byte) (label string, counter bool) {
	off, err := strconv.ParseInt(c.Key, 0, 0)
	if err != nil {
		return c.Note, false
	}
	_, inSent := l.State.Find(sent)
	base, inRead := l.State.Find(read)
	switch {
	case c.Note == "state block moved":
		return "(the state block moved)", false
	case strings.HasPrefix(c.Note, "in the state block"):
		return "(no known entry) " + c.Note, false
	case c.Note == "" && inSent && inRead && int(off) >= base && int(off) < base+l.State.Size:
		return "(no known entry) in the state block", false
	case c.Note == "":
		return "(no known entry)", false
	}
	if inSent && inRead {
		if _, counter, ok := l.StateEntry(read, int(off)); ok {
			if counter {
				return c.Note + "; a counter in the state block", true
			}
			return c.Note + "; a setpoint in the state block", false
		}
	}
	return c.Note, false
}
