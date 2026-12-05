package restore

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/bootloader"
	"github.com/thomasbach-dev/medewi/fixture"
	"github.com/thomasbach-dev/medewi/sim"
	"github.com/thomasbach-dev/medewi/xmodem"
)

// These tests run Send against the simulator on 127.0.0.1, on the real
// clock. They assert outcomes and bytes, never durations.

// waitLimit is how long a test waits for bytes it expects.
const waitLimit = 10 * time.Second

// startSim starts a simulator with its bootloader port and a tripwire. A
// config without a banner gets firmware 3.2's. The test ends with a check
// that no forbidden byte reached it.
func startSim(t *testing.T, cfg sim.Config) *sim.Server {
	t.Helper()
	cfg.BootloaderAddr = "127.0.0.1:0"
	cfg.TripwireAddr = "127.0.0.1:0"
	cfg.Speed = 50
	cfg.IdleTimeout = time.Minute
	if cfg.Banner == "" {
		cfg.Banner = "$id: leva! (3.2)"
	}
	cfg.BannerInterval = 20 * time.Millisecond
	srv := sim.New(cfg)
	if err := srv.Start(); err != nil {
		t.Fatalf("start sim: %v", err)
	}
	t.Cleanup(func() {
		if n := srv.BootloaderForbidden(); n != 0 {
			t.Errorf("BootloaderForbidden = %d, want 0", n)
		}
		if n := srv.TripwireHits(); n != 0 {
			t.Errorf("TripwireHits = %d, want 0", n)
		}
		_ = srv.Stop()
	})
	return srv
}

// banners records the calls of Options.Banner.
type banners struct {
	mu    sync.Mutex
	calls []string
}

func (b *banners) record(firmware string, blocks int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, firmware+"/"+strconv.Itoa(blocks))
}

func (b *banners) get() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.calls...)
}

func wantBlocks() int {
	return (len(bootloader.Text(image())) + xmodem.BlockSize - 1) / xmodem.BlockSize
}

func TestSendSent(t *testing.T) {
	srv := startSim(t, sim.Config{})
	var b banners
	var wire bool
	res := Send(t.Context(), srv.BootloaderAddr().String(), image(), "3.2", Options{
		Banner: b.record,
		Wire:   func(bool, []byte) { wire = true },
	})
	if res.Outcome != bootloader.Sent || res.Err != nil {
		t.Fatalf("outcome %v, err %v", res.Outcome, res.Err)
	}
	if !bytes.Equal(srv.Image(), image()) {
		t.Error("the simulator's image is not the one sent")
	}
	if res.Blocks <= 0 || res.Blocks != wantBlocks() {
		t.Errorf("Blocks %d, want %d", res.Blocks, wantBlocks())
	}
	if res.Seen != "3.2" {
		t.Errorf("Seen %q, want 3.2", res.Seen)
	}
	if got, want := b.get(), []string{"3.2/" + strconv.Itoa(wantBlocks())}; !equal(got, want) {
		t.Errorf("Banner calls %v, want %v", got, want)
	}
	if !wire {
		t.Error("Wire was not called")
	}
}

func equal(a, b []string) bool { return strings.Join(a, "\n") == strings.Join(b, "\n") }

func reportCount(b []byte) int { return bytes.Count(b, []byte("{")) }

