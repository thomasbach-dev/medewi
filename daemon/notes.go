package daemon

import (
	"context"
	"errors"
	"unicode"
	"unicode/utf8"
)

// ErrInvalidNote refuses a brew note; nothing is written.
var ErrInvalidNote = errors.New("daemon: a note is at most 200 bytes of UTF-8 on one line, without control characters")

const maxNote = 200

// validNote reports whether text may be stored as a brew note: at most
// maxNote bytes of valid UTF-8 on one line. It refuses control characters
// (tab, CR and LF included), line and paragraph separators, and U+FFFD,
// which is what a JSON decoder makes of invalid UTF-8 or a lone surrogate.
// The empty text is valid: it clears the note.
func validNote(text string) bool {
	if len(text) > maxNote || !utf8.ValidString(text) {
		return false
	}
	for _, r := range text {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || r == utf8.RuneError {
			return false
		}
	}
	return true
}

// SetBrewNote replaces the notes of brew id; "" clears them. It fails with
// ErrInvalidNote for a text validNote refuses and with store.ErrNotFound
// for an unknown brew. It works while the machine is released: it only
// touches the database.
func (d *Daemon) SetBrewNote(ctx context.Context, id int64, text string) error {
	if !validNote(text) {
		return ErrInvalidNote
	}
	return d.cfg.Store.SetNotes(ctx, id, text)
}
