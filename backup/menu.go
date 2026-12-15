package backup

import "math"

// MenuValue is a raw value of an entry in the menu's form (Layout.Menu).
type MenuValue struct {
	// Form is the value as the menu shows it, in the form Set takes: "-"
	// (not set), a word ("SUSTAIN"), "on" or "off" (a switch), a typed
	// entry's own form ("00m:02.5s", "PID", "88°"), else the number as
	// Format prints it ("93.3"). "" when the menu has no form for the raw
	// value: an entry with a Sub below it but not at 0, a switch at
	// another value than 0 or 1.
	Form string
	// Number is the number Set takes for a word ("1" for SUSTAIN); ""
	// for every other form.
	Number string
	// Plain: Form is a number, without its unit.
	Plain bool
}

// Text is the value for people: a word with its number ("SUSTAIN (1)"),
// a plain number with unit, every other form as it is; "" when the menu
// has no form for the value.
func (m MenuValue) Text(unit string) string {
	switch {
	case m.Number != "":
		return m.Form + " (" + m.Number + ")"
	case m.Plain:
		return m.Form + unit
	}
	return m.Form
}

// Menu returns the entry's raw value in the menu's form. It is the one
// place that forms it: the settings file (ApplyForm) writes its Form and
// the plan of an apply shows its Text, so the two cannot drift apart.
// It is for people and the file only: what an apply writes and whether a
// value is already set are decided from raw values.
func (l Layout) Menu(e Entry, raw uint32) MenuValue {
	if raw < e.Sub {
		if raw == 0 {
			return MenuValue{Form: "-"}
		}
		return MenuValue{}
	}
	v := float64(raw-e.Sub) * e.Scale
	if l.Switches[e.MCuPath] {
		if raw < uint32(len(switchWords)) {
			return MenuValue{Form: switchWords[raw]}
		}
		return MenuValue{}
	}
	if raw == 0 && e.Sub == 0 && l.Unset[e.MCuPath] {
		return MenuValue{Form: "-"}
	}
	if i := math.Round(v); math.Abs(v-i) < 1e-9 {
		if ws := l.words(e.MCuPath); i < float64(len(ws)) && ws[int(i)] != "" {
			return MenuValue{Form: ws[int(i)], Number: e.Format(v)}
		}
	}
	return MenuValue{Form: e.Format(v), Plain: !e.OwnUnit()}
}
