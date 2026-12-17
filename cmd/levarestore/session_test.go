package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/bootloader"
	"github.com/thomasbach-dev/medewi/fixture"
	"github.com/thomasbach-dev/medewi/leva"
	"github.com/thomasbach-dev/medewi/sim"
	"github.com/thomasbach-dev/medewi/xmodem"
)

// These tests run the whole command against the simulator on 127.0.0.1,
// on the real clock. They assert outcomes and bytes, never durations.

// waitLimit is how long a test waits for bytes it expects.
const waitLimit = 10 * time.Second

// startSim starts a simulator with its bootloader port and a tripwire. A
// config without a banner gets firmware 3.2's.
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
	t.Cleanup(func() { _ = srv.Stop() })
	return srv
}

// TestMain shortens the end of the MCm read-back: the sim sends each reply
// in one piece and never pauses in it, so a short gap ends the reply as
// surely as leva's 2 s for dumps.
func TestMain(m *testing.M) {
	dumpIdleGap = 30 * time.Millisecond
	os.Exit(m.Run())
}

// shortPause makes the read-back's pause between tries short for one test.
func shortPause(t *testing.T) {
	t.Helper()
	old := retryPause
	retryPause = 10 * time.Millisecond
	t.Cleanup(func() { retryPause = old })
}

// simRun is a run of the command against a simulator.
type simRun struct {
	stdout, stderr bytes.Buffer
	dials          atomic.Int32 // dials to port 23
	// dialMachine, if set, replaces leva.Dial (after the count).
	dialMachine func(ctx context.Context, addr string) (*leva.Conn, error)
}

// env returns the command's env with the real session.
func (r *simRun) env() env {
	return env{
		stdout: &r.stdout,
		stderr: &r.stderr,
		getenv: func(string) string { return "" },
		tty: func() (io.ReadWriteCloser, error) {
			return nil, errors.New("no terminal in tests")
		},
		dialMachine: func(ctx context.Context, addr string) (*leva.Conn, error) {
			r.dials.Add(1)
			if r.dialMachine != nil {
				return r.dialMachine(ctx, addr)
			}
			return leva.Dial(ctx, addr)
		},
	}
}

// run runs levarestore --yes on srv with the backup at path.
func (r *simRun) run(ctx context.Context, srv *sim.Server, path string, args ...string) int {
	a := append([]string{"--yes", "--machine", srv.Addr().String(), "--bootloader", srv.BootloaderAddr().String()}, args...)
	return run(ctx, append(a, path), r.env())
}

// backupFile writes image() as a synthetic 3.2 backup and returns its path.
func backupFile(t *testing.T) string {
	t.Helper()
	return mcmFile(t, stem+".mcm.hex", image())
}

// checkClean checks that no forbidden byte reached the simulator.
func checkClean(t *testing.T, srv *sim.Server) {
	t.Helper()
	if n := srv.BootloaderForbidden(); n != 0 {
		t.Errorf("BootloaderForbidden = %d, want 0", n)
	}
	if n := srv.TripwireHits(); n != 0 {
		t.Errorf("TripwireHits = %d, want 0", n)
	}
}

// inOrder checks that s holds each of want, in this order.
func inOrder(t *testing.T, s string, want ...string) {
	t.Helper()
	rest := s
	for _, w := range want {
		i := strings.Index(rest, w)
		if i < 0 {
			t.Fatalf("output lacks %q (in this order):\n%s", w, s)
		}
		rest = rest[i+len(w):]
	}
}

func TestRestoreCommand(t *testing.T) {
	srv := startSim(t, sim.Config{})
	r := &simRun{}
	if code := r.run(t.Context(), srv, backupFile(t)); code != 0 {
		t.Fatalf("exit %d; stdout %s; stderr %s", code, r.stdout.String(), r.stderr.String())
	}
	if !bytes.Equal(srv.Image(), image()) {
		t.Error("the simulator's image is not the file's")
	}
	blocks := (len(bootloader.Text(image())) + xmodem.BlockSize - 1) / xmodem.BlockSize
	inOrder(t, r.stdout.String(),
		"banner seen (firmware 3.2), entering the bootloader\n",
		"will send "+strconv.Itoa(blocks)+" blocks\n",
		"sent\n",
		"firmware is back, reading MCm\n",
		"read-back: identical to the image sent\n")
	if s := r.stderr.String(); s != noMCuNote {
		t.Errorf("stderr %q, want %q", s, noMCuNote)
	}
	checkClean(t, srv)
}

