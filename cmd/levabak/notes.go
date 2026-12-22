package main

import (
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/thomasbach-dev/medewi/backup"
)

const setpointPath = "PID 1/Setpoint"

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

// setpointBlank reports whether b's MCu shows PID 1/Setpoint without a
// number.
func setpointBlank(b *backup.Backup) bool {
	if b.MCu == nil {
		return false
	}
	s, ok := b.MCu.Lookup(setpointPath)
	return ok && backup.SetpointBlank(s.Value)
}

// setpointNote explains a blank PID 1/Setpoint in b's MCu: the menu
// can hide it while the profile in use has its own, equal to the
// machine-wide one or not (#177). With an image and a
// layout it names the profile and the stored value; without, it says
// the value is in the MCm image. "" when b's MCu shows a number, or when
// the image says the profile in use has no own setpoint (the blank is
// then unexplained: no note).
func setpointNote(b *backup.Backup, firmware string) string {
	if !setpointBlank(b) {
		return ""
	}
	const head = setpointPath + ": the menu hides the setpoint while "
	if b.MCm != nil && len(b.MCm.Problems) == 0 {
		if l, ok := backup.LayoutFor(fwOf(b, firmware)); ok {
			if m, err := l.Machine(b.MCm.Image); err == nil {
				if !m.SetpointMayHide() {
					return ""
				}
				p := fmt.Sprintf("profile %d", m.InUse)
				if lbl := m.Slots[m.InUse-1].Label; lbl != "" {
					p += fmt.Sprintf(" (%q)", lbl)
				}
				return fmt.Sprintf("%s%s has its own PID 1 setpoint; the stored value is unchanged: %.1f°", head, p, *m.SetpointC)
			}
		}
	}
	return head + "the profile in use has its own PID 1 setpoint; the stored value is unchanged (it is in the MCm image, which is not shown here)"
}

// storedSetpoint is the machine-wide PID 1 setpoint in b's image, when
// b has a whole image with a known layout.
func storedSetpoint(b *backup.Backup, firmware string) (float64, bool) {
	if b.MCm == nil || len(b.MCm.Problems) > 0 {
		return 0, false
	}
	l, ok := backup.LayoutFor(fwOf(b, firmware))
	if !ok {
		return 0, false
	}
	m, err := l.Machine(b.MCm.Image)
	if err != nil || m.SetpointC == nil {
		return 0, false
	}
	return *m.SetpointC, true
}

// shownSetpoint is the number b's MCu shows for PID 1/Setpoint.
func shownSetpoint(b *backup.Backup) (float64, bool) {
	if b.MCu == nil {
		return 0, false
	}
	s, ok := b.MCu.Lookup(setpointPath)
	if !ok {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s.Value), "°")), 64)
	return v, err == nil
}

// setpointRowNote is the note of diff's PID 1/Setpoint row: which side
// hides the number, what that side stores, and "unchanged" when it equals
// the other side's. "" when neither side hides it.
func setpointRowNote(a, b *backup.Backup, firmware string) string {
	side, hid, other := "a", a, b
	switch {
	case setpointBlank(b) && !setpointBlank(a):
		side, hid, other = "b", b, a
	case !setpointBlank(a):
		return ""
	}
	if setpointNote(hid, firmware) == "" { // unexplained, as on stderr
		return ""
	}
	note := side + " hides it"
	v, ok := storedSetpoint(hid, firmware)
	if !ok {
		return note
	}
	note += fmt.Sprintf("; stored %.1f°", v)
	o, ok := shownSetpoint(other)
	if !ok {
		o, ok = storedSetpoint(other, firmware)
	}
	if ok && math.Abs(o-v) < 0.05 {
		note += ": unchanged"
	}
	return note
}

// noteSetpoint prints setpointNote of b on stderr, if there is one.
func noteSetpoint(stderr io.Writer, b *backup.Backup, firmware string) {
	if n := setpointNote(b, firmware); n != "" {
		warn(stderr, "%s: %s", shortSrc(b.Src), n)
	}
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
