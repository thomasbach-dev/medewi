package store

import (
	"math"
	"strings"
)

// TemperatureTolerance is how far apart, in °C, a reported setpoint and a
// version's temperature may be and still count as the same.
const TemperatureTolerance = 0.5

// Match is the outcome of one comparison.
type Match int

// The outcomes of a comparison.
const (
	Unknown Match = iota // cannot be compared; never a deviation
	Same
	Differs
)

// Deviation compares what the machine reported with a version.
type Deviation struct {
	Profile, Temperature Match
}

// Any reports whether one of the two differs.
func (d Deviation) Any() bool { return d.Profile == Differs || d.Temperature == Differs }

// Compare compares rep with v. The profile is Same or Differs by id when
// both ids are known; else by label (the reported label against the
// version's profile label, trimmed, exact) when the reported label is not
// empty and the version has a profile; else Unknown. The temperature is
// Unknown without a reported setpoint.
func Compare(rep Reported, v RecipeVersion) Deviation {
	var d Deviation
	switch label := strings.TrimSpace(rep.Label); {
	case rep.ProfileID != nil && v.ProfileID != nil:
		d.Profile = matchIf(*rep.ProfileID == *v.ProfileID)
	case label != "" && v.ProfileID != nil:
		d.Profile = matchIf(label == strings.TrimSpace(v.ProfileLabel))
	}
	if rep.SetpointC != nil {
		// Tenths of a degree, so that 92.0 against 92.5 is not lost to float noise.
		gap := math.Abs(math.Round(*rep.SetpointC*10) - math.Round(v.TemperatureC*10))
		d.Temperature = matchIf(gap <= TemperatureTolerance*10)
	}
	return d
}

func matchIf(same bool) Match {
	if same {
		return Same
	}
	return Differs
}

// Suggest returns the one recipe among candidates whose current version has
// Profile Same and Temperature Same against rep. ok is false for none or
// more than one.
func Suggest(rep Reported, candidates []Recipe) (recipeID int64, ok bool) {
	found := 0
	for _, c := range candidates {
		if d := Compare(rep, c.Current); d.Profile == Same && d.Temperature == Same {
			recipeID = c.ID
			found++
		}
	}
	return recipeID, found == 1
}
