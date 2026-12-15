package daemon

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/thomasbach-dev/medewi/apijson"
	"github.com/thomasbach-dev/medewi/brew"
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

// pickButton is one drink the regular can pick.
type pickButton struct {
	RecipeID int64
	Drink    string
	// Line says which one it is: the recipe's description, or the coffee's
	// name when it has none, so two buttons never look the same.
	Line      string
	Usual     bool // the default recipe
	DosesLeft *int // nil when the batch is not portioned
}

// pickButtons are the buttons for the open recipes among recipes: the
// default first, the rest by drink, then coffee, then id.
func pickButtons(recipes []store.Recipe, c store.Choice) []pickButton {
	var out []pickButton
	for _, r := range recipes {
		if r.BatchFinished {
			continue
		}
		b := pickButton{
			RecipeID: r.ID, Drink: r.DrinkName, Line: recipeLine(r), DosesLeft: r.DosesLeft,
			Usual: c.DefaultRecipeID != nil && *c.DefaultRecipeID == r.ID,
		}
		out = append(out, b)
	}
	coffee := map[int64]string{}
	for _, r := range recipes {
		coffee[r.ID] = r.CoffeeName
	}
	slices.SortStableFunc(out, func(a, b pickButton) int {
		if a.Usual != b.Usual {
			if a.Usual {
				return -1
			}
			return 1
		}
		return cmp.Or(
			cmp.Compare(strings.ToLower(a.Drink), strings.ToLower(b.Drink)),
			cmp.Compare(strings.ToLower(coffee[a.RecipeID]), strings.ToLower(coffee[b.RecipeID])),
			cmp.Compare(a.RecipeID, b.RecipeID),
		)
	})
	return out
}

// recipeLine is the recipe's description, or its coffee's name without one.
func recipeLine(r store.Recipe) string {
	if r.Description != "" {
		return r.Description
	}
	return r.CoffeeName
}

// stepsView is the regular's screen after a pick: what to do for the next
// shot.
type stepsView struct {
	RecipeID    int64
	Drink, Line string
	Until       time.Time // when the pick runs out
	MinutesLeft int       // until then, rounded up
	Coffee      string
	// CoffeeLabel is "from the freezer" for a portioned batch, else
	// "coffee".
	CoffeeLabel string
	Grind, Dose string // Dose is "" when the version names none
	// The profile warning (see profileWarning).
	WarnMachine, WarnWants string
	Warn                   bool
}

// stepsFor is the steps screen of r, the next recipe of c, with what the
// machine has selected now (rep).
func stepsFor(r store.Recipe, c store.Choice, rep store.Reported, now time.Time) stepsView {
	s := stepsView{
		RecipeID: r.ID, Drink: r.DrinkName, Line: recipeLine(r),
		Coffee: r.CoffeeName, CoffeeLabel: "coffee", Grind: r.Current.Grind, Dose: r.Current.Dose,
	}
	if r.DosesLeft != nil {
		s.CoffeeLabel = "from the freezer"
	}
	if until := c.NextUntil(); until != nil {
		s.Until, s.MinutesLeft = *until, minutesLeft(*until, now)
	}
	s.WarnMachine, s.WarnWants, s.Warn = profileWarning(rep, r.Current)
	return s
}

// minutesLeft is the whole minutes from now to until, rounded up; 0 when
// until has passed.
func minutesLeft(until, now time.Time) int {
	d := until.Sub(now)
	if d <= 0 {
		return 0
	}
	return int((d + time.Minute - 1) / time.Minute)
}

// recipeCard is one recipe on the barista's page.
type recipeCard struct {
	store.Recipe
	Default, Next bool
	NextMinutes   int    // until the pick runs out, rounded up; for Next
	Ratio         string // "1:2.5"; "" without grams in
	// The profile warning (see profileWarning); only on the default's and
	// the next recipe's card, the two a shot can go to.
	WarnMachine, WarnWants string
	Warn                   bool
}

// recipeCards are the cards of the open recipes among recipes: the
// default first, the rest by coffee, then drink, then id.
func recipeCards(recipes []store.Recipe, c store.Choice, rep store.Reported, now time.Time) []recipeCard {
	var out []recipeCard
	for _, r := range recipes {
		if r.BatchFinished {
			continue
		}
		card := recipeCard{
			Recipe:  r,
			Default: c.DefaultRecipeID != nil && *c.DefaultRecipeID == r.ID,
			Next:    c.NextRecipeID != nil && *c.NextRecipeID == r.ID,
		}
		if x := r.Ratio(); x != nil {
			card.Ratio = fmt.Sprintf("1:%.1f", *x)
		}
		if until := c.NextUntil(); card.Next && until != nil {
			card.NextMinutes = minutesLeft(*until, now)
		}
		if card.Default || card.Next {
			card.WarnMachine, card.WarnWants, card.Warn = profileWarning(rep, r.Current)
		}
		out = append(out, card)
	}
	slices.SortStableFunc(out, func(a, b recipeCard) int {
		if a.Default != b.Default {
			if a.Default {
				return -1
			}
			return 1
		}
		return cmp.Or(
			cmp.Compare(strings.ToLower(a.CoffeeName), strings.ToLower(b.CoffeeName)),
			cmp.Compare(strings.ToLower(a.DrinkName), strings.ToLower(b.DrinkName)),
			cmp.Compare(a.ID, b.ID),
		)
	})
	return out
}

