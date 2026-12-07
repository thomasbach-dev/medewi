package daemon

import (
	"math"
	"strings"
	"testing"
)

func TestValidText(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
		max  int
		want bool
	}{
		{"plain", "ok", 200, true},
		{"empty", "", 200, true},
		{"at the limit", strings.Repeat("a", 200), 200, true},
		{"too long", strings.Repeat("a", 201), 200, false},
		{"newline", "a\nb", 200, false},
		{"tab", "a\tb", 200, false},
		{"line separator", "a\u2028b", 200, false},
		{"paragraph separator", "a\u2029b", 200, false},
		{"replacement char", "�", 200, false},
		{"invalid UTF-8", "a\xffb", 200, false},
	}
	for _, tt := range tests {
		if got := validText(tt.in, tt.max); got != tt.want {
			t.Errorf("%s: validText = %v, want %v", tt.name, got, tt.want)
		}
	}
	if n, ok := cleanName("  Espresso "); n != "Espresso" || !ok {
		t.Errorf("cleanName = %q, %v", n, ok)
	}
	if _, ok := cleanName("   "); ok {
		t.Error("cleanName of blanks is ok")
	}
	if _, ok := cleanName(strings.Repeat("a", 101)); ok {
		t.Error("cleanName of 101 bytes is ok")
	}
}

func TestInRange(t *testing.T) {
	t.Parallel()
	if !inRange(1, 1, 2) || !inRange(2, 1, 2) || !inRange(-3, -5, 0) || inRange(0.9, 1, 2) || inRange(math.NaN(), 1, 2) || inRange(math.Inf(1), 1, 2) {
		t.Error("inRange wrong")
	}
}
