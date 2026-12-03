package bootloader

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/leva"
	"github.com/thomasbach-dev/medewi/xmodem"
)

// dialLimit is the limit of Dial.
const dialLimit = 10 * time.Second

// Dial opens a TCP connection to a bootloader port, with a limit of 10 s.
// Its only allowed caller is cmd/levarestore (decision 0009).
func Dial(ctx context.Context, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: dialLimit}
	return d.DialContext(ctx, "tcp", addr)
}

// ImageSize is the size of the EEPROM image Restore sends.
const ImageSize = 4096

// Conn is the connection to the bootloader port; net.Conn has it.
type Conn interface {
	io.ReadWriteCloser
	SetReadDeadline(time.Time) error
}

// Outcome says how far a session got, and so what the controller holds.
type Outcome int

// The outcomes, from the least to the most done.
const (
	NotStarted Outcome = iota // nothing was sent; the controller was not touched
	ResetOnly                 // the controller was reset; no block was sent
	Partial                   // at least one block was sent: the image may be partly written
	Sent                      // every block and the end of transfer were acknowledged
)

func (o Outcome) String() string {
	switch o {
	case NotStarted:
		return "not started"
	case ResetOnly:
		return "reset only"
	case Partial:
		return "partly written"
	case Sent:
		return "sent"
	}
	return fmt.Sprintf("Outcome(%d)", int(o))
}

// The errors of the steps before the transfer. A transfer error is an
// *xmodem.TransferError.
var (
	ErrImageSize = errors.New("bootloader: the image is not 4096 bytes")
	ErrBusy      = errors.New("bootloader: a stream is on: another client holds the machine")
	ErrNoBanner  = errors.New("bootloader: no idle banner")
	ErrFirmware  = errors.New("bootloader: the machine runs another firmware version")
	ErrNoMenu    = errors.New("bootloader: the menu did not come")
	ErrNoPrompt  = errors.New("bootloader: no XMODEM prompt")
)

// The default limits of the waits and of the sender.
const (
	defaultBannerWait = 5 * time.Second
	defaultMenuWait   = 5 * time.Second
	defaultPromptWait = 3 * time.Second

	defaultStartTimeout = 3 * time.Second
	defaultStartTries   = 5
	defaultAckTimeout   = 3 * time.Second
	defaultRetries      = 5
)

// What the client looks for in the lines it reads.
const (
	bannerStart = "$id: leva!"
	connected   = "Connected to AVR"
	menuKey     = "(e)eprom"
	promptText  = "Waiting for XMODEM"
)

// Options are the limits of a session and its wire log.
type Options struct {
	// Wire, if set, gets every chunk written (sent true) and read (sent false).
	// The data holds the image and so the license key. p is valid only
	// during the call; copy it to keep it.
	Wire func(sent bool, p []byte)
	// Zero means the default.
	BannerWait, MenuWait, PromptWait time.Duration
	// Sender's zero fields get the client's defaults; NoCancel is always set.
	Sender xmodem.Sender
	// Firmware, if set, is the version the idle banner must carry
	// (leva.FirmwareVersion of the banner line).
	Firmware string
	// Banner, if set, is called once with the idle banner's line.
	Banner func(line string)
}

// Text returns the bytes Restore sends for img: the MCm text with the
// firmware's end record and CR LF line ends. A caller can use it to
// compare a read-back with what was sent.
func Text(img []byte) []byte {
	return bytes.ReplaceAll(backup.EncodeMCm(img, false), []byte("\n"), []byte("\r\n"))
}

// Restore runs one session and closes c before it returns.
// The error is nil only for Sent.
//
// When ctx is done, Restore closes c at once, so a read that waits ends
// at once too; the session then ends with the outcome of its step and
// an error that wraps ctx.Err().
//
// Writes have no deadline of their own: the caller passes a ctx with a
// deadline, and when ctx is done the close ends a write that waits.
func Restore(ctx context.Context, c Conn, img []byte, o Options) (Outcome, error) {
	s := &session{ctx: ctx, c: c, wire: o.Wire}
	defer s.close()
	if len(img) != ImageSize {
		return NotStarted, ErrImageSize
	}
	if err := ctx.Err(); err != nil {
		return NotStarted, err
	}
	stop := context.AfterFunc(ctx, s.close)
	defer stop()

	id, err := s.awaitBanner(orDefault(o.BannerWait, defaultBannerWait))
	if err != nil {
		return NotStarted, err
	}
	if o.Banner != nil {
		o.Banner(id)
	}
	if v := leva.FirmwareVersion(id); o.Firmware != "" && v != o.Firmware {
		return NotStarted, fmt.Errorf("%w: the banner says %q, want %q", ErrFirmware, v, o.Firmware)
	}
	if err := s.send("\r\n"); err != nil {
		if s.sent == 0 {
			return NotStarted, err
		}
		return ResetOnly, err
	}
	if err := s.awaitMenu(orDefault(o.MenuWait, defaultMenuWait)); err != nil {
		return ResetOnly, err
	}
	if err := s.send("e"); err != nil {
		return ResetOnly, err
	}
	if err := s.awaitPrompt(orDefault(o.PromptWait, defaultPromptWait)); err != nil {
		return ResetOnly, err
	}

	snd := o.Sender
	snd.StartTimeout = orDefault(snd.StartTimeout, defaultStartTimeout)
	snd.AckTimeout = orDefault(snd.AckTimeout, defaultAckTimeout)
	if snd.StartTries <= 0 {
		snd.StartTries = defaultStartTries
	}
	if snd.Retries <= 0 {
		snd.Retries = defaultRetries
	}
	snd.NoCancel = true
	err = snd.Send(ctx, s, Text(img))
	if err == nil {
		// Guess: the connection may be closed at once after the end of
		// transfer's ACK; source: none (never seen on the machine: the
		// manual sessions waited 30 s or more before they closed). Whether
		// a wait is needed is decided with #87.
		return Sent, nil
	}
	var te *xmodem.TransferError
	if errors.As(err, &te) && te.Block == 0 && te.Acked == 0 {
		return ResetOnly, err
	}
	return Partial, err
}

