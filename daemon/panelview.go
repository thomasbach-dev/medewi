package daemon

import (
	"strings"

	"github.com/thomasbach-dev/medewi/store"
)

// What a screen of the panel shows is built here, from values of the store
// and the daemon's status: no HTTP, no writes. The templates only lay it
// out.

// topLine is the regular's top line: whether a coffee can be made now.
type topLine struct {
	// State is "ready", "heating", "asleep" or "away".
	State string
	TempC *float64
	// Away says why the machine is not there, for State "away".
	Away string
	// CanWake offers the "Wake up" button; only while asleep.
	CanWake bool
}

// regularTop reads the top line from the status. The machine is away when
// medewid cannot reach it or must leave it alone; asleep in eco, standby
// and cold mode; ready once the machine's own READY has come; else it is
// heating. READY is the only signal for "ready" for now, and this is the
// one place that says so: after a restart of medewid with a hot machine
// READY does not come again, and the line says "heating" until the machine
// has slept once.
func regularTop(s Status) topLine {
	t := topLine{TempC: s.Temp}
	switch {
	case s.ReleasedUntil != nil:
		t.State, t.Away = "away", "The machine is in use by another program."
	case s.Apply != nil && (s.Apply.State == ApplyRunning || s.Apply.State == ApplyOpen):
		t.State, t.Away = "away", "The machine's settings are being changed."
	case !s.Connected:
		t.State, t.Away = "away", "The machine is not connected."
	case s.Power == PowerEco || s.Power == PowerStandby || s.Power == PowerCold:
		t.State, t.CanWake = "asleep", true
	case s.MachineReady:
		t.State = "ready"
	default:
		t.State = "heating"
	}
	return t
}

// profileWarning says whether the profile the machine has selected (rep)
// differs from the one v wants, by the comparison a shot's deviation uses,
// so the warning before a shot and the deviation after it agree. machine
// and wants name the two for the warning; what cannot be compared gives no
// warning.
func profileWarning(rep store.Reported, v store.RecipeVersion) (machine, wants string, warn bool) {
	if store.Compare(rep, v).Profile != store.Differs {
		return "", "", false
	}
	wants = v.ProfileName
	if wants == "" {
		wants = strings.TrimSpace(v.ProfileLabel)
	}
	return strings.TrimSpace(rep.Label), wants, true
}
