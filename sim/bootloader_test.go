package sim

import (
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/fixture"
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
	// Ignored keys; the "c" after them shows they were taken.
	sendBytes(t, main, "C")
	sendBytes(t, main, "M")
	sendBytes(t, main, "x")
	sendBytes(t, main, "\r\n")
	sendBytes(t, main, "c")
	h.waitFor(t, "last key", func(s *Server) bool { return s.forbidden >= 6 })
	if n := h.BootloaderForbidden(); n != 6 {
		t.Fatalf("forbidden = %d, want 6", n)
	}
	h.advance(t, time.Second)
	expectBytes(t, main, menuRepeat)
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

func TestBootStopInMenu(t *testing.T) {
	stopWithin := func(t *testing.T, h *fakeSim) {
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
