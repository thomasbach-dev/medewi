package backup

import (
	"strings"
)

// SetpointBlank reports whether v, the value of an MCu line, is the
// setpoint's unit without a number ("°"): what the menu can show for
// PID 1/Setpoint while SetpointMayHide is true.
func SetpointBlank(v string) bool { return strings.TrimSpace(v) == "°" }

// SetpointMayHide reports whether the menu may show PID 1/Setpoint
// without a number: the profile in use has its own PID 1 setpoint. The
// cell was blank only then, but not always then, also with both values
// equal; what decides it is not known (docs/machine-behaviour.md, "A
// profile's own setpoint"; #177). Without such a profile the menu shows
// the number. PID 2 was not seen doing the same.
func (m Machine) SetpointMayHide() bool {
	if m.SetpointC == nil || m.InUse == 0 {
		return false
	}
	return m.Slots[m.InUse-1].Profile.PID1C != nil
}