// reader collects every byte a port-23 connection gets.
type reader struct {
	c    net.Conn
	mu   sync.Mutex
	buf  []byte
	done chan struct{}
}

// listen dials srv's port 23 and reads it until the end of the test.
func listen(t *testing.T, srv *sim.Server) *reader {
	t.Helper()
	c, err := net.Dial("tcp", srv.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	r := &reader{c: c, done: make(chan struct{})}
	go func() {
		defer close(r.done)
		p := make([]byte, 4096)
		for {
			n, err := c.Read(p)
			r.mu.Lock()
			r.buf = append(r.buf, p[:n]...)
			r.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		_ = c.Close()
		<-r.done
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

func reportCount(b []byte) int { return bytes.Count(b, []byte("{")) }

func TestRestoreBusy(t *testing.T) {
	srv := startSim(t, sim.Config{Stream: []fixture.Event{
		{T: 0, Dir: fixture.RX, Data: []byte("{r0*CLD}\r\n")},
		{T: 250, Dir: fixture.RX, Data: []byte("{r1*CLD}\r\n")},
	}})
	other := listen(t, srv)
	if _, err := other.c.Write([]byte("MCr\r\n")); err != nil {
		t.Fatal(err)
	}
	other.waitFor(t, "first report", func(b []byte) bool { return reportCount(b) > 0 })
	before := srv.Image()

	r := &simRun{}
	if code := r.run(t.Context(), srv, backupFile(t)); code != 1 {
		t.Fatalf("exit %d, want 1; stderr %s", code, r.stderr.String())
	}
	want := "levarestore: not started: nothing was sent. Another client holds the machine: release medewid (medewictl machine release) and close other apps, then run this again.\n"
	if !strings.Contains(r.stderr.String(), want) {
		t.Errorf("stderr %q, want %q", r.stderr.String(), want)
	}
	n := reportCount(other.bytes())
	b := other.waitFor(t, "reports after the run", func(b []byte) bool { return reportCount(b) >= n+2 })
	if bytes.Contains(b, []byte("Connected to AVR")) {
		t.Errorf("the line was reset: %q", b)
	}
	if !bytes.Equal(srv.Image(), before) {
		t.Error("the image changed")
	}
	if r.dials.Load() != 0 {
		t.Errorf("%d dials to port 23", r.dials.Load())
	}
	checkClean(t, srv)
}

func TestRestoreOtherFirmware(t *testing.T) {
	srv := startSim(t, sim.Config{Banner: "$id: leva! (3.1)"})
	before := srv.Image()
	r := &simRun{}
	if code := r.run(t.Context(), srv, backupFile(t)); code != 1 {
		t.Fatalf("exit %d, want 1; stderr %s", code, r.stderr.String())
	}
	s := r.stderr.String()
	if !strings.Contains(s, "not started: nothing was sent.") || !strings.Contains(s, "3.1") || !strings.Contains(s, "3.2") {
		t.Errorf("stderr %q", s)
	}
	if strings.Contains(r.stdout.String(), "entering the bootloader") {
		t.Errorf("stdout %q", r.stdout.String())
	}
	if !bytes.Equal(srv.Image(), before) || r.dials.Load() != 0 {
		t.Errorf("image changed %v, %d dials to port 23", !bytes.Equal(srv.Image(), before), r.dials.Load())
	}
	checkClean(t, srv)
}

func TestRestoreDialFails(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := ln.Addr().String()
	_ = ln.Close()
	r := &simRun{}
	code := run(t.Context(), []string{"--yes", "--machine", "127.0.0.1:1", "--bootloader", closed, backupFile(t)}, r.env())
	if code != 1 || !strings.Contains(r.stderr.String(), "nothing was sent") {
		t.Errorf("exit %d, stderr %q", code, r.stderr.String())
	}
	if r.dials.Load() != 0 {
		t.Errorf("%d dials to port 23", r.dials.Load())
	}
}

func TestRestorePartial(t *testing.T) {
	old := senderLimits
	senderLimits = xmodem.Sender{AckTimeout: time.Second, Retries: 2}
	t.Cleanup(func() { senderLimits = old })
	srv := startSim(t, sim.Config{XmodemFault: func(block, _ int) xmodem.Fault {
		if block == 5 {
			return xmodem.FaultNAK
		}
		return xmodem.FaultNone
	}})
	r := &simRun{}
	backupFile2 := backupFile(t)
	if code := r.run(t.Context(), srv, backupFile2); code != 1 {
		t.Fatalf("exit %d, want 1; stderr %s", code, r.stderr.String())
	}
	want := "levarestore: partly written: the image may be stored in part. Run the same command again now (it asks for the yes again). Do not reclaim, and do not change settings by hand. See docs/runbooks/eeprom-restore.md, \"The transfer fails\".\n"
	if !strings.Contains(r.stderr.String(), want) {
		t.Errorf("stderr %q, want %q", r.stderr.String(), want)
	}
	rerun := "  levarestore --machine " + srv.Addr().String() + " --bootloader " + srv.BootloaderAddr().String() + " " + backupFile2 + "\n"
	if !strings.HasSuffix(r.stderr.String(), want+rerun) {
		t.Errorf("stderr %q does not end with the message and %q", r.stderr.String(), rerun)
	}
	if strings.Contains(r.stdout.String()+r.stderr.String(), "reading MCm") {
		t.Errorf("a read-back ran: %q", r.stdout.String())
	}
	if r.dials.Load() != 0 {
		t.Errorf("%d dials to port 23", r.dials.Load())
	}
	checkClean(t, srv)
}

func TestReadBackDiffers(t *testing.T) {
	srv := startSim(t, sim.Config{MCmImage: func(img []byte) []byte {
		img[0x0800] ^= 0xFF
		return img
	}})
	r := &simRun{}
	if code := r.run(t.Context(), srv, backupFile(t)); code != 1 {
		t.Fatalf("exit %d, want 1; stderr %s", code, r.stderr.String())
	}
	inOrder(t, r.stderr.String(),
		"levarestore: read-back: differs from the image sent\n",
		"  0x0800  (no known entry)  sent 08, read f7\n",
		moreThanCounters)
	if strings.Contains(r.stdout.String(), "identical") {
		t.Errorf("stdout %q", r.stdout.String())
	}
	checkClean(t, srv)
}

func TestReadBackRetries(t *testing.T) {
	shortPause(t)
	srv := startSim(t, sim.Config{})
	r := &simRun{}
	var fails atomic.Int32
	r.dialMachine = func(ctx context.Context, addr string) (*leva.Conn, error) {
		if fails.Add(1) <= 2 {
			return nil, errors.New("connection refused")
		}
		return leva.Dial(ctx, addr)
	}
	if code := r.run(t.Context(), srv, backupFile(t)); code != 0 {
		t.Fatalf("exit %d; stderr %s", code, r.stderr.String())
	}
	if n := r.dials.Load(); n != 3 {
		t.Errorf("%d dials, want 3", n)
	}
	if c := strings.Count(r.stdout.String(), "firmware is back, reading MCm\n"); c != 1 {
		t.Errorf("progress line %d times: %q", c, r.stdout.String())
	}
	if !strings.Contains(r.stdout.String(), "read-back: identical to the image sent\n") {
		t.Errorf("stdout %q", r.stdout.String())
	}
}

// The verdicts of a read-back that differs.
const (
	onlyCounters = "levarestore: Only counters differ. The settings are as sent; the machine counted between the restore and the read-back.\n" +
		"levarestore: Exit code 1 because the read-back is not identical.\n"
	moreThanCounters = "levarestore: More than counters differ: run the same command again (it asks for the yes again). " +
		"If it differs again: docs/runbooks/eeprom-restore.md, \"By hand (fallback)\".\n"
)

// stateImage is image() with firmware 3.2's state block at base: the
// rest of the block's region is zero, and the block's bytes are 1, 2, ...
func stateImage(base int) []byte {
	img := image()
	clear(img[0x0003:0x0083])
	for i := range 0x1E {
		img[base+i] = byte(i + 1)
	}
	return img
}

func TestCompare(t *testing.T) {
	sent := stateImage(0x0021)
	head := "levarestore: read-back: differs from the image sent\n"
	cases := []struct {
		name, firmware string
		sent           []byte
		change         func(img []byte)
		want           string
	}{
		{
			"counters only", "3.2", sent,
			func(img []byte) { img[0x0033]++; img[0x0037]++ },
			head +
				"  0x0033  flow-meter ticks, resettable? (likely); a counter in the state block  sent 5139, read 5140\n" +
				"  0x0037  shot counter? (guess); a counter in the state block  sent 23, read 24\n" +
				onlyCounters,
		},
		{
			"a settings byte", "3.2", sent,
			func(img []byte) { img[0x0173]-- },
			head + "  0x0173  PID 1 Kc (%/°) (confirmed)  sent " + kc(sent, 0) + ", read " + kc(sent, -1) + "\n" +
				moreThanCounters,
		},
		{
			"a mix", "3.2", sent,
			func(img []byte) { img[0x0023]++; img[0x0037]++; img[0x0039]++; img[0x0800] ^= 0xFF },
			head +
				"  0x0023  PID 1 setpoint (°) (likely); a setpoint in the state block  sent 102.7, read 102.8\n" +
				"  0x0037  shot counter? (guess); a counter in the state block  sent 23, read 24\n" +
				"  0x0039  (no known entry) in the state block  sent 19, read 1a\n" +
				"  0x0800  (no known entry)  sent 08, read f7\n" +
				moreThanCounters,
		},
		{
			"no layout", "3.1", sent,
			func(img []byte) { img[0x0037]++ },
			head + "  0x0037  (no known entry)  sent 17, read 18\n" + moreThanCounters,
		},
		{
			"the state block moved", "3.2", sent,
			func(img []byte) { copy(img, stateImage(0x003F)) },
			head + "  0x003F  (the state block moved)  sent 0x0021, read 0x003F\n" + moreThanCounters,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			got := bytes.Clone(c.sent)
			c.change(got)
			code := compare(env{stdout: &stdout, stderr: &stderr}, job{img: c.sent, firmware: c.firmware}, got)
			if code != 1 {
				t.Errorf("exit %d, want 1", code)
			}
			if s := stderr.String(); s != c.want {
				t.Errorf("stderr\n%s\nwant\n%s", s, c.want)
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout %q", stdout.String())
			}
		})
	}
}

// kc is PID 1 Kc of img as the layout prints it, with d added to its
// low byte.
func kc(img []byte, d int) string {
	v := int(img[0x0173]+byte(d)) | int(img[0x0174])<<8
	return strconv.FormatFloat(float64(v)/10, 'f', 1, 64)
}

// noMCuNote is the line for a backup without its MCu file.
const noMCuNote = "levarestore: no MCu file next to it: the settings were not cross-checked\n"

const notVerified = ". If the machine is back (display on, banner on port 23): medewictl machine reclaim, then medewictl settings backup and levabak diff against the image. " +
	"If it is not back: docs/runbooks/eeprom-restore.md, \"The controller does not come back after closing\".\n"

func TestReadBackTimeout(t *testing.T) {
	old := retryPause
	retryPause = 0 // the tries follow each other until the limit
	t.Cleanup(func() { retryPause = old })
	srv := startSim(t, sim.Config{})
	r := &simRun{}
	r.dialMachine = func(context.Context, string) (*leva.Conn, error) {
		return nil, errors.New("connection refused")
	}
	if code := r.run(t.Context(), srv, backupFile(t), "--timeout", "20ms"); code != 1 {
		t.Fatalf("exit %d, want 1; stderr %s", code, r.stderr.String())
	}
	s := r.stderr.String()
	if !strings.Contains(s, "levarestore: sent, but not verified: ") || !strings.HasSuffix(s, notVerified) ||
		!strings.Contains(s, "connection refused") {
		t.Errorf("stderr %q", s)
	}
	if r.dials.Load() < 1 {
		t.Errorf("%d dials, want at least 1", r.dials.Load())
	}
	if !bytes.Equal(srv.Image(), image()) {
		t.Error("the image was not written")
	}
}

func TestInterruptDuringReadBack(t *testing.T) {
	srv := startSim(t, sim.Config{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := &simRun{}
	r.dialMachine = func(dctx context.Context, _ string) (*leva.Conn, error) {
		cancel() // Ctrl-C while the read-back waits for its dial
		<-dctx.Done()
		return nil, dctx.Err()
	}
	if code := r.run(ctx, srv, backupFile(t)); code != 1 {
		t.Fatalf("exit %d, want 1; stderr %s", code, r.stderr.String())
	}
	want := "levarestore: sent, but not verified: interrupted" + notVerified
	if !strings.HasSuffix(r.stderr.String(), want) {
		t.Errorf("stderr %q, want %q", r.stderr.String(), want)
	}
	if r.dials.Load() != 1 {
		t.Errorf("%d dials, want 1", r.dials.Load())
	}
}

func TestWireLog(t *testing.T) {
	srv := startSim(t, sim.Config{})
	p := filepath.Join(t.TempDir(), "wire.log")
	r := &simRun{}
	if code := r.run(t.Context(), srv, backupFile(t), "--wire-log", p); code != 0 {
		t.Fatalf("exit %d; stderr %s", code, r.stderr.String())
	}
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("mode %o", st.Mode().Perm())
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var firstSent string
	menu := false
	n := map[string]int{}
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) != 3 {
			t.Fatalf("line %q", sc.Text())
		}
		if _, err := time.Parse(time.RFC3339Nano, fields[0]); err != nil {
			t.Errorf("time %q: %v", fields[0], err)
		}
		n[fields[1]]++
		data, err := hex.DecodeString(fields[2])
		if err != nil {
			t.Errorf("data %q: %v", fields[2], err)
		}
		if fields[1] == ">" && firstSent == "" {
			firstSent = fields[2]
		}
		if fields[1] == "<" && bytes.Contains(data, []byte("(e)eprom")) {
			menu = true
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if n[">"] == 0 || n["<"] == 0 || len(n) != 2 {
		t.Errorf("directions %v", n)
	}
	if firstSent != "0d0a" {
		t.Errorf("first sent chunk %q, want 0d0a", firstSent)
	}
	if !menu {
		t.Error("no read chunk holds the bootloader's menu")
	}
}

// failWriter fails every write.
type failWriter struct{ n int }

func (w *failWriter) Write([]byte) (int, error) { w.n++; return 0, errors.New("disk full") }

func TestWireLogWriteError(t *testing.T) {
	srv := startSim(t, sim.Config{})
	r := &simRun{}
	w := &failWriter{}
	j := job{
		img: image(), firmware: "3.2", timeout: waitLimit, wire: w,
		machine: srv.Addr().String(), bootloader: srv.BootloaderAddr().String(),
	}
	if code := restoreSession(t.Context(), r.env(), j); code != 0 {
		t.Fatalf("exit %d; stderr %s", code, r.stderr.String())
	}
	if w.n != 1 {
		t.Errorf("%d writes after the first error, want none", w.n-1)
	}
	if c := strings.Count(r.stderr.String(), "disk full"); c != 1 {
		t.Errorf("stderr %q", r.stderr.String())
	}
}

// cancelWriter cancels when what is written to it holds the line at.
type cancelWriter struct {
	bytes.Buffer
	at     string
	cancel context.CancelFunc
}

func (w *cancelWriter) Write(p []byte) (int, error) {
	n, err := w.Buffer.Write(p)
	if strings.Contains(w.String(), w.at) {
		w.cancel()
	}
	return n, err
}

// An interrupt right after the image was sent: no read-back.
func TestInterruptAfterSent(t *testing.T) {
	srv := startSim(t, sim.Config{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := &simRun{}
	e := r.env()
	out := &cancelWriter{at: "sent\n", cancel: cancel}
	e.stdout = out
	a := []string{"--yes", "--machine", srv.Addr().String(), "--bootloader", srv.BootloaderAddr().String(), backupFile(t)}
	if code := run(ctx, a, e); code != 1 {
		t.Fatalf("exit %d, want 1; stderr %s", code, r.stderr.String())
	}
	want := noMCuNote + "levarestore: sent, but not verified: interrupted" + notVerified
	if s := r.stderr.String(); s != want {
		t.Errorf("stderr\n%q\nwant\n%q", s, want)
	}
	if n := r.dials.Load(); n != 0 {
		t.Errorf("%d dials to port 23, want 0", n)
	}
	if strings.Contains(out.String(), "reading MCm") {
		t.Errorf("a read-back ran: %q", out.String())
	}
	if !bytes.Equal(srv.Image(), image()) {
		t.Error("the image was not written")
	}
}

// A bootloader that shows the banner, takes the CR LF and closes without
// the menu: the controller was reset, nothing was written.
func TestRestoreResetOnly(t *testing.T) {
	r := &simRun{}
	e := r.env()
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
	bf := backupFile(t)
	a := []string{"--yes", "--machine", "127.0.0.1:2300", "--bootloader", ln.Addr().String(), bf}
	code := run(t.Context(), a, e)
	<-peerDone
	if code != 1 {
		t.Fatalf("exit %d, want 1; stderr %s", code, r.stderr.String())
	}
	want := noMCuNote +
		"levarestore: bootloader: the menu did not come: EOF\n" +
		"levarestore: reset only: the controller was reset, nothing was written. You can run this again (it asks for the yes again).\n" +
		"  levarestore --machine 127.0.0.1:2300 --bootloader " + ln.Addr().String() + " " + bf + "\n"
	if s := r.stderr.String(); s != want {
		t.Errorf("stderr\n%q\nwant\n%q", s, want)
	}
	if n := r.dials.Load(); n != 0 {
		t.Errorf("%d dials to port 23, want 0", n)
	}
	if strings.Contains(r.stdout.String(), "reading MCm") {
		t.Errorf("a read-back ran: %q", r.stdout.String())
	}
}

// The rerun line quotes what a shell would split or expand and leaves
// plain arguments alone.
func TestRerunLine(t *testing.T) {
	var b bytes.Buffer
	rerunLine(&b, job{args: []string{"--machine", "127.0.0.1:2300", "my backups/x it's.mcm.hex", "", "a$b", "=x"}})
	want := "  levarestore --machine 127.0.0.1:2300 'my backups/x it'\\''s.mcm.hex' '' 'a$b' '=x'\n"
	if b.String() != want {
		t.Errorf("got %q, want %q", b.String(), want)
	}
}

// The wire log file exists after the run and the tool refuses an
// existing one: the rerun line names a fresh file.
func TestRerunLineWireLog(t *testing.T) {
	d := t.TempDir()
	note := "  (a new --wire-log name: the first file holds this run's log)\n"
	cases := []struct {
		name  string
		exist []string
		args  func(w string) []string
		want  func(w string) string
	}{
		{
			"space form",
			[]string{"w.log"},
			func(w string) []string { return []string{"--wire-log", w, "b.hex"} },
			func(w string) string { return "  levarestore --wire-log " + w + "-2 b.hex\n" + note },
		},
		{
			"next free",
			[]string{"w.log", "w.log-2"},
			func(w string) []string { return []string{"--wire-log", w, "b.hex"} },
			func(w string) string { return "  levarestore --wire-log " + w + "-3 b.hex\n" + note },
		},
		{
			"equals form",
			[]string{"w.log"},
			func(w string) []string { return []string{"--wire-log=" + w, "b.hex"} },
			func(w string) string { return "  levarestore --wire-log=" + w + "-2 b.hex\n" + note },
		},
		{
			"counts up from a suffix",
			[]string{"w.log-2"},
			func(w string) []string { return []string{"--wire-log", w + "-2", "b.hex"} },
			func(w string) string { return "  levarestore --wire-log " + w + "-3 b.hex\n" + note },
		},
		{
			"no wire log", nil,
			func(string) []string { return []string{"b.hex"} },
			func(string) string { return "  levarestore b.hex\n" },
		},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sub := filepath.Join(d, strconv.Itoa(i))
			if err := os.Mkdir(sub, 0o700); err != nil {
				t.Fatal(err)
			}
			for _, f := range c.exist {
				if err := os.WriteFile(filepath.Join(sub, f), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			w := filepath.Join(sub, "w.log")
			var b bytes.Buffer
			rerunLine(&b, job{args: c.args(w)})
			if b.String() != c.want(w) {
				t.Errorf("got %q, want %q", b.String(), c.want(w))
			}
		})
	}
}
