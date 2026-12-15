package backup

import (
	"math"
	"strings"
)

// SetpointBlank reports whether v, the value of an MCu line, is the
// setpoint's unit without a number ("°"): what the menu shows for
// PID 1/Setpoint while SetpointHidden is true.
func SetpointBlank(v string) bool { return strings.TrimSpace(v) == "°" }

// SetpointHidden reports whether the menu shows PID 1/Setpoint without
// a number: the profile in use has its own PID 1 setpoint that differs
// from the machine-wide one (docs/machine-behaviour.md, "A profile's own
// setpoint"). PID 2 was not seen doing the same.
func (m Machine) SetpointHidden() bool {
	if m.SetpointC == nil || m.InUse == 0 {
		return false
	}
	own := m.Slots[m.InUse-1].Profile.PID1C
	return own != nil && math.Abs(*own-*m.SetpointC) > 0.05
}
