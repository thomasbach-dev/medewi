package store

import (
	"testing"
	"time"
)

func TestParseDate(t *testing.T) {
	d, err := ParseDate("2026-11-03")
	if err != nil || d != "2026-11-03" {
		t.Fatalf("ParseDate = %q, %v", d, err)
	}
	for _, bad := range []string{"2026-02-30", "03.11.2026", "2026-11-3", ""} {
		if _, err := ParseDate(bad); err == nil {
			t.Errorf("ParseDate(%q) succeeded", bad)
		}
	}
	if n := Date("2026-11-03").DaysUntil("2026-11-24"); n != 21 {
		t.Errorf("DaysUntil = %d, want 21", n)
	}
	if n := Date("2026-11-24").DaysUntil("2026-11-03"); n != -21 {
		t.Errorf("reverse DaysUntil = %d, want -21", n)
	}
}

func TestDateOfUsesOwnLocation(t *testing.T) {
	loc := time.FixedZone("x", 2*3600)
	if got := DateOf(time.Date(2026, 11, 3, 23, 30, 0, 0, loc)); got != "2026-11-03" {
		t.Errorf("DateOf = %q", got)
	}
}