func orDefault(d, def time.Duration) time.Duration {
	if d <= 0 {
		return def
	}
	return d
}

// session holds one connection and the bytes read but not yet used. It
// is also the sender's xmodem.Port: Recv returns the bytes the line
// reader left after the prompt first, then reads the connection.
type session struct {
	ctx  context.Context
	c    Conn
	wire func(sent bool, p []byte)

	buf   []byte // read, not yet used
	chunk [1024]byte
	sent  int // bytes written

	closeOnce sync.Once
}

func (s *session) close() { s.closeOnce.Do(func() { _ = s.c.Close() }) }

// write is the only place that writes to the connection.
func (s *session) write(p []byte) (int, error) {
	n, err := s.c.Write(p)
	if n > 0 {
		s.sent += n
		if s.wire != nil {
			s.wire(true, p[:n])
		}
	}
	return n, s.cause(err)
}

// send writes a key of the session, unless ctx is done.
func (s *session) send(key string) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	_, err := s.write([]byte(key))
	return err
}

// Write sends one XMODEM frame (xmodem.Port).
func (s *session) Write(p []byte) (int, error) { return s.write(p) }

// Recv returns the next byte (xmodem.Port).
func (s *session) Recv(timeout time.Duration) (byte, error) {
	if len(s.buf) == 0 {
		err := s.fill(time.Now().Add(timeout))
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return 0, xmodem.ErrTimeout
		}
		if err != nil {
			return 0, err
		}
	}
	b := s.buf[0]
	s.buf = s.buf[1:]
	return b, nil
}

// fill reads once from the connection, with deadline.
func (s *session) fill(deadline time.Time) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if err := s.c.SetReadDeadline(deadline); err != nil {
		return s.cause(err)
	}
	n, err := s.c.Read(s.chunk[:])
	if n > 0 {
		if s.wire != nil {
			s.wire(false, s.chunk[:n])
		}
		s.buf = append(s.buf, s.chunk[:n]...)
		return nil
	}
	if err == nil {
		return io.ErrNoProgress
	}
	return s.cause(err)
}

// cause returns ctx's error in place of err once ctx is done: the error
// then most likely comes from the close that ctx caused.
func (s *session) cause(err error) error {
	if err == nil {
		return nil
	}
	if c := s.ctx.Err(); c != nil {
		return c
	}
	return err
}

// line returns the next line without its line end. A line ends at '\n';
// a '\r' before it is dropped.
func (s *session) line(deadline time.Time) (string, error) {
	for {
		if i := bytes.IndexByte(s.buf, '\n'); i >= 0 {
			l := string(bytes.TrimSuffix(s.buf[:i], []byte("\r")))
			s.buf = s.buf[i+1:]
			return l, nil
		}
		if err := s.fill(deadline); err != nil {
			return "", err
		}
	}
}

// waitErr is the error of a wait that did not end well: base for the
// limit, base wrapping err for any other cause.
func waitErr(base, err error) error {
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return base
	}
	return fmt.Errorf("%w: %w", base, err)
}

// The bytes that start a report line ("{") or a display frame ("<"), and
// those that end one ("}" ">").
const (
	streamStarts = "{<"
	streamEnds   = "}>"
)

// isStream reports whether l (without its line end) is a stream line: it
// starts with "{" or "<", or ends with "}" or ">". A whole report or frame
// does both, a cut-off tail ends so, and glued records start so. Other
// lines may hold these bytes inside: the firmware's greeting after a start
// has help lines with "<" and ">" in the middle.
func isStream(l string) bool {
	return l != "" && (strings.ContainsRune(streamStarts, rune(l[0])) ||
		strings.ContainsRune(streamEnds, rune(l[len(l)-1])))
}

// awaitBanner reads lines until the idle banner and returns it. A stream
// line (isStream) means a stream is on.
func (s *session) awaitBanner(limit time.Duration) (string, error) {
	deadline := time.Now().Add(limit)
	for {
		l, err := s.line(deadline)
		if err != nil {
			return "", waitErr(ErrNoBanner, err)
		}
		if isStream(l) {
			return "", ErrBusy
		}
		if strings.HasPrefix(l, bannerStart) {
			return l, nil
		}
	}
}

// awaitMenu reads lines until "Connected to AVR" and then a menu line.
func (s *session) awaitMenu(limit time.Duration) error {
	deadline := time.Now().Add(limit)
	seen := false
	for {
		l, err := s.line(deadline)
		if err != nil {
			return waitErr(ErrNoMenu, err)
		}
		switch {
		case !seen && strings.Contains(l, connected):
			seen = true
		case seen && strings.Contains(l, menuKey):
			return nil
		}
	}
}

// awaitPrompt reads lines until the XMODEM prompt and its line end.
func (s *session) awaitPrompt(limit time.Duration) error {
	deadline := time.Now().Add(limit)
	for {
		l, err := s.line(deadline)
		if err != nil {
			return waitErr(ErrNoPrompt, err)
		}
		if strings.Contains(l, promptText) {
			return nil
		}
	}
}
