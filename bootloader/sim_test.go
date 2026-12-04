package bootloader_test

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

	"github.com/thomasbach-dev/medewi/bootloader"
	"github.com/thomasbach-dev/medewi/fixture"
	"github.com/thomasbach-dev/medewi/sim"
	"github.com/thomasbach-dev/medewi/xmodem"
)

// These tests run the client against the simulator on the real clock.
// They assert outcomes and bytes, never durations.

// waitLimit is how long a test waits for bytes it expects.
const waitLimit = 10 * time.Second

// testImage returns 4096 bytes of a fixed pattern, unlike the simulator's
// erased image (all 0xFF).
func testImage() []byte {
	img := make([]byte, bootloader.ImageSize)
	for i := range img {
		img[i] = byte(i*13 + i>>8 + 1)
	}
	return img
}

// startSim starts a simulator with its bootloader port and a tripwire.
func startSim(t *testing.T, cfg sim.Config) *sim.Server {
	t.Helper()
	cfg.BootloaderAddr = "127.0.0.1:0"
	cfg.TripwireAddr = "127.0.0.1:0"
	cfg.Speed = 50
	cfg.IdleTimeout = time.Minute
	srv := sim.New(cfg)
	if err := srv.Start(); err != nil {
		t.Fatalf("start sim: %v", err)
	}
	t.Cleanup(func() { _ = srv.Stop() })
	return srv
}

// dial connects to addr; the connection is closed at the end of the test.
func dial(t *testing.T, addr net.Addr) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", addr.String())
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// reader collects every byte a connection gets, in its own goroutine.
type reader struct {
	c net.Conn

	mu  sync.Mutex
	buf []byte
}

// listen dials addr and reads it until the end of the test.
func listen(t *testing.T, addr net.Addr) *reader {
	t.Helper()
	r := &reader{c: dial(t, addr)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		p := make([]byte, 4096)
		for {
			n, err := r.c.Read(p)
			r.mu.Lock()
			r.buf = append(r.buf, p[:n]...)
			r.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		_ = r.c.Close()
		<-done
	})
	return r
}

// bytes returns a copy of what r has read so far.
func (r *reader) bytes() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	return bytes.Clone(r.buf)
}

