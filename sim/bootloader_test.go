package sim

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/fixture"
	"github.com/thomasbach-dev/medewi/xmodem"
)

const (
	menuText    = "(q)uit (c)lear (f)lash (e)eprom (r)eset (p)ass-through (b)ootloader (s)ignal"
	menuFirst   = "\r\nConnected to AVR\r\n" + "\r\n" + menuText + "\r\n"
	menuRepeat  = "\r\n" + menuText + "\r\n"
	exitText    = "\r\nExit\r\n"
	resetText   = "\r\nReset AVR\r\n"
	greetingNoH = "PID #1\r\n"
)

var pongResp = map[string][]string{"MCh": {"pong", "two"}}

const pongGreeting = "PID #1\r\npong\r\ntwo\r\n"

func startBoot(t *testing.T, cfg Config) *fakeSim {
	t.Helper()
	cfg.BootloaderAddr = "127.0.0.1:0"
	if cfg.IdleTimeout == 0 {
		cfg.IdleTimeout = time10s
	}
	return startFake(t, cfg)
}

func dialBoot(t *testing.T, s *fakeSim) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", s.BootloaderAddr().String())
	if err != nil {
		t.Fatalf("dial bootloader: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// dialMain dials the main port without a bufio reader, so readN sees
// every byte.
func dialMain(t *testing.T, s *fakeSim) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", s.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func readN(t *testing.T, c net.Conn, n int) []byte {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	b := make([]byte, n)
	if got, err := io.ReadFull(c, b); err != nil {
		t.Fatalf("read %d bytes: %v (got %q)", n, err, b[:got])
	}
	return b
}

func expectBytes(t *testing.T, c net.Conn, want string) {
	t.Helper()
	if got := string(readN(t, c, len(want))); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// expectSilence asserts that nothing arrives within 50 ms and the
// connection stays open.
func expectSilence(t *testing.T, c net.Conn) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	b := make([]byte, 256)
	n, err := c.Read(b)
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() {
		t.Fatalf("expected silence, got %q, err %v", b[:n], err)
	}
}

func sendBytes(t *testing.T, c net.Conn, p string) {
	t.Helper()
	if _, err := c.Write([]byte(p)); err != nil {
		t.Fatal(err)
	}
}

func lineIs(want lineState) func(*Server) bool {
	return func(s *Server) bool { return s.line == want }
}

// enterMenu sends a first byte on the bootloader connection and moves the
// clock to the menu's first output, which every conn in readers must read.
func enterMenu(t *testing.T, h *fakeSim, boot net.Conn, readers ...net.Conn) {
	t.Helper()
	sendBytes(t, boot, "\r\n")
	h.waitFor(t, "bootloader", lineIs(lineBoot))
	h.advance(t, 250*time.Millisecond)
	for _, c := range readers {
		expectBytes(t, c, menuFirst)
	}
}

// bootAndMain starts a sim with a bootloader port, dials both ports and
// reads their banners.
func bootAndMain(t *testing.T, cfg Config) (*fakeSim, net.Conn, net.Conn) {
	t.Helper()
	h := startBoot(t, cfg)
	main := dialMain(t, h)
	expectBytes(t, main, bannerLine)
	boot := dialBoot(t, h)
	expectBytes(t, boot, bannerLine)
	return h, boot, main
}

func TestBootBannerBeforeFirstByte(t *testing.T) {
	h := startBoot(t, Config{})
	boot := dialBoot(t, h)
	expectBytes(t, boot, bannerLine)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.line != lineFirmware {
		t.Fatalf("line = %v, want firmware", h.line)
	}
}

func TestBootCloseWithoutData(t *testing.T) {
	h, boot, main := bootAndMain(t, Config{Responses: map[string][]string{"MCh": {"pong"}}})
	_ = boot.Close()
	h.waitFor(t, "bootloader client gone", func(s *Server) bool { return len(s.clients) == 1 })
	h.advance(t, time.Second)
	if n := h.BootloaderForbidden(); n != 0 {
		t.Fatalf("forbidden = %d", n)
	}
	sendBytes(t, main, "MCh\r\n")
	expectBytes(t, main, "pong\r\n") // no greeting before it
	expectSilence(t, main)
}

func TestBootMenuTiming(t *testing.T) {
	h := startBoot(t, Config{})
	boot := dialBoot(t, h)
	expectBytes(t, boot, bannerLine)
	sendBytes(t, boot, "\r\n")
	h.waitFor(t, "bootloader", lineIs(lineBoot))
	h.advance(t, 249*time.Millisecond)
	expectSilence(t, boot)
	h.advance(t, time.Millisecond)
	expectBytes(t, boot, menuFirst)
	h.advance(t, 999*time.Millisecond)
	expectSilence(t, boot)
	h.advance(t, time.Millisecond)
	expectBytes(t, boot, menuRepeat)
	h.advance(t, time.Second)
	expectBytes(t, boot, menuRepeat)
}

func TestBootFirstDataDropped(t *testing.T) {
	h := startBoot(t, Config{})
	boot := dialBoot(t, h)
	expectBytes(t, boot, bannerLine)
	sendBytes(t, boot, "e")
	h.waitFor(t, "bootloader", lineIs(lineBoot))
	h.advance(t, 250*time.Millisecond)
	expectBytes(t, boot, menuFirst)
	h.mu.Lock()
	st, rec := h.boot, len(h.received)
	h.mu.Unlock()
	if st != bootMenu {
		t.Fatalf("boot state = %v, want menu", st)
	}
	if rec != 0 {
		t.Fatalf("received %d lines", rec)
	}
}

func TestBootSharedOutput(t *testing.T) {
	h, boot, main := bootAndMain(t, Config{})
	enterMenu(t, h, boot, boot, main)
	h.advance(t, time.Second)
	expectBytes(t, boot, menuRepeat)
	expectBytes(t, main, menuRepeat)
	expectSilence(t, main) // still connected: a timeout, not EOF
}

func TestBootQuit(t *testing.T) {
	h, boot, main := bootAndMain(t, Config{Responses: pongResp})
	enterMenu(t, h, boot, boot, main)
	sendBytes(t, boot, "q")
	h.waitFor(t, "q taken", func(s *Server) bool { return s.boot != bootMenu })
	h.advance(t, 4*time.Millisecond)
	expectSilence(t, boot)
	h.advance(t, time.Millisecond)
	expectBytes(t, boot, exitText)
	expectBytes(t, main, exitText)
	h.advance(t, 399*time.Millisecond)
	expectSilence(t, boot)
	h.advance(t, time.Millisecond)
	expectBytes(t, boot, pongGreeting)
	expectBytes(t, main, pongGreeting)
	// After q, the bootloader connection's input reaches the firmware.
	sendBytes(t, boot, "MCh\r\n")
	expectBytes(t, boot, "pong\r\ntwo\r\n")
	sendBytes(t, main, "MCh\r\n")
	expectBytes(t, main, "pong\r\ntwo\r\n")
	expectBytes(t, main, "pong\r\ntwo\r\n")
}

func TestBootGreetingWithoutMCh(t *testing.T) {
	h, boot, main := bootAndMain(t, Config{})
	enterMenu(t, h, boot, boot, main)
	sendBytes(t, boot, "q")
	h.waitFor(t, "q taken", func(s *Server) bool { return s.boot != bootMenu })
	h.advance(t, 405*time.Millisecond)
	expectBytes(t, main, exitText+greetingNoH)
	expectSilence(t, main)
}

func TestBootCloseResets(t *testing.T) {
	h, boot, main := bootAndMain(t, Config{Responses: pongResp})
	enterMenu(t, h, boot, boot, main)
	_ = boot.Close()
	h.waitFor(t, "firmware starting", lineIs(lineStarting))
	h.advance(t, 399*time.Millisecond)
	expectSilence(t, main)
	h.advance(t, time.Millisecond)
	expectBytes(t, main, pongGreeting)
	h.advance(t, 3*time.Second)
	expectSilence(t, main) // the menu repeats stopped
	sendBytes(t, main, "MCh\r\n")
	expectBytes(t, main, "pong\r\ntwo\r\n")
}

func TestBootCloseAfterQuitResetsAgain(t *testing.T) {
	h, boot, main := bootAndMain(t, Config{
		Responses: pongResp,
		Stream:    []fixture.Event{rx(0, "r0\r\n"), rx(100, "r1\r\n")},
	})
	enterMenu(t, h, boot, boot, main)
	sendBytes(t, boot, "q")
	h.waitFor(t, "q taken", func(s *Server) bool { return s.boot != bootMenu })
	h.advance(t, 405*time.Millisecond)
	expectBytes(t, main, exitText+pongGreeting)
	expectBytes(t, boot, exitText+pongGreeting)
	sendBytes(t, main, "MCr\r\n")
	expectBytes(t, main, "r0\r\n")
	h.advance(t, 100*time.Millisecond)
	expectBytes(t, main, "r1\r\n")
	_ = boot.Close()
	h.waitFor(t, "firmware reset", func(s *Server) bool {
		return s.line == lineStarting && !s.reporting && !replayOn(s)
	})
	h.advance(t, 400*time.Millisecond)
	expectBytes(t, main, pongGreeting) // no report before it
	h.advance(t, time.Second)
	expectSilence(t, main) // reports stay off
}

func TestBootKeysFromPort23(t *testing.T) {
	h, boot, main := bootAndMain(t, Config{Responses: pongResp})
	enterMenu(t, h, boot, boot, main)
	sendBytes(t, main, "MCr\r\n")
	h.waitFor(t, "r taken", func(s *Server) bool { return s.boot == bootDone })
	if n := h.BootloaderForbidden(); n != 1 {
		t.Fatalf("forbidden = %d, want 1", n)
	}
	expectBytes(t, boot, resetText)
	expectBytes(t, main, resetText)
	h.advance(t, 3*time.Second)
	expectSilence(t, boot)
	expectSilence(t, main)
	if got := h.Received(); slices.Contains(got, "MCr") {
		t.Fatalf("Received = %q", got)
	}
}

func TestBootForbiddenKeys(t *testing.T) {
	h, boot, main := bootAndMain(t, Config{})
	enterMenu(t, h, boot, boot, main)
	for i, k := range []string{"c", "f", "p", "b", "s"} {
		sendBytes(t, main, k)
		want := i + 1
		h.waitFor(t, "key "+k, func(s *Server) bool { return s.forbidden == want })
		h.advance(t, time.Second)
		expectBytes(t, boot, menuRepeat)
		expectBytes(t, main, menuRepeat)
	}
	// E clears the EEPROM on the machine: forbidden, counted.
	sendBytes(t, main, "E")
	h.waitFor(t, "key E", func(s *Server) bool { return s.forbidden == 6 })
	h.advance(t, time.Second)
	expectBytes(t, boot, menuRepeat)
	expectBytes(t, main, menuRepeat)
	// Ignored keys; the "c" after them shows they were taken.
	sendBytes(t, main, "C")
	sendBytes(t, main, "M")
	sendBytes(t, main, "x")
	sendBytes(t, main, "\r\n")
	sendBytes(t, main, "c")
	h.waitFor(t, "last key", func(s *Server) bool { return s.forbidden >= 7 })
	if n := h.BootloaderForbidden(); n != 7 {
		t.Fatalf("forbidden = %d, want 7", n)
	}
	h.advance(t, time.Second)
	expectBytes(t, main, menuRepeat)
}

func TestBootKeysBeforeMenuDropped(t *testing.T) {
	h := startBoot(t, Config{})
	boot := dialBoot(t, h)
	expectBytes(t, boot, bannerLine)
	sendBytes(t, boot, "\r\n")
	h.waitFor(t, "bootloader", lineIs(lineBoot))
	for _, k := range []string{"e", "q", "r"} {
		sendBytes(t, boot, k)
		expectSilence(t, boot) // also gives the sim time to take the key
	}
	h.advance(t, 250*time.Millisecond)
	expectBytes(t, boot, menuFirst)
	h.mu.Lock()
	st, n := h.boot, h.forbidden
	h.mu.Unlock()
	if st != bootMenu || n != 0 {
		t.Fatalf("boot state %v, forbidden %d; want menu, 0", st, n)
	}
	h.advance(t, time.Second)
	expectBytes(t, boot, menuRepeat)
	sendBytes(t, boot, "e")
	h.waitFor(t, "waiting", bootIs(bootWaiting))
	h.advance(t, 12*time.Millisecond)
	expectBytes(t, boot, promptText)
}

func TestBootDelaysDivideBySpeed(t *testing.T) {
	t.Run("speed 10", func(t *testing.T) {
		h := startBoot(t, Config{Speed: 10})
		boot := dialBoot(t, h)
		expectBytes(t, boot, bannerLine)
		sendBytes(t, boot, "\r\n")
		h.waitFor(t, "bootloader", lineIs(lineBoot))
		h.advance(t, 24*time.Millisecond)
		expectSilence(t, boot)
		h.advance(t, time.Millisecond)
		expectBytes(t, boot, menuFirst)
		h.advance(t, 99*time.Millisecond)
		expectSilence(t, boot)
		h.advance(t, time.Millisecond)
		expectBytes(t, boot, menuRepeat)
	})
	t.Run("floor of 1 ms", func(t *testing.T) {
		h := startBoot(t, Config{Speed: 1e12})
		boot := dialBoot(t, h)
		expectBytes(t, boot, bannerLine)
		sendBytes(t, boot, "\r\n")
		h.waitFor(t, "bootloader", lineIs(lineBoot))
		h.advance(t, 999*time.Microsecond)
		expectSilence(t, boot)
		h.advance(t, time.Microsecond)
		expectBytes(t, boot, menuFirst)
		h.advance(t, 999*time.Microsecond)
		expectSilence(t, boot)
		h.advance(t, time.Microsecond)
		expectBytes(t, boot, menuRepeat)
	})
}

func TestBootOnlyLastProgrammerCloseStartsFirmware(t *testing.T) {
	h, boot, main := bootAndMain(t, Config{Responses: pongResp})
	enterMenu(t, h, boot, boot, main)
	boot2 := dialBoot(t, h)
	h.waitFor(t, "second client", func(s *Server) bool { return len(s.clients) == 3 })
	sendBytes(t, boot2, "x")
	h.waitFor(t, "second programmer", func(s *Server) bool {
		n := 0
		for c := range s.clients {
			if c.programming {
				n++
			}
		}
		return n == 2
	})
	h.advance(t, 250*time.Millisecond)
	for _, c := range []net.Conn{boot, main, boot2} {
		expectBytes(t, c, menuFirst)
	}
	_ = boot.Close()
	h.waitFor(t, "first programmer gone", func(s *Server) bool { return len(s.clients) == 2 })
	h.mu.Lock()
	line, st := h.line, h.boot
	h.mu.Unlock()
	if line != lineBoot || st != bootMenu {
		t.Fatalf("line %v, boot %v; want bootloader, menu", line, st)
	}
	h.advance(t, time.Second)
	expectBytes(t, main, menuRepeat)
	expectBytes(t, boot2, menuRepeat)
	_ = boot2.Close()
	h.waitFor(t, "firmware starting", lineIs(lineStarting))
	h.advance(t, 399*time.Millisecond)
	expectSilence(t, main)
	h.advance(t, time.Millisecond)
	expectBytes(t, main, pongGreeting)
}

func TestBootStopsReporting(t *testing.T) {
	h := startBoot(t, Config{
		Responses: pongResp,
		Stream:    []fixture.Event{rx(0, "r0\r\n"), rx(100, "r1\r\n")},
	})
	main := dialMain(t, h)
	expectBytes(t, main, bannerLine)
	sendBytes(t, main, "MCr\r\n")
	expectBytes(t, main, "r0\r\n")
	h.advance(t, 100*time.Millisecond)
	expectBytes(t, main, "r1\r\n")
	boot := dialBoot(t, h) // no banner: reporting is on
	sendBytes(t, boot, "x")
	h.waitFor(t, "bootloader", func(s *Server) bool { return s.line == lineBoot && !s.reporting && !replayOn(s) })
	h.advance(t, 250*time.Millisecond)
	expectBytes(t, main, menuFirst)
	h.advance(t, time.Second)
	expectBytes(t, main, menuRepeat)
	sendBytes(t, boot, "q")
	h.waitFor(t, "q taken", func(s *Server) bool { return s.boot != bootMenu })
	h.advance(t, 405*time.Millisecond)
	expectBytes(t, main, exitText+pongGreeting)
	h.advance(t, time.Second)
	expectSilence(t, main)
	sendBytes(t, main, "MCr\r\n")
	expectBytes(t, main, "r0\r\n")
}

func TestBootNoHeartbeat(t *testing.T) {
	h := startBoot(t, Config{BannerInterval: 10 * time.Millisecond})
	boot := dialBoot(t, h)
	expectBytes(t, boot, bannerLine)
	sendBytes(t, boot, "x")
	h.waitFor(t, "bootloader", lineIs(lineBoot))
	// Drain the banners sent before the reset.
	var got []byte
	b := make([]byte, 256)
	for end := time.Now().Add(time.Second); ; {
		if time.Now().After(end) {
			t.Fatalf("banners keep coming after the reset: %q", got)
		}
		_ = boot.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
		n, err := boot.Read(b)
		got = append(got, b[:n]...)
		if err != nil {
			break
		}
	}
	if string(got) != strings.Repeat(bannerLine, len(got)/len(bannerLine)) {
		t.Fatalf("before the reset: %q", got)
	}
	expectSilence(t, boot)
}

func TestBootNoBannerOnConnectInBootloader(t *testing.T) {
	h, boot, main := bootAndMain(t, Config{})
	enterMenu(t, h, boot, boot, main)
	main2 := dialMain(t, h)
	boot2 := dialBoot(t, h)
	h.waitFor(t, "new clients", func(s *Server) bool { return len(s.clients) == 4 })
	expectSilence(t, main2)
	expectSilence(t, boot2)
	h.advance(t, time.Second)
	for _, c := range []net.Conn{boot, main, main2, boot2} {
		expectBytes(t, c, menuRepeat)
	}
}

// stopWithin asserts that Stop returns within 2 s.
func stopWithin(t *testing.T, h *fakeSim) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		_ = h.Stop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop hangs")
	}
}

