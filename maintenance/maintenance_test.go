package maintenance

import (
	"strings"
	"testing"
)

func TestKinds(t *testing.T) {
	want := []string{"backflush-water", "backflush-detergent", "descale", "group-gasket", "shower-screen", "water-filter"}
	got := Kinds()
	if len(got) != len(want) {
		t.Fatalf("kinds = %v", got)
	}
	for i, k := range got {
		if string(k) != want[i] {
			t.Errorf("kind %d = %q, want %q", i, k, want[i])
		}
		if k.Label() == "" {
			t.Errorf("%q has no label", k)
		}
		if p, err := Parse(want[i]); err != nil || p != k {
			t.Errorf("Parse(%q) = %q, %v", want[i], p, err)
		}
	}
	got[0] = "x"
	if Kinds()[0] == "x" {
		t.Error("Kinds returns the internal list")
	}
}

func TestParseUnknown(t *testing.T) {
	for _, s := range []string{"", "backflush", "Descale", "descale "} {
		_, err := Parse(s)
		if err == nil || !strings.Contains(err.Error(), "backflush-water, backflush-detergent, descale") {
			t.Errorf("Parse(%q) err = %v, want the list of kinds", s, err)
		}
	}
}
