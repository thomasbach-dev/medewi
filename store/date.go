package store

import (
	"fmt"
	"time"
)

const dateLayout = "2006-01-02"

// Date is a calendar day as "2006-01-02".
type Date string

// ParseDate checks s as a calendar day in the form "2006-01-02".
func ParseDate(s string) (Date, error) {
	if _, err := time.Parse(dateLayout, s); err != nil {
		return "", fmt.Errorf("store: date %q: want YYYY-MM-DD", s)
	}
	return Date(s), nil
}

// DateOf returns the day of t in t's own location.
func DateOf(t time.Time) Date { return Date(t.Format(dateLayout)) }

// DaysUntil returns o - d in days; negative when o is earlier. A date that
// does not parse counts as the zero time.
func (d Date) DaysUntil(o Date) int {
	a, _ := time.Parse(dateLayout, string(d))
	b, _ := time.Parse(dateLayout, string(o))
	return int(b.Sub(a).Hours() / 24)
}