func TestBootStopInMenu(t *testing.T) {
	t.Run("menu", func(t *testing.T) {
		h, boot, main := bootAndMain(t, Config{})
		enterMenu(t, h, boot, boot, main)
		stopWithin(t, h)
	})
	t.Run("starting", func(t *testing.T) {
		h, boot, main := bootAndMain(t, Config{})
		enterMenu(t, h, boot, boot, main)
		sendBytes(t, boot, "q")
		h.waitFor(t, "q taken", func(s *Server) bool { return s.boot != bootMenu })
		h.advance(t, 5*time.Millisecond)
		h.mu.Lock()
		line := h.line
		h.mu.Unlock()
		if line != lineStarting {
			t.Fatalf("line = %v, want starting", line)
		}
		stopWithin(t, h)
	})
}

func TestNoBootloaderByDefault(t *testing.T) {
	s := start(t, Config{})
	if a := s.BootloaderAddr(); a != nil {
		t.Fatalf("BootloaderAddr = %v", a)
	}
}

const (
	promptText = "\r\nWaiting for XMODEM...\r\n"
	ackByte    = "\x06"
)

var badFormatText = strings.Repeat("\x18", 49) + "\r\nBAD FORMAT"

func bootIs(want bootState) func(*Server) bool {
	return func(s *Server) bool { return s.boot == want }
}

