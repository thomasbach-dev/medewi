package daemon

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/backup/backuptest"
	"github.com/thomasbach-dev/medewi/brew"
	"github.com/thomasbach-dev/medewi/fixture"
	"github.com/thomasbach-dev/medewi/leva"
	"github.com/thomasbach-dev/medewi/sim"
	"github.com/thomasbach-dev/medewi/store"
	"github.com/thomasbach-dev/medewi/watch"
)

func TestMain(m *testing.M) {
	// Keep test output pristine; tests that assert on logs install their own.
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	os.Exit(m.Run())
}

// testSpec has the real export names at synthetic offsets. The payload
// layout is "{ M MMM " (marker at [2], mode at [4:7]) followed by the fields.
func testSpec() *leva.RecordSpec {
	return &leva.RecordSpec{Values: []leva.ValueSpec{
		{Index: 1, Name: "Temperature PID1", At: 8, Len: 6, Type: leva.Float},
		{Index: 2, Name: "Setpoint PID", At: 15, Len: 6, Type: leva.Float},
		{Index: 3, Name: "Heat PID", At: 22, Len: 5, Type: leva.Int},
		{Index: 4, Name: "Pressure", At: 28, Len: 5, Type: leva.Float},
		{Index: 5, Name: "Pressure SP", At: 34, Len: 5, Type: leva.Float},
		{Index: 30, Name: "Flow rate", At: 40, Len: 5, Type: leva.Int, Factor: 0.0166},
		{Index: 6, Name: "Volume", At: 46, Len: 5, Type: leva.Int},
	}}
}

// specWithout returns testSpec minus the named field.
func specWithout(name string) *leva.RecordSpec {
	s := testSpec()
	var vs []leva.ValueSpec
	for _, v := range s.Values {
		if v.Name != name {
			vs = append(vs, v)
		}
	}
	s.Values = vs
	return s
}

// line renders a report line for testSpec. A negative psp renders as
// "?????"; mode "???" (standby) masks every field, like the real machine.
func line(marker byte, mode string, temp, sp, pressure, psp, flowRaw, volume float64) []byte {
	if mode == "???" {
		return []byte(fmt.Sprintf("{ %c %s %6s %6s %5s %5s %5s %5s %5s", marker, mode,
			"??????", "??????", "?????", "?????", "?????", "?????", "?????"))
	}
	pspStr := "?????"
	if psp >= 0 {
		pspStr = fmt.Sprintf("%5.1f", psp)
	}
	return []byte(fmt.Sprintf("{ %c %s %6.1f %6.1f %5d %5.1f %5s %5.0f %5.0f", marker, mode,
		temp, sp, 0, pressure, pspStr, flowRaw, volume))
}

// stream turns lines into RX events 250 ms apart (25 ms at Speed 10).
func stream(lines ...[]byte) []fixture.Event {
	evs := make([]fixture.Event, len(lines))
	for i, l := range lines {
		evs[i] = fixture.Event{T: int64(i) * 250, Dir: fixture.RX, Data: append(append([]byte(nil), l...), '\r', '\n')}
	}
	return evs
}

// repeat returns n copies of l.
func repeat(n int, l []byte) [][]byte {
	out := make([][]byte, n)
	for i := range out {
		out[i] = l
	}
	return out
}

// idleLines is a settled, ready machine: PID mode, temp on setpoint.
func idleLines(n int) [][]byte { return repeat(n, line('-', "PID", 93, 93, 0, -1, 0, 0)) }

func simConfig(lines [][]byte) sim.Config {
	return sim.Config{
		BannerInterval: 30 * time.Millisecond,
		Banner:         "$id: leva! (3.2)",
		Responses:      map[string][]string{"MC?": {"XML=test"}},
		Speed:          10,
		Stream:         stream(lines...),
		IdleTimeout:    time.Minute,
	}
}

