package bootloader

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/xmodem"
)

// The bootloader's texts, as sim/bootloader.go has them.
const (
	banner     = "$id: leva! (3.2)\r\n"
	menuText   = "(q)uit (c)lear (f)lash (e)eprom (r)eset (p)ass-through (b)ootloader (s)ignal"
	firstOut   = "\r\nConnected to AVR\r\n" + "\r\n" + menuText + "\r\n"
	promptOut  = "\r\nWaiting for XMODEM...\r\n"
	reportLine = "{ab*CLD" // the start of a report line
)

const (
	soh = 0x01
	eot = 0x04
	ack = xmodem.ACK
	can = xmodem.CAN
)

// short is the limit of a wait that a test lets run out.
const short = 50 * time.Millisecond

// fastSender holds the sender's limits of the tests whose transfer fails.
var fastSender = xmodem.Sender{
	StartTimeout: 20 * time.Millisecond,
	StartTries:   2,
	AckTimeout:   20 * time.Millisecond,
	Retries:      1,
}

// image returns 4096 bytes of a fixed pattern.
func image() []byte {
	img := make([]byte, ImageSize)
	for i := range img {
		img[i] = byte(i*7 + i>>8)
	}
	return img
}

// recConn is the client end of a pipe. It records every written chunk,
// the reads and whether Close was called.
type recConn struct {
	net.Conn

	mu     sync.Mutex
	writes [][]byte
	reads  int
	closed bool
}

func (r *recConn) Write(p []byte) (int, error) {
	n, err := r.Conn.Write(p)
	r.mu.Lock()
	r.writes = append(r.writes, bytes.Clone(p[:n]))
	r.mu.Unlock()
	return n, err
}

func (r *recConn) Read(p []byte) (int, error) {
	r.mu.Lock()
	r.reads++
	r.mu.Unlock()
	return r.Conn.Read(p)
}

func (r *recConn) Close() error {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	return r.Conn.Close()
}

func (r *recConn) written() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	return bytes.Join(r.writes, nil)
}

func (r *recConn) wasClosed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closed
}

// pipe returns a recording client end and the peer end of a net.Pipe.
func pipe(t *testing.T) (*recConn, net.Conn) {
	t.Helper()
	a, b := net.Pipe()
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
	return &recConn{Conn: a}, b
}

// checkWritten fails unless the client closed the connection and wrote,
// in order, nothing, or "\r\n", or "\r\ne", or "\r\ne" followed only by
// whole XMODEM frames and EOT bytes.
func checkWritten(t *testing.T, rec *recConn) {
	t.Helper()
	if !rec.wasClosed() {
		t.Error("not closed")
	}
	w := rec.written()
	switch string(w) {
	case "", "\r\n", "\r\ne":
		return
	}
	if !bytes.HasPrefix(w, []byte("\r\ne")) {
		t.Fatalf("written %q: not the session's start", w)
	}
	w = w[3:]
	for len(w) > 0 {
		switch {
		case w[0] == eot:
			w = w[1:]
		case w[0] == soh && len(w) >= 133 && w[2] == ^w[1] && checkCRC(w[3:131], w[131:133]):
			w = w[133:]
		default:
			t.Fatalf("written: %q is not a whole frame or EOT", w[:min(len(w), 16)])
		}
	}
}

func checkCRC(body, sum []byte) bool {
	var c uint16
	for _, b := range body {
		c ^= uint16(b) << 8
		for range 8 {
			if c&0x8000 != 0 {
				c = c<<1 ^ 0x1021
			} else {
				c <<= 1
			}
		}
	}
	return sum[0] == byte(c>>8) && sum[1] == byte(c)
}

// peer plays the bootloader's side over the peer end of a pipe. A
// background reader drains everything the client writes, so a client
// write never blocks; the script runs in its own goroutine.
type peer struct {
	t    *testing.T
	c    net.Conn
	in   chan []byte
	have []byte
	done chan struct{}

	payload []byte // the data of the acknowledged blocks, in order
}