func acks(n int) string { return strings.Repeat(ackByte, n) }

// enterWaiting sends a first byte on boot, moves the clock to the menu
// (which boot and readers read), sends e and waits for the waiting state.
// The prompt is due 12 ms later.
func enterWaiting(t *testing.T, h *fakeSim, boot net.Conn, readers ...net.Conn) {
	t.Helper()
	enterMenu(t, h, boot, append([]net.Conn{boot}, readers...)...)
	sendBytes(t, boot, "e")
	h.waitFor(t, "waiting", bootIs(bootWaiting))
}

// startSend runs snd over conn in a goroutine and, right after
// enterWaiting, moves the clock to the first C (prompt +12 ms, C +500 ms).
// From then on every reply comes at once, so the clock stays still.
func startSend(t *testing.T, h *fakeSim, conn net.Conn, snd xmodem.Sender, data []byte) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- snd.Send(context.Background(), xmodem.NewPort(conn), data) }()
	h.advance(t, 512*time.Millisecond)
	return done
}

func waitSend(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("sender hangs")
		return nil
	}
}

// sendImage sends data with a default xmodem.Sender, right after
// enterWaiting.
func sendImage(t *testing.T, h *fakeSim, conn net.Conn, data []byte) error {
	t.Helper()
	return waitSend(t, startSend(t, h, conn, xmodem.Sender{}, data))
}

