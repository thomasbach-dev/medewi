package main

import (
	"io"

	"github.com/thomasbach-dev/medewi/backup"
)

// flagOutOfRange marks a show row whose value lies outside the range
// the menu offers (see backup.Layout.OutOfRange).
const flagOutOfRange = "out-of-range"

// outOfRange returns the entries of b's EEPROM image outside their
// range, by MCu path; nil without an intact image or a layout.
func outOfRange(b *backup.Backup, firmware string) map[string]*backup.RangeError {
	if b.MCm == nil || len(b.MCm.Problems) > 0 {
		return nil
	}
	l, ok := backup.LayoutFor(fwOf(b, firmware))
	if !ok {
		return nil
	}
	out := map[string]*backup.RangeError{}
	for _, re := range l.OutOfRange(b.MCm.Image) {
		out[re.Path] = re
	}
	return out
}

// warnOutOfRange prints one warning per entry of b's image outside its
// range; the exit code does not depend on it.
func warnOutOfRange(stderr io.Writer, b *backup.Backup, firmware string) {
	if b.MCm == nil || len(b.MCm.Problems) > 0 {
		return
	}
	l, ok := backup.LayoutFor(fwOf(b, firmware))
	if !ok {
		return
	}
	for _, re := range l.OutOfRange(b.MCm.Image) {
		warn(stderr, "%s: %s", shortSrc(b.Src), re.Error())
	}
}
