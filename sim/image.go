package sim

import (
	"bytes"
	"strings"

	"github.com/thomasbach-dev/medewi/backup"
)

// imageSize is the size of the EEPROM image.
const imageSize = 4096

// maxHexLine is the longest line hexStream keeps. A data record with 255
// bytes is 523 characters; anything longer is rubbish.
const maxHexLine = 600

// hexStream reads Intel HEX text that arrives in pieces and writes each
// complete data record into an image.
type hexStream struct {
	partial []byte // the line so far, without its end
	skip    bool   // the current line was too long: drop it up to the next LF
	end     bool
}

// feed takes the next piece. It reports whether any byte of img was written.
func (h *hexStream) feed(p []byte, img []byte) (wrote bool) {
	for len(p) > 0 {
		// Guess: a bare LF ends a line too, not only CR LF; source: none (only
		// CR LF was seen on the machine). A CR before the LF is stripped.
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			// Guess: a last line without a line end is never taken, so an
			// end record followed only by the 0x1A padding gives BAD
			// FORMAT; source: none.
			if h.skip {
				return wrote
			}
			h.partial = append(h.partial, p...)
			if len(h.partial) > maxHexLine {
				h.partial, h.skip = nil, true
			}
			return wrote
		}
		if h.skip {
			h.skip = false
		} else {
			h.partial = append(h.partial, p[:i]...)
			if len(h.partial) <= maxHexLine && h.line(string(h.partial), img) {
				wrote = true
			}
		}
		h.partial = h.partial[:0]
		p = p[i+1:]
	}
	return wrote
}

// line handles one complete line and reports whether it wrote into img.
func (h *hexStream) line(l string, img []byte) bool {
	// 0x1A is the XMODEM padding of the last block.
	l = strings.TrimRight(strings.ReplaceAll(l, "\x1a", ""), "\r")
	// Guess: the standard end record is taken too; source: none (only the
	// firmware's short end record was seen on the machine).
	if backup.IsEndRecord(l) {
		h.end = true
		return false
	}
	// Guess: a bad record is skipped and the transfer goes on; source: none.
	addr, data, ok := backup.DataRecord(l)
	if !ok || addr+len(data) > len(img) {
		return false
	}
	return copy(img[addr:], data) > 0
}

// sawEnd reports whether an end record has been read.
func (h *hexStream) sawEnd() bool { return h.end }

// Image returns a copy of the EEPROM image the simulator holds.
func (s *Server) Image() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]byte(nil), s.image...)
}

// SetImage replaces the stored image with a copy of img, as a write
// would: from then on MCm answers from it (through Config.MCmImage, if
// set). For tests of an image that changes between two reads.
func (s *Server) SetImage(img []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.image = append([]byte(nil), img...)
	s.imageWritten = true
}

// writeImage feeds p to h and writes the records into the image. Once
// something was written, MCm answers from the image.
func (s *Server) writeImage(p []byte, h *hexStream) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writeImageLocked(p, h)
}

// writeImageLocked is writeImage with s.mu held.
func (s *Server) writeImageLocked(p []byte, h *hexStream) {
	if h.feed(p, s.image) {
		s.imageWritten = true
	}
}

// initialImage is the image a new Server holds: the one in the MCm response
// if it is a whole good dump, else all 0xFF (erased EEPROM).
func initialImage(resp []string) []byte {
	if m := backup.ParseMCm(resp); len(m.Problems) == 0 && len(m.Image) == imageSize {
		return m.Image
	}
	return bytes.Repeat([]byte{0xFF}, imageSize)
}

// mcmLines returns the MCm reply for the image: the lines EncodeMCm gives.
func mcmLines(img []byte) []string {
	return strings.Split(strings.TrimSuffix(string(backup.EncodeMCm(img, false)), "\n"), "\n")
}