// xmCRC is the CRC-16 of XMODEM.
func xmCRC(data []byte) uint16 {
	var c uint16
	for _, b := range data {
		c ^= uint16(b) << 8
		for range 8 {
			if c&0x8000 != 0 {
				c = c<<1 ^ 0x1021
			} else {
				c <<= 1
			}
		}
	}
	return c
}

// xmFrame is block n (from 1) of text as a frame, padded with 0x1A.
func xmFrame(n int, text []byte) []byte {
	body := bytes.Repeat([]byte{xmodem.Pad}, xmodem.BlockSize)
	copy(body, text[(n-1)*xmodem.BlockSize:])
	c := xmCRC(body)
	f := append([]byte{0x01, byte(n), ^byte(n)}, body...)
	return append(f, byte(c>>8), byte(c))
}

// sendFrames, right after enterWaiting, moves the clock to the first C,
// reads the prompt and the C on boot, then writes blocks 1..n of text,
// each after the ACK of the one before.
func sendFrames(t *testing.T, h *fakeSim, boot net.Conn, text []byte, n int) {
	t.Helper()
	h.advance(t, 512*time.Millisecond)
	expectBytes(t, boot, promptText+"C")
	for i := 1; i <= n; i++ {
		sendBytes(t, boot, string(xmFrame(i, text)))
		expectBytes(t, boot, ackByte)
	}
}