func TestSendBusy(t *testing.T) {
	srv := startSim(t, sim.Config{Stream: []fixture.Event{
		{T: 0, Dir: fixture.RX, Data: []byte("{r0*CLD}\r\n")},
		{T: 250, Dir: fixture.RX, Data: []byte("{r1*CLD}\r\n")},
	}})
	c, err := net.Dial("tcp", srv.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if _, err := c.Write([]byte("MCr\r\n")); err != nil {
		t.Fatal(err)
	}
	var got []byte
	_ = c.SetReadDeadline(time.Now().Add(waitLimit))
	for reportCount(got) == 0 {
		p := make([]byte, 4096)
		n, err := c.Read(p)
		got = append(got, p[:n]...)
		if err != nil {
			t.Fatalf("no report: %v; read %q", err, got)
		}
	}
	before := srv.Image()
	var b banners
	res := Send(t.Context(), srv.BootloaderAddr().String(), image(), "3.2", Options{Banner: b.record})
	if res.Outcome != bootloader.NotStarted || !errors.Is(res.Err, bootloader.ErrBusy) {
		t.Errorf("outcome %v, err %v; want NotStarted, ErrBusy", res.Outcome, res.Err)
	}
	if !bytes.Equal(srv.Image(), before) {
		t.Error("the image changed")
	}
	if n := len(b.get()); n != 0 {
		t.Errorf("Banner called %d times", n)
	}
}

func TestSendOtherFirmware(t *testing.T) {
	srv := startSim(t, sim.Config{Banner: "$id: leva! (3.1)"})
	before := srv.Image()
	var b banners
	res := Send(t.Context(), srv.BootloaderAddr().String(), image(), "3.2", Options{Banner: b.record})
	if res.Outcome != bootloader.NotStarted || !errors.Is(res.Err, bootloader.ErrFirmware) {
		t.Errorf("outcome %v, err %v; want NotStarted, ErrFirmware", res.Outcome, res.Err)
	}
	if res.Seen != "3.1" {
		t.Errorf("Seen %q, want 3.1", res.Seen)
	}
	if n := len(b.get()); n != 0 {
		t.Errorf("Banner called %d times", n)
	}
	if !bytes.Equal(srv.Image(), before) {
		t.Error("the image changed")
	}
}

func TestSendDialFails(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := ln.Addr().String()
	_ = ln.Close()
	res := Send(t.Context(), closed, image(), "3.2", Options{})
	var de *DialError
	if res.Outcome != bootloader.NotStarted || !errors.As(res.Err, &de) {
		t.Errorf("outcome %v, err %v; want NotStarted with a DialError", res.Outcome, res.Err)
	}

	dialErr := errors.New("no route")
	res = Send(t.Context(), "127.0.0.1:1", image(), "3.2", Options{
		Dial: func(context.Context, string) (net.Conn, error) { return nil, dialErr },
	})
	if res.Outcome != bootloader.NotStarted || !errors.Is(res.Err, dialErr) || !errors.As(res.Err, &de) {
		t.Errorf("outcome %v, err %v; want NotStarted, a DialError with the dial's error", res.Outcome, res.Err)
	}
	if res.Err != nil && res.Err.Error() != "no route" {
		t.Errorf("error text %q, want the dial's", res.Err.Error())
	}
}

func TestSendPartial(t *testing.T) {
	srv := startSim(t, sim.Config{XmodemFault: func(block, _ int) xmodem.Fault {
		if block == 5 {
			return xmodem.FaultNAK
		}
		return xmodem.FaultNone
	}})
	res := Send(t.Context(), srv.BootloaderAddr().String(), image(), "3.2", Options{
		Sender: xmodem.Sender{AckTimeout: time.Second, Retries: 2},
	})
	if res.Outcome != bootloader.Partial || res.Err == nil {
		t.Errorf("outcome %v, err %v; want Partial with an error", res.Outcome, res.Err)
	}
}

// A bootloader that shows the banner, takes the CR LF and closes without
// the menu: the controller was reset, nothing was written.
func TestSendResetOnly(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	peerDone := make(chan struct{})
	go func() {
		defer close(peerDone)
		peer, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = peer.Close() }()
		if _, err := peer.Write([]byte("$id: leva! (3.2)\r\n")); err != nil {
			return
		}
		b := make([]byte, 2)
		_, _ = io.ReadFull(peer, b) // the CR LF; then it closes
	}()
	var b banners
	res := Send(t.Context(), ln.Addr().String(), image(), "3.2", Options{Banner: b.record})
	<-peerDone
	if res.Outcome != bootloader.ResetOnly || !errors.Is(res.Err, bootloader.ErrNoMenu) {
		t.Errorf("outcome %v, err %v; want ResetOnly, ErrNoMenu", res.Outcome, res.Err)
	}
	if n := len(b.get()); n != 1 {
		t.Errorf("Banner called %d times, want 1", n)
	}
}

func TestBootloaderAddr(t *testing.T) {
	cases := []struct {
		machine, want string
		refused       bool
	}{
		{"host:23", "host:2323", false},
		{"127.0.0.1:2300", "127.0.0.1:2323", false},
		{"[::1]:23", "[::1]:2323", false},
		{"host:2323", "", true},
		{"host:02323", "", true},
		{"host", "", true},
		{"host:x", "", true},
	}
	for _, c := range cases {
		got, err := BootloaderAddr(c.machine)
		if c.refused {
			if err == nil {
				t.Errorf("BootloaderAddr(%q) = %q, want an error", c.machine, got)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("BootloaderAddr(%q) = %q, %v; want %q", c.machine, got, err, c.want)
		}
	}
}
