// Package maintenance holds the fixed list of maintenance kinds, shared
// by the store, the API and medewictl: one place to add a kind.
package maintenance

import (
	"fmt"
	"strings"
)

// Kind is the stable key of one kind of maintenance, as stored and sent.
type Kind string

// The six kinds, as stored: lower case, words joined by "-".
const (
	BackflushWater     Kind = "backflush-water"
	BackflushDetergent Kind = "backflush-detergent"
	Descale            Kind = "descale"
	GroupGasket        Kind = "group-gasket"
	ShowerScreen       Kind = "shower-screen"
	WaterFilter        Kind = "water-filter"
)

var kinds = []struct {
	kind  Kind
	label string
}{
	{BackflushWater, "backflush with water"},
	{BackflushDetergent, "backflush with detergent"},
	{Descale, "descale"},
	{GroupGasket, "group gasket"},
	{ShowerScreen, "shower screen"},
	{WaterFilter, "water filter"},
}

// Kinds returns the kinds in their fixed order.
func Kinds() []Kind {
	out := make([]Kind, len(kinds))
	for i, k := range kinds {
		out[i] = k.kind
	}
	return out
}

// Label is the kind in words, e.g. "backflush with water"; the key
// itself for an unknown kind.
func (k Kind) Label() string {
	for _, x := range kinds {
		if x.kind == k {
			return x.label
		}
	}
	return string(k)
}

// List is the keys joined by ", ", for messages.
func List() string {
	keys := make([]string, len(kinds))
	for i, k := range kinds {
		keys[i] = string(k.kind)
	}
	return strings.Join(keys, ", ")
}

// Parse checks s as a kind key. The match is exact.
func Parse(s string) (Kind, error) {
	for _, k := range kinds {
		if string(k.kind) == s {
			return k.kind, nil
		}
	}
	return "", fmt.Errorf("unknown maintenance kind %q: want one of %s", s, List())
}