// mixed is the image after the bytes sent of b's hex text reached an
// image that held a: the records wholly inside sent are b's, the rest a's.
func mixed(a, b, sent []byte) []byte {
	border := bytes.Count(sent, []byte("\n")) * 16
	return append(append([]byte(nil), b[:border]...), a[border:]...)
}

func imageResp(a []byte) map[string][]string {
	return map[string][]string{"MCh": pongResp["MCh"], "MCm": mcmLines(a)}
}

func expectImage(t *testing.T, h *fakeSim, want []byte) {
	t.Helper()
	if got := h.Image(); !bytes.Equal(got, want) {
		i := 0
		for i < len(got) && got[i] == want[i] {
			i++
		}
		t.Fatalf("image differs from byte %d on", i)
	}
}

func TestBootPromptTiming(t *testing.T) {
	h := startBoot(t, Config{})
	boot := dialBoot(t, h)
	expectBytes(t, boot, bannerLine)
	enterWaiting(t, h, boot)
	h.advance(t, 11*time.Millisecond)
	expectSilence(t, boot)
	h.advance(t, time.Millisecond)
	expectBytes(t, boot, promptText)
	h.advance(t, 499*time.Millisecond)
	expectSilence(t, boot)
	h.advance(t, time.Millisecond)
	expectBytes(t, boot, "C")
	h.advance(t, time.Second)
	expectBytes(t, boot, "C")
	h.advance(t, time.Second)
	expectBytes(t, boot, "C")
	expectSilence(t, boot)
}