// ranWith says how a shot deviated from its recipe, as one sentence; ""
// when it did not, or when nothing could be compared. The machine's side
// is the reported profile's name (its label without one), the recipe's
// side its profile's name (or label).
func ranWith(b apijson.Brew) string {
	d := b.Deviation
	if d == nil {
		return ""
	}
	machine := cmp.Or(b.Reported.ProfileName, strings.TrimSpace(b.Reported.Label))
	recipe := cmp.Or(d.Says.ProfileName, strings.TrimSpace(d.Says.ProfileLabel))
	profile := d.Profile == matchJSON(store.Differs)
	temp := d.Temperature == matchJSON(store.Differs) && b.Reported.SetpointC != nil
	switch {
	case profile && temp:
		return fmt.Sprintf("ran with %s at %.1f °C; the recipe says %s at %.1f °C",
			machine, *b.Reported.SetpointC, recipe, d.Says.TemperatureC)
	case profile:
		return fmt.Sprintf("ran with %s; the recipe says %s", machine, recipe)
	case temp:
		return fmt.Sprintf("ran at %.1f °C; the recipe says %.1f °C", *b.Reported.SetpointC, d.Says.TemperatureC)
	}
	return ""
}

// lastShot is the newest closed brew of brews (newest first) that is not a
// flush; nil without one.
func lastShot(brews []store.Brew) *store.Brew {
	for i := range brews {
		if brews[i].EndedAt != nil && brews[i].Kind != string(brew.Flush) {
			return &brews[i]
		}
	}
	return nil
}

// adjustView is the "adjust" form of a recipe: a new version with another
// grind setting or target out. The fields hold what was typed.
type adjustView struct {
	Recipe  store.Recipe
	BaseSeq int // the version the form was opened on
	NewSeq  int
	// Grind, TargetOut and Note are the fields as typed.
	Grind, TargetOut, Note string
	Typed                  bool     // the fields come from the user, not from the current version
	Changes                []string // see adjustChanges
	CanSave                bool
	Msg                    string // why it cannot be saved, or was not
	Saved                  string // set after a save: what was stored
	Finished               bool   // the batch is finished: no form
	ShotID                 int64  // the shot the form was opened from; 0 for none
}

// Summary is the line that says what a save would store.
func (v adjustView) Summary() string {
	return fmt.Sprintf("Version %d: %s.", v.NewSeq, strings.Join(v.Changes, ", "))
}

// adjustChanges names what differs from cur: the grind setting (trimmed)
// and the target out (from 0.05 g on). Empty when neither does.
func adjustChanges(cur store.RecipeVersion, grind string, targetOut float64) []string {
	typed := cur
	typed.Grind, typed.TargetOutG = strings.TrimSpace(grind), targetOut
	return versionChanges(cur, typed)
}

// versionChanges names what cur changed against old, in this order: the
// grind setting, the target out and the temperature (each from 0.05 on),
// the profile (by id), the dose (its name and volume). Empty when nothing
// did.
func versionChanges(old, cur store.RecipeVersion) []string {
	var out []string
	if cur.Grind != old.Grind {
		out = append(out, fmt.Sprintf("grinder %s → %s", old.Grind, cur.Grind))
	}
	if math.Abs(cur.TargetOutG-old.TargetOutG) >= 0.05-1e-9 {
		out = append(out, fmt.Sprintf("target out %s g → %s g", trimNum(old.TargetOutG), trimNum(cur.TargetOutG)))
	}
	if math.Abs(cur.TemperatureC-old.TemperatureC) >= 0.05-1e-9 {
		out = append(out, fmt.Sprintf("temperature %s °C → %s °C", trimNum(old.TemperatureC), trimNum(cur.TemperatureC)))
	}
	if !equalID(old.ProfileID, cur.ProfileID) {
		out = append(out, fmt.Sprintf("profile %s → %s", profileOf(old), profileOf(cur)))
	}
	if old.Dose != cur.Dose || !equalVolume(old.DoseVolumeML, cur.DoseVolumeML) {
		out = append(out, fmt.Sprintf("dose %s → %s", doseOf(old), doseOf(cur)))
	}
	return out
}

func equalID(a, b *int64) bool { return (a == nil && b == nil) || (a != nil && b != nil && *a == *b) }

func equalVolume(a, b *float64) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && math.Abs(*a-*b) < 0.05)
}

// profileOf is the version's profile as the changes name it.
func profileOf(v store.RecipeVersion) string {
	if v.ProfileID == nil {
		return "none"
	}
	return cmp.Or(v.ProfileName, strings.TrimSpace(v.ProfileLabel), "none")
}

// doseOf is the version's dose as the changes name it: its name and, when
// given, its volume.
func doseOf(v store.RecipeVersion) string {
	if v.Dose == "" {
		return "none"
	}
	if v.DoseVolumeML == nil {
		return v.Dose
	}
	return fmt.Sprintf("%s %s ml", v.Dose, trimNum(*v.DoseVolumeML))
}

// trimNum is a number without trailing zeros.
func trimNum(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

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