func startSim(t *testing.T, cfg sim.Config) *sim.Server {
	t.Helper()
	s := sim.New(cfg)
	if err := s.Start(); err != nil {
		t.Fatalf("sim start: %v", err)
	}
	t.Cleanup(func() { _ = s.Stop() })
	return s
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "medewi.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func daemonConfig(addr string, st *store.Store) Config {
	return Config{
		Addr:     addr,
		Spec:     testSpec(),
		SpecName: "test",
		Store:    st,
		Brew: brew.Config{
			CoastQuiet: 200 * time.Millisecond,
			CoastMax:   300 * time.Millisecond,
			WaterQuiet: 300 * time.Millisecond,
			MinWaterML: 5,
		},
		Watch:      watch.DefaultConfig(),
		Settle:     100 * time.Millisecond,
		BackoffMin: 10 * time.Millisecond,
		BackoffMax: 50 * time.Millisecond,
	}
}

// runDaemon starts Run, after applying tune to the daemon's own tuning (so
// tests that shrink timings still run in parallel); quickPower comes
// first. The returned stop
// cancels it and fails the test on a hang or an error; it is idempotent and
// also runs in Cleanup, before the sim's and the store's cleanups.
func runDaemon(t *testing.T, cfg Config, tune ...func(*tuning)) (*Daemon, func()) {
	t.Helper()
	d := New(cfg)
	quickPower(&d.tn)
	for _, f := range tune {
		f(&d.tn)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("Run: %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Error("Run did not return after cancel")
			}
		})
	}
	t.Cleanup(stop)
	return d, stop
}

// quickPower sends a power command with a short wait for a first reply
// line: the simulator answers MCa, MCe and MCE with no line, so
// Command's own first-line timeout (2 s) would pass in full on every
// switch. runDaemon sets it; realPower undoes it.
func quickPower(k *tuning) {
	k.sendPower = func(ctx context.Context, conn *leva.Conn, cmd string) error {
		_, err := conn.CommandOpts(ctx, cmd, 20*time.Millisecond, 20*time.Millisecond)
		return err
	}
}

// realPower gives a daemon of runDaemon the production power command
// again.
func realPower(k *tuning) { k.sendPower = defaultTuning().sendPower }

// feedStep is the time between two report lines fed by feedLines:
// stream's 250 ms at the simulator's Speed 10, which the brew windows of
// daemonConfig are made for.
const feedStep = 25 * time.Millisecond

// feedStart is the time of the first line fed by feedLines.
var feedStart = time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)

// fedDaemon returns a daemon for cfg that never runs and has no
// connection: a test feeds it report lines with feedLines. It did what
// Run does before the first session with the last machine read and the
// spec's fields. Its samples take their time from a clock that starts at
// feedStart and steps feedStep with each line, so a brew's coast and quiet
// windows pass without waiting.
func fedDaemon(t *testing.T, cfg Config, tune ...func(*tuning)) *Daemon {
	t.Helper()
	d := New(cfg)
	n := 0 // lines so far; handle runs on the test's goroutine only
	d.tn.sampleTime = func() time.Time {
		at := feedStart.Add(time.Duration(n) * feedStep)
		n++
		return at
	}
	for _, f := range tune {
		f(&d.tn)
	}
	d.loadReadLabels()
	d.checkFields()
	return d
}

// feedLines hands d the report lines, in order, as a session's loop
// does.
func feedLines(d *Daemon, lines [][]byte) {
	for _, l := range lines {
		d.handle(context.Background(), l)
	}
}

// waitFor polls cond until it holds or waitLong passes.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(waitLong)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

const waitLong = 10 * time.Second