// restoreImage restores testImage(0x33) into a sim that holds
// testImage(0x5A), with a port-23 client listening.
func restoreImage(t *testing.T) (h *fakeSim, boot, main net.Conn, b []byte) {
	t.Helper()
	a := testImage(0x5A)
	b = testImage(0x33)
	h, boot, main = bootAndMain(t, Config{Responses: imageResp(a)})
	expectImage(t, h, a)
	text := hexText(b)
	if len(text) != 11532 || (len(text)+xmodem.BlockSize-1)/xmodem.BlockSize != 91 {
		t.Fatalf("hex text is %d bytes", len(text))
	}
	enterWaiting(t, h, boot, main)
	if err := sendImage(t, h, boot, text); err != nil {
		t.Fatalf("Send: %v", err)
	}
	return h, boot, main, b
}

func TestBootRestore(t *testing.T) {
	h, boot, main, b := restoreImage(t)
	expectImage(t, h, b)
	expectBytes(t, main, promptText+"C"+acks(92))
	_ = boot.Close()
	h.waitFor(t, "firmware starting", lineIs(lineStarting))
	h.advance(t, 399*time.Millisecond)
	expectSilence(t, main)
	h.advance(t, time.Millisecond)
	expectBytes(t, main, pongGreeting)
	sendBytes(t, main, "MCm\r\n")
	expectBytes(t, main, string(hexText(b)))
	expectSilence(t, main)
}