// waitFor waits until ok holds for what r has read, and returns it.
func (r *reader) waitFor(t *testing.T, what string, ok func([]byte) bool) []byte {
	t.Helper()
	deadline := time.Now().Add(waitLimit)
	for {
		b := r.bytes()
		if ok(b) {
			return b
		}
		if time.Now().After(deadline) {
			t.Fatalf("no %s; read %q", what, b)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// restore runs Restore on a new bootloader connection to srv.
func restore(t *testing.T, srv *sim.Server, img []byte, o bootloader.Options) (bootloader.Outcome, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	c := dial(t, srv.BootloaderAddr())
	return bootloader.Restore(ctx, c, img, o)
}

// checkSent checks a whole restore: the outcome, the image the simulator
// holds and that no forbidden byte reached it.
func checkSent(t *testing.T, srv *sim.Server, img []byte, out bootloader.Outcome, err error) {
	t.Helper()
	if out != bootloader.Sent || err != nil {
		t.Fatalf("Restore = %v, %v; want sent, nil", out, err)
	}
	if !bytes.Equal(srv.Image(), img) {
		t.Fatal("the simulator's image is not the one sent")
	}
	if n := srv.BootloaderForbidden(); n != 0 {
		t.Fatalf("BootloaderForbidden = %d, want 0", n)
	}
	if n := srv.TripwireHits(); n != 0 {
		t.Fatalf("TripwireHits = %d, want 0", n)
	}
}

func TestSimRestore(t *testing.T) {
	srv := startSim(t, sim.Config{})
	img := testImage()
	out, err := restore(t, srv, img, bootloader.Options{})
	checkSent(t, srv, img, out, err)
}

func TestSimRestoreFaults(t *testing.T) {
	srv := startSim(t, sim.Config{XmodemFault: func(block, try int) xmodem.Fault {
		switch {
		case block == 5 && try == 1:
			return xmodem.FaultNAK
		case block == 9 && try == 1:
			return xmodem.FaultDrop
		}
		return xmodem.FaultNone
	}})
	img := testImage()
	out, err := restore(t, srv, img, bootloader.Options{
		Sender: xmodem.Sender{AckTimeout: time.Second},
	})
	checkSent(t, srv, img, out, err)
}

// reportCount counts the report lines in b.
func reportCount(b []byte) int { return bytes.Count(b, []byte("{")) }

func TestSimRestoreBusy(t *testing.T) {
	srv := startSim(t, sim.Config{Stream: []fixture.Event{
		{T: 0, Dir: fixture.RX, Data: []byte("{r0*CLD}\r\n")},
		{T: 250, Dir: fixture.RX, Data: []byte("{r1*CLD}\r\n")},
	}})
	main := listen(t, srv.Addr())
	if _, err := main.c.Write([]byte("MCr\r\n")); err != nil {
		t.Fatal(err)
	}
	main.waitFor(t, "first report", func(b []byte) bool { return reportCount(b) > 0 })

	out, err := restore(t, srv, testImage(), bootloader.Options{})
	if out != bootloader.NotStarted || !errors.Is(err, bootloader.ErrBusy) {
		t.Fatalf("Restore = %v, %v; want not started, ErrBusy", out, err)
	}

	before := reportCount(main.bytes())
	b := main.waitFor(t, "reports after Restore", func(b []byte) bool { return reportCount(b) >= before+2 })
	if bytes.Contains(b, []byte("Connected to AVR")) {
		t.Fatalf("port 23 saw the bootloader: %q", b)
	}
	if n := srv.BootloaderForbidden(); n != 0 {
		t.Fatalf("BootloaderForbidden = %d, want 0", n)
	}
}

// frameCount counts the display frames in b.
func frameCount(b []byte) int { return bytes.Count(b, []byte("<102")) }

func TestSimRestoreBusyDisplay(t *testing.T) {
	frame := fmt.Sprintf("<102%-64s>\r\n", "SOAK 1.0b")
	srv := startSim(t, sim.Config{Stream: []fixture.Event{
		{T: 0, Dir: fixture.RX, Data: []byte(frame)},
	}})
	main := listen(t, srv.Addr())
	if _, err := main.c.Write([]byte("MC@\r\n")); err != nil {
		t.Fatal(err)
	}
	main.waitFor(t, "first frame", func(b []byte) bool { return frameCount(b) > 0 })

	out, err := restore(t, srv, testImage(), bootloader.Options{})
	if out != bootloader.NotStarted || !errors.Is(err, bootloader.ErrBusy) {
		t.Fatalf("Restore = %v, %v; want not started, ErrBusy", out, err)
	}

	before := frameCount(main.bytes())
	b := main.waitFor(t, "frames after Restore", func(b []byte) bool { return frameCount(b) >= before+2 })
	if bytes.Contains(b, []byte("Connected to AVR")) {
		t.Fatalf("port 23 saw the bootloader: %q", b)
	}
	if n := srv.BootloaderForbidden(); n != 0 {
		t.Fatalf("BootloaderForbidden = %d, want 0", n)
	}
}

func TestSimRestoreThenFirmware(t *testing.T) {
	srv := startSim(t, sim.Config{})
	main := listen(t, srv.Addr())
	main.waitFor(t, "banner", func(b []byte) bool { return bytes.Contains(b, []byte("$id: leva!")) })

	img := testImage()
	out, err := restore(t, srv, img, bootloader.Options{})
	checkSent(t, srv, img, out, err)

	// The firmware starts only once the client has closed, so its greeting
	// comes after all the bootloader's output: the prompt and the ACKs.
	b := main.waitFor(t, "greeting", func(b []byte) bool { return bytes.Contains(b, []byte("PID #1")) })
	s := string(b)
	prompt := strings.Index(s, "Waiting for XMODEM")
	greeting := strings.Index(s, "PID #1")
	lastAck := strings.LastIndexByte(s, xmodem.ACK)
	if prompt < 0 || greeting < lastAck {
		t.Fatalf("want the prompt, the ACKs, then the greeting; got %q", s)
	}
}

// A restore right after a firmware start reads the firmware's greeting
// before the banner. Its help lines hold "<" and ">" and are not a
// stream. The help lines are made up for the test.
func TestSimRestoreAfterGreeting(t *testing.T) {
	srv := startSim(t, sim.Config{
		BannerInterval: 20 * time.Millisecond,
		Responses: map[string][]string{"MCh": {
			"MCh       this help",
			"MC<spc>   Report on/off",
		}},
	})
	img := testImage()
	// The second connection opens while the bootloader runs, so it gets
	// no connect banner, and the greeting after the first session's close
	// comes before any banner.
	var second net.Conn
	out, err := restore(t, srv, img, bootloader.Options{
		Wire: func(sent bool, p []byte) {
			if !sent && second == nil && bytes.Contains(p, []byte("Connected to AVR")) {
				second = dial(t, srv.BootloaderAddr())
			}
		},
	})
	checkSent(t, srv, img, out, err)
	if second == nil {
		t.Fatal("no second connection")
	}

	img2 := bytes.Clone(img)
	img2[0] ^= 0xFF
	var read []byte
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	out, err = bootloader.Restore(ctx, second, img2, bootloader.Options{
		Wire: func(sent bool, p []byte) {
			if !sent {
				read = append(read, p...)
			}
		},
	})
	checkSent(t, srv, img2, out, err)
	if !bytes.Contains(read, []byte("MC<spc>   Report on/off")) {
		t.Errorf("the second session did not read the greeting: %q", read)
	}
}