func brews(t *testing.T, st *store.Store) []store.Brew {
	t.Helper()
	bs, err := st.Brews(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	return bs
}

func count(cmds []string, want string) int {
	n := 0
	for _, c := range cmds {
		if c == want {
			n++
		}
	}
	return n
}

// waitSimHandled waits until the sim has handled everything medewid sent:
// a client counts until then. Call it after stop (or Release), before the
// test reads what the sim received; medewid's last bytes may still be unread
// when the daemon has returned.
func waitSimHandled(t *testing.T, s *sim.Server) {
	t.Helper()
	waitFor(t, "the sim to handle all medewid sent", func() bool { return s.Clients() == 0 })
}

// assertOnlyAllowed fails if the daemon sent anything but the handshake and
// stream commands, plus the extra commands a test expects.
func assertOnlyAllowed(t *testing.T, s *sim.Server, extra ...string) {
	t.Helper()
	for _, c := range s.Received() {
		switch {
		case c == "MC?", c == "MCr", c == "MC ", slices.Contains(extra, c):
		default:
			t.Errorf("daemon sent %q", c)
		}
	}
}

// The apply fixture: an invented EEPROM layout, an image that fits it and
// the MCu the simulator prints for an image. No real menu label, offset
// or value is in it. backup/write_test.go has a similar layout, but it
// cannot move to backup/backuptest: package backup's own tests import
// backuptest, which then cannot import backup.
//
// The layout: a checksum byte at 0x0F, an XOR over [0x10, 0x20); five
// entries in that region (a mode the MCu prints as a word, not compared;
// a temperature with Sub 1, unset in the image, printed "-°"); a state block of 4 bytes in [0x100, 0x120)
// whose only entry is a counter.
var applyLayout = backup.Layout{
	Firmware: "3.2",
	Entries: []backup.Entry{
		{Offset: 0x10, Type: "u8", Scale: 1, Name: "level", MCuPath: "Alpha/Level", Compare: true, Confidence: "confirmed"},
		{Offset: 0x12, Type: "u16", Scale: 0.1, Name: "gain", MCuPath: "Alpha/Gain", Compare: true, Confidence: "likely"},
		{Offset: 0x14, Type: "u8", Scale: 1, Name: "guessed", MCuPath: "Alpha/Guess", Compare: true, Confidence: "guess"},
		{Offset: 0x16, Type: "u8", Scale: 1, Name: "mode", MCuPath: "Alpha/Mode", Confidence: "confirmed"},
		{Offset: 0x17, Type: "u8", Scale: 1, Sub: 1, Name: "temp", MCuPath: "Alpha/Temp", Compare: true, Confidence: "likely"},
	},
	Checksum: backup.Checksum{Offset: 0x0F, From: 0x10, To: 0x20},
	State: backup.Block{From: 0x100, To: 0x120, Size: 4, Entries: []backup.Entry{
		{Offset: 0, Type: "u16", Scale: 1, Name: "counter", Confidence: "likely"},
	}},
	Ranges: map[string]backup.Range{"Alpha/Level": {Min: 1, Max: 9, Source: "menu, 2026-12-07"}},
}

// applyStateBase is where the fixture's image holds the state block.
const applyStateBase = 0x108

// applyImage returns the fixture's 4096-byte image: Level 3, Gain 12.5,
// Guess 7, Mode 1 ("On"), Temp unset (raw 0), the counter at 298, a few bytes outside every entry, and the
// checksum over the region.
func applyImage() []byte {
	img := make([]byte, 4096)
	img[0x10] = 3
	img[0x12], img[0x13] = 125, 0 // 12.5
	img[0x14] = 7
	img[0x16] = 1                                              // Mode "On"
	img[0x18] = 0x42                                           // in the region, no entry
	copy(img[applyStateBase:], []byte{0x2A, 0x01, 0x05, 0x09}) // counter 0x012A
	for i := 0x800; i < 0x900; i++ {
		img[i] = byte(i)
	}
	var sum byte
	for _, b := range img[0x10:0x20] {
		sum ^= b
	}
	img[0x0F] = sum
	return img
}

// applyLeaf is an MCu leaf cell: the label left, the value right-aligned.
func applyLeaf(label, value string) string {
	return backuptest.Cell(1, label+strings.Repeat(" ", max(2, 15-len(label)-len(value)))+value)
}

// applyModes are the words the MCu prints for Alpha/Mode 0, 1, 2.
var applyModes = []string{"Off", "On", "Auto"}

// applyMCuLines is the MCu the machine prints for img under applyLayout:
// Level as a number, Gain with one decimal and a "%" unit, Guess as a
// number, Mode as a word (applyModes), Temp with a degree sign ("-°"
// when unset), then Cancel. It is the default sim.Config.MCuLines of applySim.
func applyMCuLines(img []byte) []string {
	val := func(off int) string {
		for _, e := range applyLayout.Entries {
			if e.Offset == off {
				_, v, _ := e.Decode(img)
				return e.Format(v)
			}
		}
		panic("no entry")
	}
	temp := val(0x17) + "\xb0" // the MCu's Latin-1 degree sign
	if temp == "\xb0" {
		temp = "-\xb0" // unset
	}
	return []string{
		backuptest.Cell(0, "Alpha..."),
		applyLeaf("Level", val(0x10)),
		applyLeaf("Gain", val(0x12)+"%"),
		applyLeaf("Guess", val(0x14)),
		applyLeaf("Mode", applyModes[img[0x16]%byte(len(applyModes))]),
		applyLeaf("Temp", temp),
		backuptest.Cell(0, "Cancel"),
	}
}

// applyMCmLines is the MCm the machine sends for img.
func applyMCmLines(img []byte) []string {
	return strings.Split(strings.TrimSuffix(string(backup.EncodeMCm(img, false)), "\n"), "\n")
}

// damagedMCu returns an MCuLines hook that answers with a damaged reply
// (Level's line cut short) while *n is above zero, counting it down, and
// with next's reply after that.
func damagedMCu(n *atomic.Int32, next func([]byte) []string) func([]byte) []string {
	return func(img []byte) []string {
		lines := next(img)
		if n.Add(-1) >= 0 {
			lines[1] = lines[1][:8]
		}
		return lines
	}
}

// applyFix is the apply fixture, checked: the image, its MCm and MCu
// dumps, and the layout.
type applyFix struct {
	Layout backup.Layout
	Image  []byte
	MCm    []string // the image as the machine sends it
	MCu    []string // applyMCuLines(Image)
}

// applyFixture returns the fixture after checking that its dumps pass
// backup.Backup.Problems with the layout, as a plan checks a backup.
func applyFixture(t *testing.T) applyFix {
	t.Helper()
	img := applyImage()
	f := applyFix{
		Layout: applyLayout,
		Image:  img,
		MCm:    applyMCmLines(img),
		MCu:    applyMCuLines(img),
	}
	b := backup.Backup{MCu: backup.ParseMCu(f.MCu), MCm: backup.ParseMCm(f.MCm)}
	if ps := b.Problems(f.Layout, true); len(ps) != 0 {
		t.Fatalf("the apply fixture has problems: %+v", ps)
	}
	if base, ok := f.Layout.State.Find(img); !ok || base != applyStateBase {
		t.Fatalf("state block at %#x, %v; want %#x", base, ok, applyStateBase)
	}
	return f
}

// applySim starts a simulator for apply tests. Unset fields of cfg get:
// the stream idleLines (active, ready), the banner of firmware 3.2 every
// 30 ms, Speed 10, a one-minute idle timeout, MC? answering "XML=test",
// MCm answering with the fixture's image (also the sim's stored image),
// MCuLines = applyMCuLines, and the bootloader port on 127.0.0.1 (off
// limits to the daemon until a confirm). A test that sets
// cfg.Responses keeps its entries; MC? and MCm are added where missing.
// It also gets a tripwire. The test ends with a check that no forbidden
// bootloader key arrived and that the tripwire saw nothing.
func applySim(t *testing.T, cfg sim.Config) *sim.Server {
	t.Helper()
	f := applyFixture(t)
	if cfg.Stream == nil {
		cfg.Stream = stream(idleLines(20)...)
	}
	if cfg.Banner == "" {
		cfg.Banner = "$id: leva! (3.2)"
	}
	if cfg.BannerInterval == 0 {
		cfg.BannerInterval = 30 * time.Millisecond
	}
	if cfg.Speed == 0 {
		cfg.Speed = 10
	}
	if cfg.IdleTimeout == 0 {
		cfg.IdleTimeout = time.Minute
	}
	resp := map[string][]string{"MC?": {"XML=test"}, "MCm": f.MCm}
	maps.Copy(resp, cfg.Responses)
	cfg.Responses = resp
	if cfg.MCuLines == nil {
		cfg.MCuLines = applyMCuLines
	}
	if cfg.BootloaderAddr == "" {
		cfg.BootloaderAddr = "127.0.0.1:0"
	}
	if cfg.TripwireAddr == "" {
		cfg.TripwireAddr = "127.0.0.1:0"
	}
	s := startSim(t, cfg)
	t.Cleanup(func() {
		if n := s.BootloaderForbidden(); n != 0 {
			t.Errorf("BootloaderForbidden = %d, want 0", n)
		}
		if n := s.TripwireHits(); n != 0 {
			t.Errorf("TripwireHits = %d, want 0", n)
		}
	})
	return s
}

// testClock is a settable clock for tuning.now.
type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

// Advance moves the clock by d.
func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// applyDaemon runs a daemon on srv with a fresh store, short dump
// timings, tuning.layoutFor giving applyLayout for firmware 3.2 and
// tuning.now on the returned clock (it starts at the real time), then
// tune. It returns once a report line was seen on the connection.
func applyDaemon(t *testing.T, srv *sim.Server, tune ...func(*tuning)) (*Daemon, *testClock) {
	t.Helper()
	d, clk := startApplyDaemon(t, srv, tune...)
	waitFor(t, "a report line", func() bool { st := d.Status(); return st.Reporting && st.SpecOK })
	return d, clk
}

// startApplyDaemon is applyDaemon without the wait, for a sim that never
// lets the daemon see a report (a spec mismatch, no stream).
func startApplyDaemon(t *testing.T, srv *sim.Server, tune ...func(*tuning)) (*Daemon, *testClock) {
	t.Helper()
	e := runApplyDaemon(t, srv, nil, tune...)
	return e.d, e.clk
}

// applyEnv is a daemon of the apply tests with its clock, its store and
// the stop of its Run.
type applyEnv struct {
	d    *Daemon
	clk  *testClock
	st   *store.Store
	stop func()
}

// runApplyDaemon is startApplyDaemon with a change of the Config
// (cfgFn, may be nil), and it returns the store and the stop too. The
// daemon's bootloader address is the sim's bootloader port.
func runApplyDaemon(t *testing.T, srv *sim.Server, cfgFn func(*Config), tune ...func(*tuning)) applyEnv {
	t.Helper()
	clk := &testClock{t: time.Now()}
	base := func(k *tuning) {
		shortDumps(k)
		k.now = clk.Now
		k.layoutFor = func(fw string) (backup.Layout, bool) { return applyLayout, fw == "3.2" }
	}
	st := openStore(t)
	cfg := daemonConfig(srv.Addr().String(), st)
	if a := srv.BootloaderAddr(); a != nil {
		cfg.BootloaderAddr = a.String()
	}
	if cfgFn != nil {
		cfgFn(&cfg) // may give a store of its own
	}
	d, stop := runDaemon(t, cfg, append([]func(*tuning){base}, tune...)...)
	return applyEnv{d: d, clk: clk, st: cfg.Store, stop: stop}
}

// lockedBuffer is an io.Writer safe for concurrent slog use.
type lockedBuffer struct {
	mu sync.Mutex
	sb strings.Builder
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sb.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sb.String()
}