func TestBootRestoreSeenOnPort23(t *testing.T) {
	_, _, main, _ := restoreImage(t)
	expectBytes(t, main, promptText+"C"+acks(92)) // 91 blocks and the EOT
	expectSilence(t, main)
}

func TestBootDoneIsSilent(t *testing.T) {
	h, boot, main, _ := restoreImage(t)
	expectBytes(t, main, promptText+"C"+acks(92))
	h.waitFor(t, "done", bootIs(bootDone))
	for _, k := range []string{"q", "\r\n", "e"} {
		sendBytes(t, boot, k)
		expectSilence(t, boot) // also gives the sim time to take the key
	}
	h.advance(t, 5*time.Second)
	expectSilence(t, boot)
	expectSilence(t, main)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.line != lineBoot || h.boot != bootDone || h.forbidden != 0 {
		t.Fatalf("line %v, boot %v, forbidden %d", h.line, h.boot, h.forbidden)
	}
}

func TestBootBadFormat(t *testing.T) {
	a, b := testImage(0x5A), testImage(0x33)
	h, boot, main := bootAndMain(t, Config{Responses: imageResp(a)})
	lines := bytes.SplitAfter(hexText(b), []byte("\n"))
	text := bytes.Join(lines[:30], nil)
	if len(text) != 1350 {
		t.Fatalf("text is %d bytes", len(text))
	}
	enterWaiting(t, h, boot, main)
	done := startSend(t, h, boot, xmodem.Sender{}, text)
	expectBytes(t, main, promptText+"C"+acks(11))
	h.waitFor(t, "EOT", bootIs(bootDone))
	h.advance(t, 56*time.Millisecond)
	expectSilence(t, main)
	h.advance(t, time.Millisecond)
	expectBytes(t, main, badFormatText)
	if err := waitSend(t, done); !errors.Is(err, xmodem.ErrCancelled) {
		t.Fatalf("Send = %v, want cancelled", err)
	}
	expectImage(t, h, append(append([]byte(nil), b[:480]...), a[480:]...))
	h.advance(t, 5*time.Second)
	expectSilence(t, main)
}

func TestBootCutTransfer(t *testing.T) {
	a, b := testImage(0x5A), testImage(0x33)
	h, boot, main := bootAndMain(t, Config{Responses: imageResp(a)})
	text := hexText(b)
	enterWaiting(t, h, boot, main)
	sendFrames(t, h, boot, text, 41)
	expectBytes(t, main, promptText+"C"+acks(41))
	want := mixed(a, b, text[:41*xmodem.BlockSize])
	expectImage(t, h, want)
	_ = boot.Close()
	h.waitFor(t, "firmware starting", lineIs(lineStarting))
	h.advance(t, 400*time.Millisecond)
	expectBytes(t, main, pongGreeting)
	sendBytes(t, main, "MCm\r\n")
	expectBytes(t, main, string(hexText(want)))
}