// play starts script on the peer end; wait ends it.
func play(t *testing.T, c net.Conn, script func(p *peer)) *peer {
	t.Helper()
	p := &peer{t: t, c: c, in: make(chan []byte, 64), done: make(chan struct{})}
	go func() {
		defer close(p.in)
		buf := make([]byte, 4096)
		for {
			n, err := c.Read(buf)
			if n > 0 {
				p.in <- bytes.Clone(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		defer close(p.done)
		script(p)
	}()
	return p
}

// wait waits for the script to end.
func (p *peer) wait() {
	p.t.Helper()
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		p.t.Fatal("the peer's script did not end")
	}
}

// send writes s; an error (the client closed) is ignored.
func (p *peer) send(s string) { _, _ = p.c.Write([]byte(s)) }

// take returns the next n bytes the client wrote, or false when the
// client closed first.
func (p *peer) take(n int) ([]byte, bool) {
	for len(p.have) < n {
		select {
		case b, ok := <-p.in:
			if !ok {
				return nil, false
			}
			p.have = append(p.have, b...)
		case <-time.After(10 * time.Second):
			p.t.Error("the peer waited 10 s for the client")
			return nil, false
		}
	}
	b := p.have[:n]
	p.have = p.have[n:]
	return b, true
}

// quiet reports whether the client wrote nothing for d.
func (p *peer) quiet(d time.Duration) bool {
	if len(p.have) > 0 {
		return false
	}
	select {
	case b, ok := <-p.in:
		if ok {
			p.have = append(p.have, b...)
		}
		return false
	case <-time.After(d):
		return true
	}
}

// expect takes len(s) bytes and checks they are s.
func (p *peer) expect(s string) bool {
	b, ok := p.take(len(s))
	if !ok {
		p.t.Errorf("the client closed while the peer waited for %q", s)
		return false
	}
	if string(b) != s {
		p.t.Errorf("the client wrote %q, want %q", b, s)
		return false
	}
	return true
}

// banner sends the idle banner.
func (p *peer) banner() { p.send(banner) }

// menu waits for the CR LF and shows the menu.
func (p *peer) menu() bool {
	if !p.expect("\r\n") {
		return false
	}
	p.send(firstOut)
	return true
}

// prompt waits for the e and shows the prompt.
func (p *peer) prompt() bool {
	if !p.expect("e") {
		return false
	}
	p.send(promptOut)
	return true
}

// frame takes one frame or EOT. It returns the frame's first byte and
// the block number and data of a frame.
func (p *peer) frame() (kind, n byte, data []byte, ok bool) {
	b, ok := p.take(1)
	if !ok {
		return 0, 0, nil, false
	}
	if b[0] != soh {
		return b[0], 0, nil, true
	}
	rest, ok := p.take(132)
	if !ok {
		return 0, 0, nil, false
	}
	return soh, rest[0], rest[2:130], true
}

// blocks takes and acknowledges n blocks (n < 0: all of them and the
// EOT) after the client's request.
func (p *peer) blocks(n int) bool {
	for i := 0; n < 0 || i < n; i++ {
		kind, num, data, ok := p.frame()
		if !ok {
			p.t.Error("the client closed during the transfer")
			return false
		}
		switch {
		case kind == eot && n < 0:
			p.send(string(ack))
			return true
		case kind != soh:
			p.t.Errorf("the client wrote %#x, want a frame", kind)
			return false
		case int(num) != len(p.payload)/128+1:
			p.t.Errorf("block %d, want %d", num, len(p.payload)/128+1)
			return false
		}
		p.payload = append(p.payload, data...)
		p.send(string(ack))
	}
	return true
}

// whole plays the whole session.
func (p *peer) whole() {
	p.banner()
	if p.menu() && p.prompt() {
		p.send("C")
		p.blocks(-1)
	}
}

func TestText(t *testing.T) {
	img := image()
	text := Text(img)
	if len(text) != 11532 {
		t.Errorf("len = %d, want 11532", len(text))
	}
	if !bytes.HasSuffix(text, []byte(":00000001F\r\n")) {
		t.Errorf("ends in %q", text[len(text)-16:])
	}
	for i, b := range text {
		if b == '\n' && (i == 0 || text[i-1] != '\r') {
			t.Fatalf("a \\n without \\r at %d", i)
		}
	}
	m := backup.ParseMCm(strings.Split(string(text), "\r\n"))
	if len(m.Problems) != 0 {
		t.Errorf("problems: %v", m.Problems)
	}
	if !bytes.Equal(m.Image, img) {
		t.Error("the image read back differs")
	}
}

func TestRestoreSent(t *testing.T) {
	rec, end := pipe(t)
	p := play(t, end, (*peer).whole)
	img := image()
	out, err := Restore(context.Background(), rec, img, Options{})
	p.wait()
	if out != Sent || err != nil {
		t.Fatalf("Restore = %v, %v; want sent, nil", out, err)
	}
	if got := bytes.TrimRight(p.payload, "\x1a"); !bytes.Equal(got, Text(img)) {
		t.Errorf("payload: %d bytes, want Text(img), %d bytes", len(got), len(Text(img)))
	}
	checkWritten(t, rec)
}

func TestRestoreImageSize(t *testing.T) {
	for _, size := range []int{ImageSize - 1, ImageSize + 1} {
		rec, _ := pipe(t)
		out, err := Restore(context.Background(), rec, make([]byte, size), Options{})
		if out != NotStarted || !errors.Is(err, ErrImageSize) {
			t.Errorf("%d bytes: Restore = %v, %v; want not started, ErrImageSize", size, out, err)
		}
		if w := rec.written(); len(w) != 0 || rec.reads != 0 {
			t.Errorf("%d bytes: written %q, %d reads; want none", size, w, rec.reads)
		}
		checkWritten(t, rec)
	}
}

func TestRestoreNoBanner(t *testing.T) {
	rec, end := pipe(t)
	p := play(t, end, func(*peer) {})
	out, err := Restore(context.Background(), rec, image(), Options{BannerWait: short})
	p.wait()
	if out != NotStarted || !errors.Is(err, ErrNoBanner) {
		t.Errorf("Restore = %v, %v; want not started, ErrNoBanner", out, err)
	}
	if w := rec.written(); len(w) != 0 {
		t.Errorf("written %q", w)
	}
	checkWritten(t, rec)
}

// A display frame on the wire: "<", backlight, key, layout, the four
// 16-character lines, ">".
var displayFrame = fmt.Sprintf("<102%-64s>", "SOAK 1.0b")

func TestRestoreBusy(t *testing.T) {
	report := reportLine + strings.Repeat("?", 277) + "~ 4A}"
	for name, line := range map[string]string{
		"report":              report + "\r\n",
		"report tail":         "  93.0 ~ 4A}\r\n",
		"frame":               displayFrame + "\r\n",
		"frame tail":          "  1.0b          >\r\n",
		"frame glued, report": displayFrame[:20] + report + "\r\n",
	} {
		rec, end := pipe(t)
		p := play(t, end, func(p *peer) { p.send(line) })
		out, err := Restore(context.Background(), rec, image(), Options{})
		p.wait()
		if out != NotStarted || !errors.Is(err, ErrBusy) {
			t.Errorf("%s: Restore = %v, %v; want not started, ErrBusy", name, out, err)
		}
		if w := rec.written(); len(w) != 0 {
			t.Errorf("%s: written %q", name, w)
		}
		checkWritten(t, rec)
	}
}

// The firmware's greeting after a start: help lines that hold "<" and ">"
// are not a stream. The help lines are made up for the test.
func TestRestoreAfterGreeting(t *testing.T) {
	greeting := "PID #1\r\n" +
		"MCh       this help\r\n" +
		"MC<spc>   Report on/off\r\n" +
		"MCx <n>   made-up line\r\n"
	rec, end := pipe(t)
	p := play(t, end, func(p *peer) {
		p.send(greeting)
		p.whole()
	})
	out, err := Restore(context.Background(), rec, image(), Options{})
	p.wait()
	if out != Sent || err != nil {
		t.Errorf("Restore = %v, %v; want sent, nil", out, err)
	}
	checkWritten(t, rec)
}

func TestRestoreCutBanner(t *testing.T) {
	rec, end := pipe(t)
	p := play(t, end, func(p *peer) {
		p.send("leva! (3.2)\r\n")
		p.whole()
	})
	out, err := Restore(context.Background(), rec, image(), Options{})
	p.wait()
	if out != Sent || err != nil {
		t.Errorf("Restore = %v, %v; want sent, nil", out, err)
	}
	checkWritten(t, rec)
}

func TestRestoreNoMenu(t *testing.T) {
	for name, after := range map[string]func(p *peer){
		"silent": func(*peer) {},
		"closes": func(p *peer) { _ = p.c.Close() },
	} {
		rec, end := pipe(t)
		p := play(t, end, func(p *peer) {
			p.banner()
			if p.expect("\r\n") {
				after(p)
			}
		})
		out, err := Restore(context.Background(), rec, image(), Options{MenuWait: short})
		p.wait()
		if out != ResetOnly || !errors.Is(err, ErrNoMenu) {
			t.Errorf("%s: Restore = %v, %v; want reset only, ErrNoMenu", name, out, err)
		}
		if w := rec.written(); string(w) != "\r\n" {
			t.Errorf("%s: written %q, want CR LF", name, w)
		}
		checkWritten(t, rec)
	}
}

func TestRestoreNoPrompt(t *testing.T) {
	rec, end := pipe(t)
	p := play(t, end, func(p *peer) {
		p.banner()
		if p.menu() {
			p.expect("e")
		}
	})
	out, err := Restore(context.Background(), rec, image(), Options{PromptWait: short})
	p.wait()
	if out != ResetOnly || !errors.Is(err, ErrNoPrompt) {
		t.Errorf("Restore = %v, %v; want reset only, ErrNoPrompt", out, err)
	}
	if w := rec.written(); string(w) != "\r\ne" {
		t.Errorf("written %q", w)
	}
	checkWritten(t, rec)
}

func TestRestoreNoRequest(t *testing.T) {
	rec, end := pipe(t)
	p := play(t, end, func(p *peer) {
		p.banner()
		if p.menu() {
			p.prompt()
		}
	})
	out, err := Restore(context.Background(), rec, image(), Options{Sender: fastSender})
	p.wait()
	if out != ResetOnly || !errors.Is(err, xmodem.ErrNoStart) {
		t.Errorf("Restore = %v, %v; want reset only, ErrNoStart", out, err)
	}
	if w := rec.written(); string(w) != "\r\ne" {
		t.Errorf("written %q", w)
	}
	checkWritten(t, rec)
}

// The C of "Connected to AVR", or of any text before the prompt, must
// not start the transfer: no frame may go out while the prompt is held
// back, even after more text with a C in it.
func TestRestoreCBeforePrompt(t *testing.T) {
	rec, end := pipe(t)
	p := play(t, end, func(p *peer) {
		p.banner()
		if !p.menu() || !p.expect("e") {
			return
		}
		p.send("\r\n" + menuText + "\r\nConnected to AVR\r\nC")
		if !p.quiet(200 * time.Millisecond) {
			p.t.Errorf("the client wrote %q before the prompt", p.have)
			return
		}
		p.send(promptOut)
		p.send("C")
		p.blocks(-1)
	})
	out, err := Restore(context.Background(), rec, image(), Options{})
	p.wait()
	if out != Sent || err != nil {
		t.Errorf("Restore = %v, %v; want sent, nil", out, err)
	}
	checkWritten(t, rec)
}

// A C in the same read as the prompt's line end must reach the sender.
func TestRestoreFastRequest(t *testing.T) {
	rec, end := pipe(t)
	p := play(t, end, func(p *peer) {
		p.banner()
		if p.menu() && p.expect("e") {
			p.send(promptOut + "C")
			p.blocks(-1)
		}
	})
	out, err := Restore(context.Background(), rec, image(), Options{})
	p.wait()
	if out != Sent || err != nil {
		t.Errorf("Restore = %v, %v; want sent, nil", out, err)
	}
	checkWritten(t, rec)
}

// upTo3 plays the session up to three acknowledged blocks.
func upTo3(p *peer) bool {
	p.banner()
	if !p.menu() || !p.prompt() {
		return false
	}
	p.send("C")
	return p.blocks(3)
}

func TestRestorePartial(t *testing.T) {
	for name, after := range map[string]func(p *peer){
		"silent": func(*peer) {},
		"cancel": func(p *peer) {
			if _, _, _, ok := p.frame(); ok {
				p.send(string([]byte{can, can}))
			}
		},
		"closes": func(p *peer) { _ = p.c.Close() },
	} {
		rec, end := pipe(t)
		p := play(t, end, func(p *peer) {
			if upTo3(p) {
				after(p)
			}
		})
		out, err := Restore(context.Background(), rec, image(), Options{Sender: fastSender})
		p.wait()
		var te *xmodem.TransferError
		if out != Partial || !errors.As(err, &te) || te.Acked != 3 {
			t.Errorf("%s: Restore = %v, %v; want partly written, 3 acknowledged", name, out, err)
		}
		checkWritten(t, rec)
	}
}

// A first block whose ACK never comes may be stored all the same.
func TestRestoreFirstAckLost(t *testing.T) {
	rec, end := pipe(t)
	p := play(t, end, func(p *peer) {
		p.banner()
		if !p.menu() || !p.prompt() {
			return
		}
		p.send("C")
		if _, _, _, ok := p.frame(); ok {
			_ = p.c.Close()
		}
	})
	out, err := Restore(context.Background(), rec, image(), Options{Sender: fastSender})
	p.wait()
	if out != Partial {
		t.Errorf("Restore = %v, %v; want partly written", out, err)
	}
	checkWritten(t, rec)
}

// The one failure seen on the machine: the bootloader acknowledged every
// block, then answered the end of transfer with CAN bytes and a message.
func TestRestoreBadFormat(t *testing.T) {
	rec, end := pipe(t)
	p := play(t, end, func(p *peer) {
		p.banner()
		if !p.menu() || !p.prompt() {
			return
		}
		p.send("C")
		if !p.blocks(91) {
			return
		}
		if kind, _, _, ok := p.frame(); !ok || kind != eot {
			p.t.Errorf("the client wrote %#x, want EOT", kind)
			return
		}
		p.send(strings.Repeat(string(can), 49) + "\r\nBAD FORMAT")
	})
	out, err := Restore(context.Background(), rec, image(), Options{})
	p.wait()
	var te *xmodem.TransferError
	if out != Partial || !errors.Is(err, xmodem.ErrCancelled) || !errors.As(err, &te) || te.Acked != 91 {
		t.Errorf("Restore = %v, %v; want partly written, ErrCancelled, 91 acknowledged", out, err)
	}
	checkWritten(t, rec)
}

func TestRestoreContext(t *testing.T) {
	rec, end := pipe(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := play(t, end, func(p *peer) {
		if !upTo3(p) {
			return
		}
		if _, _, _, ok := p.frame(); ok {
			cancel()
		}
	})
	// The reply limit is far away: only the close on ctx can end the
	// wait for the reply to block 4 in time.
	type result struct {
		out Outcome
		err error
	}
	res := make(chan result, 1)
	go func() {
		out, err := Restore(ctx, rec, image(), Options{Sender: xmodem.Sender{AckTimeout: time.Hour}})
		res <- result{out, err}
	}()
	var out Outcome
	var err error
	select {
	case r := <-res:
		out, err = r.out, r.err
	case <-time.After(10 * time.Second):
		t.Fatal("Restore still waits 10 s after ctx was cancelled")
	}
	p.wait()
	var te *xmodem.TransferError
	if out != Partial || !errors.Is(err, context.Canceled) || !errors.As(err, &te) || te.Acked != 3 {
		t.Errorf("Restore = %v, %v; want partly written, context.Canceled, 3 acknowledged", out, err)
	}
	checkWritten(t, rec)
}

func TestRestoreContextEarly(t *testing.T) {
	rec, end := pipe(t)
	p := play(t, end, (*peer).banner)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out, err := Restore(ctx, rec, image(), Options{})
	p.wait()
	if out != NotStarted || !errors.Is(err, context.Canceled) {
		t.Errorf("Restore = %v, %v; want not started, context.Canceled", out, err)
	}
	if w := rec.written(); len(w) != 0 {
		t.Errorf("written %q", w)
	}
	checkWritten(t, rec)
}

func TestRestoreWire(t *testing.T) {
	rec, end := pipe(t)
	p := play(t, end, (*peer).whole)
	var mu sync.Mutex
	var sent, got []byte
	o := Options{Wire: func(s bool, b []byte) {
		mu.Lock()
		defer mu.Unlock()
		if s {
			sent = append(sent, b...)
		} else {
			got = append(got, b...)
		}
	}}
	out, err := Restore(context.Background(), rec, image(), o)
	p.wait()
	if out != Sent || err != nil {
		t.Fatalf("Restore = %v, %v; want sent, nil", out, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !bytes.Equal(sent, rec.written()) {
		t.Errorf("sent chunks: %d bytes, written %d bytes", len(sent), len(rec.written()))
	}
	if !bytes.HasPrefix(got, []byte(banner)) {
		t.Errorf("read chunks start with %.20q, want the banner", got)
	}
	checkWritten(t, rec)
}

func TestOutcomeString(t *testing.T) {
	for o, want := range map[Outcome]string{
		NotStarted: "not started",
		ResetOnly:  "reset only",
		Partial:    "partly written",
		Sent:       "sent",
	} {
		if got := o.String(); got != want {
			t.Errorf("%d: %q, want %q", int(o), got, want)
		}
	}
}

func TestRestoreFirmware(t *testing.T) {
	rec, end := pipe(t)
	p := play(t, end, (*peer).whole)
	out, err := Restore(context.Background(), rec, image(), Options{Firmware: "3.2"})
	p.wait()
	if out != Sent || err != nil {
		t.Errorf("3.2: Restore = %v, %v; want sent, nil", out, err)
	}
	checkWritten(t, rec)

	for name, tc := range map[string]struct{ line, got string }{
		"other version": {"$id: leva! (3.1)\r\n", `"3.1"`},
		"no version":    {"$id: leva!\r\n", `""`},
	} {
		rec, end := pipe(t)
		p := play(t, end, func(p *peer) { p.send(tc.line) })
		out, err := Restore(context.Background(), rec, image(), Options{Firmware: "3.2"})
		p.wait()
		if out != NotStarted || !errors.Is(err, ErrFirmware) {
			t.Errorf("%s: Restore = %v, %v; want not started, ErrFirmware", name, out, err)
		}
		if err != nil && (!strings.Contains(err.Error(), `"3.2"`) || !strings.Contains(err.Error(), tc.got)) {
			t.Errorf("%s: %q does not name %s and \"3.2\"", name, err, tc.got)
		}
		if w := rec.written(); len(w) != 0 {
			t.Errorf("%s: written %q", name, w)
		}
		checkWritten(t, rec)
	}
}

// The stream check comes before the firmware check.
func TestRestoreFirmwareBusy(t *testing.T) {
	rec, end := pipe(t)
	p := play(t, end, func(p *peer) { p.send(displayFrame + "\r\n" + "$id: leva! (3.1)\r\n") })
	out, err := Restore(context.Background(), rec, image(), Options{Firmware: "3.2"})
	p.wait()
	if out != NotStarted || !errors.Is(err, ErrBusy) {
		t.Errorf("Restore = %v, %v; want not started, ErrBusy", out, err)
	}
	if w := rec.written(); len(w) != 0 {
		t.Errorf("written %q", w)
	}
	checkWritten(t, rec)
}

func TestRestoreBannerCallback(t *testing.T) {
	rec, end := pipe(t)
	p := play(t, end, (*peer).whole)
	var lines []string
	o := Options{Banner: func(l string) { lines = append(lines, l) }}
	out, err := Restore(context.Background(), rec, image(), o)
	p.wait()
	if out != Sent || err != nil {
		t.Errorf("Restore = %v, %v; want sent, nil", out, err)
	}
	if len(lines) != 1 || lines[0] != "$id: leva! (3.2)" {
		t.Errorf("Banner got %q, want one call with the banner", lines)
	}
	checkWritten(t, rec)
}

func TestDial(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	accepted := make(chan struct{})
	go func() {
		if c, err := ln.Accept(); err == nil {
			_ = c.Close()
			close(accepted)
		}
	}()
	c, err := Dial(context.Background(), ln.Addr().String())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	_ = c.Close()
	select {
	case <-accepted:
	case <-time.After(10 * time.Second):
		t.Error("the listener did not accept")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if c, err := Dial(ctx, ln.Addr().String()); err == nil {
		_ = c.Close()
		t.Error("Dial with a done ctx: no error")
	}

	// Port 0 is never listened on: connect(2) to it is refused at once, on
	// loopback, with no other process able to take it (a freed port could be).
	if c, err := Dial(context.Background(), "127.0.0.1:0"); err == nil {
		_ = c.Close()
		t.Error("Dial to port 0: no error")
	}
}
