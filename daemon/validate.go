package daemon

import (
	"errors"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/thomasbach-dev/medewi/store"
)

const (
	maxName = 100
	maxText = 200
	// maxDescription bounds a recipe's description: one line on a phone.
	maxDescription = 80
)

// validText reports whether s may be stored as free text: at most max
// bytes of valid UTF-8 on one line. It refuses control characters (tab, CR
// and LF included), line and paragraph separators, and U+FFFD, which is
// what a JSON decoder makes of invalid UTF-8 or a lone surrogate. The
// empty text is valid.
func validText(s string, limit int) bool {
	if len(s) > limit || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || r == utf8.RuneError {
			return false
		}
	}
	return true
}

// cleanName trims outer white space; ok is false for an empty result or
// one validText(…, maxName) refuses.
func cleanName(s string) (name string, ok bool) {
	name = strings.TrimSpace(s)
	return name, name != "" && validText(name, maxName)
}

// inRange reports lo <= v <= hi; false for NaN.
func inRange(v, lo, hi float64) bool {
	return !math.IsNaN(v) && v >= lo && v <= hi
}

// storeStatus maps store.ErrNotFound to 404, store.ErrConflict to 409,
// anything else to 500.
func storeStatus(err error) int {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return 404
	case errors.Is(err, store.ErrConflict):
		return 409
	}
	return 500
}