func TestBootQuietSender(t *testing.T) {
	h, boot, main := bootAndMain(t, Config{})
	enterWaiting(t, h, boot, main)
	sendFrames(t, h, boot, hexText(testImage(0x33)), 5)
	expectBytes(t, main, promptText+"C"+acks(5))
	h.advance(t, 60*time.Second)
	expectSilence(t, boot)
	expectSilence(t, main)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.boot != bootReceiving {
		t.Fatalf("boot state = %v, want receiving", h.boot)
	}
}

func TestBootSenderCancels(t *testing.T) {
	a, b := testImage(0x5A), testImage(0x33)
	h, boot, main := bootAndMain(t, Config{Responses: imageResp(a)})
	text := hexText(b)
	enterWaiting(t, h, boot, main)
	sendFrames(t, h, boot, text, 5)
	expectBytes(t, main, promptText+"C"+acks(5))
	sendBytes(t, boot, "\x18\x18")
	h.waitFor(t, "cancelled", bootIs(bootDone))
	h.advance(t, 5*time.Second)
	expectSilence(t, boot)
	expectSilence(t, main)
	expectImage(t, h, mixed(a, b, text[:5*xmodem.BlockSize]))
}

func TestBootFaultHook(t *testing.T) {
	b := testImage(0x33)
	h, boot, main := bootAndMain(t, Config{XmodemFault: func(block, try int) xmodem.Fault {
		if block == 3 && try == 1 {
			return xmodem.FaultNAK
		}
		return xmodem.FaultNone
	}})
	enterWaiting(t, h, boot, main)
	if err := sendImage(t, h, boot, hexText(b)); err != nil {
		t.Fatalf("Send: %v", err)
	}
	expectImage(t, h, b)
	expectBytes(t, main, promptText+"C"+acks(2)+"\x15"+acks(90))
}

func TestBootSecondConnection(t *testing.T) {
	a, b := testImage(0x5A), testImage(0x33)
	h, boot, main := bootAndMain(t, Config{Responses: imageResp(a)})
	text := hexText(b)
	enterWaiting(t, h, boot, main)
	sendFrames(t, h, boot, text, 5)
	expectBytes(t, main, promptText+"C"+acks(5))
	boot2 := dialBoot(t, h)
	h.waitFor(t, "second client", func(s *Server) bool { return len(s.clients) == 3 })
	sendBytes(t, boot2, "x")
	h.waitFor(t, "menu", bootIs(bootMenu))
	h.advance(t, 249*time.Millisecond)
	expectSilence(t, main)
	h.advance(t, time.Millisecond)
	for _, c := range []net.Conn{boot, main, boot2} {
		expectBytes(t, c, menuFirst)
	}
	expectImage(t, h, mixed(a, b, text[:5*xmodem.BlockSize]))
}

func TestBootStopInTransfer(t *testing.T) {
	t.Run("waiting", func(t *testing.T) {
		h, boot, main := bootAndMain(t, Config{})
		enterWaiting(t, h, boot, main)
		h.advance(t, 512*time.Millisecond)
		stopWithin(t, h)
	})
	t.Run("receiving", func(t *testing.T) {
		h, boot, main := bootAndMain(t, Config{})
		enterWaiting(t, h, boot, main)
		sendFrames(t, h, boot, hexText(testImage(0x33)), 2)
		stopWithin(t, h)
	})
}

// BootloaderConns counts the connections the bootloader port accepted,
// also those that sent nothing; the main port does not count.
func TestBootloaderConns(t *testing.T) {
	h := startBoot(t, Config{})
	if n := h.BootloaderConns(); n != 0 {
		t.Fatalf("BootloaderConns = %d before any dial", n)
	}
	dialMain(t, h)
	a := dialBoot(t, h)
	expectBytes(t, a, bannerLine)
	_ = a.Close()
	b := dialBoot(t, h)
	expectBytes(t, b, bannerLine)
	if n := h.BootloaderConns(); n != 2 {
		t.Fatalf("BootloaderConns = %d, want 2", n)
	}
	if n := h.BootloaderForbidden(); n != 0 {
		t.Fatalf("forbidden = %d", n)
	}
}
