package main

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/backup/backuptest"
	"github.com/thomasbach-dev/medewi/fixture"
	"github.com/thomasbach-dev/medewi/leva"
	"github.com/thomasbach-dev/medewi/sim"
)

// testIdleGap ends a reply in the tests against the sim and the fake
// machines here. They send each reply in one piece and never pause in it,
// so a short gap ends Command as surely as leva's 300 ms (and the 2 s for
// dumps). The tests of the pauses themselves run on a fake clock
// (dump_test.go), with the real durations.
const testIdleGap = 30 * time.Millisecond

func TestMain(m *testing.M) {
	dumpIdleGap = testIdleGap
	mcqIdleGap = testIdleGap
	helpIdleGap = 150 * time.Millisecond // above lateMachine's line gap
	dialOpts = []leva.Option{leva.WithIdleGap(testIdleGap)}
	os.Exit(m.Run())
}

// hangupMachine is a fake machine that sends idle banners, answers the
// commands in replies and hangs up as soon as it receives the line last.
func hangupMachine(t *testing.T, replies map[string]string, last string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	t.Cleanup(func() { close(done); _ = ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		lines := make(chan string)
		go func() {
			defer close(lines)
			sc := bufio.NewScanner(c)
			for sc.Scan() {
				select {
				case lines <- strings.TrimRight(sc.Text(), "\r"):
				case <-done:
					return
				}
			}
		}()
		tick := time.NewTicker(30 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				_, _ = c.Write([]byte("$id: leva! 3.2\r\n"))
			case l, ok := <-lines:
				if !ok || l == last {
					return
				}
				tick.Stop() // no banners once commands flow
				if r, ok := replies[l]; ok {
					_, _ = c.Write([]byte(r + "\r\n"))
				}
			}
		}
	}()
	return ln.Addr().String()
}

func synthLine(temp string) []byte {
	line := []byte(strings.Repeat(" ", 54))
	line[0] = '{'
	line[2] = '-'
	copy(line[4:], "1:%")
	copy(line[7:], temp)
	copy(line[18:], " 42")
	copy(line[36:], " 9.10")
	copy(line[50:], "Out ")
	return append(line, '\r', '\n')
}

func startSim(t *testing.T, cfg sim.Config) *sim.Server {
	t.Helper()
	for i, temp := range []string{" 93.50", " 93.60", " 93.70", " 93.80"} {
		cfg.Stream = append(cfg.Stream, fixture.Event{T: int64(i * 10), Dir: fixture.RX, Data: synthLine(temp)})
	}
	cfg.Banner = "$id: leva! 3.2"
	if cfg.BannerInterval == 0 {
		cfg.BannerInterval = 30 * time.Millisecond
	}
	if cfg.Responses == nil {
		cfg.Responses = map[string][]string{
			"MCh": {"MCh help", "MCu setup dump", "MCr reports"},
			"MC?": {"XML=synthetic"},
			"MCu": backuptest.ValidMCu(), "MCm": backuptest.ValidMCm(), "MCb": {"b"}, "MCf": {"f"},
		}
	}
	s := sim.New(cfg)
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Stop() })
	return s
}

func startSimResponses(t *testing.T, r map[string][]string) *sim.Server {
	t.Helper()
	return startSim(t, sim.Config{Responses: r})
}

func TestConformAgainstSim(t *testing.T) {
	s := startSim(t, sim.Config{})
	t.Setenv("MEDEWI_XML_PATH", "../../testdata/spec/synthetic.xml")
	var out, errb bytes.Buffer
	code := run([]string{"conform", "--addr", s.Addr().String(), "--yes", "--max", "stream"}, strings.NewReader(""), &out, &errb)
	if code != 0 {
		t.Fatalf("exit %d\nstdout:%s\nstderr:%s", code, out.String(), errb.String())
	}
	if !regexp.MustCompile(`(?m)^reports-decode\s+stream\s+ok$`).MatchString(out.String()) {
		t.Errorf("reports-decode not ok/stream: %s", out.String())
	}
}

func TestConformRefuses2323(t *testing.T) {
	s := sim.New(sim.Config{TripwireAddr: "127.0.0.1:2323"})
	if err := s.Start(); err != nil {
		t.Skipf("cannot bind 127.0.0.1:2323 (another levasim running?): %v", err)
	}
	t.Cleanup(func() { _ = s.Stop() })
	if s.TripwireAddr() == nil {
		t.Skip("tripwire not bound")
	}
	var out, errb bytes.Buffer
	code := run([]string{"conform", "--addr", "127.0.0.1:2323", "--yes"}, strings.NewReader(""), &out, &errb)
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	if !strings.Contains(errb.String(), "2323") {
		t.Errorf("stderr lacks 2323: %q", errb.String())
	}
	time.Sleep(100 * time.Millisecond)
	if h := s.TripwireHits(); h != 0 {
		t.Errorf("tripwire hits = %d, want 0", h)
	}
}

func TestCaptureRefuses2323(t *testing.T) {
	var out, errb bytes.Buffer
	code := run([]string{"capture", "--commands", "--addr", "127.0.0.1:2323", "--out", t.TempDir()}, strings.NewReader(""), &out, &errb)
	if code != 1 || !strings.Contains(errb.String(), "2323") {
		t.Errorf("exit %d stderr %q", code, errb.String())
	}
}

func TestCaptureWritesLogAndManifest(t *testing.T) {
	old := cmdWait
	cmdWait = 10 * time.Millisecond
	t.Cleanup(func() { cmdWait = old })
	s := startSim(t, sim.Config{})
	xml := "../../testdata/spec/synthetic.xml"
	t.Setenv("MEDEWI_XML_PATH", xml)
	dir := t.TempDir()
	var out, errb bytes.Buffer
	code := run([]string{"capture", "--commands", "--addr", s.Addr().String(), "--out", dir}, strings.NewReader(""), &out, &errb)
	if code != 0 {
		t.Fatalf("exit %d stderr %s", code, errb.String())
	}
	f, err := os.Open(filepath.Join(dir, "log.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	evs, err := fixture.ReadLog(f)
	if err != nil {
		t.Fatal(err)
	}
	var tx strings.Builder
	var rx int
	for _, e := range evs {
		if e.Dir == fixture.TX {
			tx.Write(e.Data)
		} else {
			rx++
		}
	}
	want := []string{"MCh", "MC?", "MCu", "MCm", "MCb", "MCf"}
	if got := strings.Split(strings.TrimSuffix(tx.String(), "\r\n"), "\r\n"); !slices.Equal(got, want) {
		t.Errorf("TX commands = %q, want exactly %q", got, want)
	}
	if rx == 0 {
		t.Error("no rx events")
	}
	m, err := fixture.LoadManifest(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if m.Scenario != "commands" || m.FirmwareVersion == "" || m.XMLName != "synthetic" ||
		len(m.XMLSHA256) != 64 || m.MachineAddr != s.Addr().String() || m.Recorded.IsZero() {
		t.Errorf("manifest: %+v", m)
	}
}

func TestCaptureStreamStopsOnEnter(t *testing.T) {
	old := cmdWait
	cmdWait = 50 * time.Millisecond
	t.Cleanup(func() { cmdWait = old })
	s := startSim(t, sim.Config{})
	dir := t.TempDir()
	var out, errb bytes.Buffer
	code := run([]string{"capture", "--addr", s.Addr().String(), "--out", dir, "--notes", "pulled a shot"}, strings.NewReader("\n"), &out, &errb)
	if code != 0 {
		t.Fatalf("exit %d stderr %s", code, errb.String())
	}
	m, err := fixture.LoadManifest(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if m.Scenario != "stream" || !strings.HasPrefix(m.Notes, "pulled a shot") {
		t.Errorf("manifest scenario %q notes %q; want stream, notes first", m.Scenario, m.Notes)
	}
	// No LCD sampling unless asked for: no MC@ below.
	f, err := os.Open(filepath.Join(dir, "log.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	evs, err := fixture.ReadLog(f)
	if err != nil {
		t.Fatal(err)
	}
	var tx strings.Builder
	rx := 0
	for _, e := range evs {
		if e.Dir == fixture.TX {
			tx.Write(e.Data)
		} else {
			rx++
		}
	}
	if got := tx.String(); got != "MC?\r\nMCr\r\nMC \r\n" {
		t.Errorf("TX = %q, want MC?, MCr, \"MC \"", got)
	}
	if rx == 0 {
		t.Error("no rx events")
	}
}

// --for stops the recording by itself: stdin may be closed from the start
// (a script, an agent), and EOF must not end the capture early.
func TestCaptureStreamForStopsAfterSpan(t *testing.T) {
	old := cmdWait
	cmdWait = 50 * time.Millisecond
	t.Cleanup(func() { cmdWait = old })
	s := startSim(t, sim.Config{})
	dir := t.TempDir()
	var out, errb bytes.Buffer
	begin := time.Now()
	code := run([]string{"capture", "--addr", s.Addr().String(), "--out", dir, "--for", "1500ms"}, strings.NewReader(""), &out, &errb)
	if code != 0 {
		t.Fatalf("exit %d stderr %s", code, errb.String())
	}
	if d := time.Since(begin); d < 1500*time.Millisecond {
		t.Errorf("capture ended after %v, before --for 1500ms", d)
	}
	// Spans are printed in the systemd form, as they are given.
	if !strings.Contains(out.String(), "for 1s 500ms:") {
		t.Errorf("stdout %q does not name the span", out.String())
	}
	m, err := fixture.LoadManifest(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m.Notes, "stopped after 1s 500ms (--for)") {
		t.Errorf("manifest notes %q; want the --for stop", m.Notes)
	}
}

// Without --for, EOF on stdin stops the capture, as an empty line does.
func TestCaptureStreamStopsOnEOF(t *testing.T) {
	old := cmdWait
	cmdWait = 50 * time.Millisecond
	t.Cleanup(func() { cmdWait = old })
	s := startSim(t, sim.Config{})
	dir := t.TempDir()
	var out, errb bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- run([]string{"capture", "--addr", s.Addr().String(), "--out", dir}, strings.NewReader(""), &out, &errb)
	}()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit %d stderr %s", code, errb.String())
		}
	case <-time.After(30 * time.Second):
		t.Fatal("capture still recording after EOF on stdin")
	}
	m, err := fixture.LoadManifest(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(m.Notes, "stopped after") {
		t.Errorf("manifest notes %q; an EOF stop is no --for stop", m.Notes)
	}
}

// With --for an empty line still stops at once.
func TestCaptureStreamForEnterStopsEarly(t *testing.T) {
	old := cmdWait
	cmdWait = 50 * time.Millisecond
	t.Cleanup(func() { cmdWait = old })
	s := startSim(t, sim.Config{})
	dir := t.TempDir()
	var out, errb bytes.Buffer
	begin := time.Now()
	code := run([]string{"capture", "--addr", s.Addr().String(), "--out", dir, "--for", "1h"}, strings.NewReader("\n"), &out, &errb)
	if code != 0 {
		t.Fatalf("exit %d stderr %s", code, errb.String())
	}
	if d := time.Since(begin); d > 30*time.Second {
		t.Errorf("capture ran %v; the empty line should stop it", d)
	}
	m, err := fixture.LoadManifest(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(m.Notes, "stopped after") {
		t.Errorf("manifest notes %q; an Enter stop is no --for stop", m.Notes)
	}
}

func TestUsage(t *testing.T) {
	var out, errb bytes.Buffer
	if run(nil, strings.NewReader(""), &out, &errb) != 2 {
		t.Error("want exit 2")
	}
	if run([]string{"capture", "--scenario", "stream", "--out", t.TempDir()}, strings.NewReader(""), &out, &errb) != 2 {
		t.Error("the removed --scenario flag: want exit 2")
	}
}

func TestCaptureUsageErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"no --out":              {[]string{"capture", "--addr", "127.0.0.1:1"}, "--out"},
		"commands with display": {[]string{"capture", "--commands", "--display-every", "10s", "--addr", "127.0.0.1:1", "--out", "x"}, "--commands"},
		"display-for too long":  {[]string{"capture", "--display-every", "1s", "--display-for", "1s", "--addr", "127.0.0.1:1", "--out", "x"}, "--display-for"},
		"commands with for":     {[]string{"capture", "--commands", "--for", "10s", "--addr", "127.0.0.1:1", "--out", "x"}, "--for"},
		"for not a span":        {[]string{"capture", "--for", "ten", "--addr", "127.0.0.1:1", "--out", "x"}, "--for"},
		"for negative":          {[]string{"capture", "--for", "-1s", "--addr", "127.0.0.1:1", "--out", "x"}, "--for"}, // ParseSpan refuses it
	} {
		t.Run(name, func(t *testing.T) {
			var out, errb bytes.Buffer
			if code := run(tc.args, strings.NewReader(""), &out, &errb); code != 2 || !strings.Contains(errb.String(), tc.want) {
				t.Errorf("exit %d stderr %q; want 2 mentioning %s", code, errb.String(), tc.want)
			}
		})
	}
}

func TestCaptureRefusesOverwriteAndForce(t *testing.T) {
	old := cmdWait
	cmdWait = 10 * time.Millisecond
	t.Cleanup(func() { cmdWait = old })
	s := startSim(t, sim.Config{})
	dir := t.TempDir()
	// A complete capture is there already.
	for _, n := range []string{"log.jsonl", "manifest.json"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("OLD"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"capture", "--commands", "--addr", s.Addr().String(), "--out", dir}
	var out, errb bytes.Buffer
	if code := run(args, strings.NewReader(""), &out, &errb); code != 1 || !strings.Contains(errb.String(), "--force") {
		t.Errorf("run without --force: exit %d stderr %q", code, errb.String())
	}
	for _, n := range []string{"log.jsonl", "manifest.json"} {
		if b, _ := os.ReadFile(filepath.Join(dir, n)); string(b) != "OLD" {
			t.Errorf("%s was overwritten without --force: %q", n, b)
		}
	}
	if got := s.Received(); len(got) != 0 {
		t.Errorf("sim received %q: a refused capture must send nothing", got)
	}
	if code := run(append(args, "--force"), strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("--force run exit %d: %s", code, errb.String())
	}
	if m, err := fixture.LoadManifest(filepath.Join(dir, "manifest.json")); err != nil || m.Scenario != "commands" {
		t.Errorf("manifest after --force: %+v, err %v; want the new capture", m, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "log.jsonl")); string(b) == "OLD" {
		t.Error("log.jsonl was not replaced with --force")
	}
}

func TestFailedCaptureWritesPartialAndKeepsGood(t *testing.T) {
	old := cmdWait
	cmdWait = 10 * time.Millisecond
	t.Cleanup(func() { cmdWait = old })
	oldT := cmdTimeout
	cmdTimeout = 300 * time.Millisecond
	t.Cleanup(func() { cmdTimeout = oldT })
	s := startSim(t, sim.Config{})
	dir := t.TempDir()
	good := dir
	if err := os.MkdirAll(good, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"log.jsonl", "manifest.json"} {
		if err := os.WriteFile(filepath.Join(good, n), []byte("GOOD"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The connection dies mid-scenario: the machine answers MCh and hangs
	// up when MC? arrives.
	addr := hangupMachine(t, map[string]string{"MCh": "h"}, "MC?")
	var out, errb bytes.Buffer
	code := run([]string{"capture", "--commands", "--addr", addr, "--out", dir, "--force"}, strings.NewReader(""), &out, &errb)
	if code != 1 {
		t.Fatalf("exit %d, want 1; stderr %s", code, errb.String())
	}
	b, _ := os.ReadFile(filepath.Join(good, "log.jsonl"))
	if string(b) != "GOOD" {
		t.Errorf("good log was modified: %q", b)
	}
	m, err := fixture.LoadManifest(filepath.Join(good, "manifest.partial.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m.Notes, "capture failed") {
		t.Errorf("notes = %q", m.Notes)
	}
	if _, err := os.Stat(filepath.Join(good, "log.partial.jsonl")); err != nil {
		t.Error(err)
	}
	_ = s
}

func TestCaptureMissingXMLWarns(t *testing.T) {
	old := cmdWait
	cmdWait = 10 * time.Millisecond
	t.Cleanup(func() { cmdWait = old })
	s := startSimResponses(t, map[string][]string{"MCh": {"h"}, "MC?": {"nothing"}, "MCu": backuptest.ValidMCu(), "MCm": backuptest.ValidMCm(), "MCb": {"b"}, "MCf": {"f"}})
	dir := t.TempDir()
	var out, errb bytes.Buffer
	if code := run([]string{"capture", "--commands", "--addr", s.Addr().String(), "--out", dir}, strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	if !strings.Contains(errb.String(), "no XML=") {
		t.Errorf("stderr %q", errb.String())
	}
	m, err := fixture.LoadManifest(filepath.Join(dir, "manifest.json"))
	if err != nil || !strings.Contains(m.Notes, "MC? returned no XML= line") {
		t.Errorf("manifest %+v err %v", m, err)
	}
}

func TestWriteOutputFailureLeavesGoodFilesUntouched(t *testing.T) {
	old := cmdWait
	cmdWait = 10 * time.Millisecond
	t.Cleanup(func() { cmdWait = old })
	s := startSim(t, sim.Config{})
	dir := t.TempDir()
	scen := dir
	// A directory squatting on the manifest temp name makes the manifest write
	// fail after the log temp file was written.
	if err := os.MkdirAll(filepath.Join(scen, ".manifest.json.tmp"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"log.jsonl", "manifest.json"} {
		if err := os.WriteFile(filepath.Join(scen, n), []byte("GOOD"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var out, errb bytes.Buffer
	code := run([]string{"capture", "--commands", "--addr", s.Addr().String(), "--out", dir, "--force"}, strings.NewReader(""), &out, &errb)
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	for _, n := range []string{"log.jsonl", "manifest.json"} {
		b, _ := os.ReadFile(filepath.Join(scen, n))
		if string(b) != "GOOD" {
			t.Errorf("%s modified: %q", n, b)
		}
	}
}

func TestCaptureBadXMLPathFailsBeforeDial(t *testing.T) {
	s := startSim(t, sim.Config{TripwireAddr: "127.0.0.1:0"})
	t.Setenv("MEDEWI_XML_PATH", filepath.Join(t.TempDir(), "missing.xml"))
	var out, errb bytes.Buffer
	code := run([]string{"capture", "--commands", "--addr", s.Addr().String(), "--out", t.TempDir()}, strings.NewReader(""), &out, &errb)
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	if !strings.Contains(errb.String(), "MEDEWI_XML_PATH") {
		t.Errorf("stderr %q", errb.String())
	}
}

func TestConformXMLMismatchFails(t *testing.T) {
	s := startSimResponses(t, map[string][]string{
		"MCh": {"MCu", "MCr"},
		"MC?": {"XML=other-release"},
	})
	t.Setenv("MEDEWI_XML_PATH", "../../testdata/spec/synthetic.xml")
	var out, errb strings.Builder
	code := run([]string{"conform", "--addr", s.Addr().String(), "--max", "readonly", "--yes"},
		strings.NewReader(""), &out, &errb)
	if code != 1 {
		t.Fatalf("exit = %d, want 1; out=%q err=%q", code, out.String(), errb.String())
	}
	for _, want := range []string{"other-release", "synthetic"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output does not mention %q:\n%s", want, out.String())
		}
	}
}

func init() {
	bannerSettle = 50 * time.Millisecond
	bannerTimeout = time.Second
}

func TestCaptureDisplayRecordsFramesAndMarks(t *testing.T) {
	old := cmdWait
	cmdWait = 50 * time.Millisecond
	t.Cleanup(func() { cmdWait = old })
	frame := "<002SOAK 1.0b       1: 91.0\xdf     PID|             4% 0.0b\x05  0s   0ml>"
	// The frame is in the stream: like the machine, the sim emits it only
	// after MC@ (startSim appends the reports, emitted only after MCr).
	s := startSim(t, sim.Config{
		Responses: map[string][]string{"MC?": {"XML=synthetic"}},
		Stream:    []fixture.Event{{T: 0, Dir: fixture.RX, Data: []byte(frame + "\r\n")}},
	})
	dir := t.TempDir()
	var out, errb bytes.Buffer
	// One mark; a mistyped line must not stop; an empty line does.
	in := &slowReader{lines: []string{"m\n", "M\n", "\n"}, gap: 250 * time.Millisecond}
	code := run([]string{
		"capture", "--addr", s.Addr().String(), "--out", dir,
		"--display-every", "200ms", "--display-for", "50ms",
	}, in, &out, &errb)
	if code != 0 {
		t.Fatalf("exit %d stderr %s", code, errb.String())
	}
	f, err := os.Open(filepath.Join(dir, "log.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	evs, err := fixture.ReadLog(f)
	if err != nil {
		t.Fatal(err)
	}
	var tx, rx strings.Builder
	for _, e := range evs {
		if e.Dir == fixture.TX {
			tx.Write(e.Data)
		} else {
			rx.Write(e.Data)
		}
	}
	// MCr and MC@ are mutually exclusive on the machine: every display
	// sample must switch back to reports, and "MC " comes last.
	if got := tx.String(); !regexp.MustCompile(`^MC\?\r\nMCr\r\n(MC@\r\nMCr\r\n)+(MC@\r\n)?MC \r\n$`).MatchString(got) {
		t.Errorf("TX = %q, want MC?, MCr, (MC@, MCr)+, \"MC \"", got)
	}
	if !strings.Contains(rx.String(), frame) {
		t.Error("display frame not recorded")
	}
	m, err := fixture.LoadManifest(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m.Notes, "display sampled 50ms every 200ms") {
		t.Errorf("manifest notes %q lack the sampling", m.Notes)
	}
	if !regexp.MustCompile(`marks \(ms\): \d+`).MatchString(m.Notes) {
		t.Errorf("manifest notes %q lack the mark", m.Notes)
	}
	if !strings.Contains(out.String(), "an empty line to stop") {
		t.Errorf("stdout %q lacks the hint for a mistyped line", out.String())
	}
	if !strings.Contains(out.String(), "mark 1") {
		t.Errorf("stdout %q does not acknowledge the mark", out.String())
	}
}

// A connection lost mid-recording must end the capture at once, not wait for
// the operator's Enter: on 2026-11-04 a display capture kept "recording" for
// minutes after the machine had hung up.
func TestCaptureStreamLostConnectionStopsAtOnce(t *testing.T) {
	// The machine hangs up while the capture records: once the report
	// stream is on, and for a display capture when it has switched to the
	// LCD mirror for the first time.
	for name, tc := range map[string]struct{ every, last string }{
		"stream":  {"0", "MCr"},
		"display": {"100ms", "MC@"},
	} {
		t.Run(name, func(t *testing.T) {
			addr := hangupMachine(t, map[string]string{"MC?": "XML=synthetic"}, tc.last)
			stdin, w := io.Pipe() // the operator never types anything
			t.Cleanup(func() { _ = w.Close() })
			dir := t.TempDir()
			var out, errb bytes.Buffer
			done := make(chan int, 1)
			go func() {
				done <- run([]string{
					"capture", "--addr", addr, "--out", dir,
					"--display-every", tc.every, "--display-for", "30ms",
				}, stdin, &out, &errb)
			}()
			select {
			case code := <-done:
				if code != 1 {
					t.Errorf("exit %d, want 1", code)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("capture still waiting for stdin after the connection was lost")
			}
			// Under load the loss can surface as a failed write instead.
			if !regexp.MustCompile(`connection lost|write`).MatchString(errb.String()) {
				t.Errorf("stderr %q does not report the lost connection", errb.String())
			}
			if _, err := os.Stat(filepath.Join(dir, "log.partial.jsonl")); err != nil {
				t.Error(err)
			}
		})
	}
}

// slowReader hands out one line per Read, gap apart, then EOF.
type slowReader struct {
	lines []string
	gap   time.Duration
}

func (r *slowReader) Read(p []byte) (int, error) {
	if len(r.lines) == 0 {
		return 0, io.EOF
	}
	time.Sleep(r.gap)
	n := copy(p, r.lines[0])
	r.lines = r.lines[1:]
	return n, nil
}

func TestSingleDashLongFlagRejected(t *testing.T) {
	for _, args := range [][]string{
		{"conform", "-addr", "127.0.0.1:1"},
		{"capture", "--commands", "-addr", "127.0.0.1:1"},
		{"session-reset", "-addr", "127.0.0.1:1"},
	} {
		var out, errb bytes.Buffer
		if code := run(args, strings.NewReader(""), &out, &errb); code != 2 || !strings.Contains(errb.String(), "unknown shorthand flag") {
			t.Errorf("%v: exit %d, stderr %q", args, code, errb.String())
		}
	}
}

func TestSubcommandHelpExitsZero(t *testing.T) {
	t.Setenv(envAddr, "")
	for _, sub := range []string{"conform", "capture", "session-reset"} {
		for _, h := range []string{"--help", "-h"} {
			var out, errb bytes.Buffer
			code := run([]string{sub, h}, strings.NewReader(""), &out, &errb)
			if code != 0 || strings.Contains(errb.String(), "help requested") || !strings.Contains(errb.String(), "--addr") {
				t.Errorf("%s %s: exit %d, stderr %q; want 0 and the flag list", sub, h, code, errb.String())
			}
		}
	}
}

func TestDisplayFlagsAreSpans(t *testing.T) {
	var out, errb bytes.Buffer
	// Parses (then fails on the missing target), not on the flag values.
	t.Setenv(envAddr, "")
	code := run([]string{"capture", "--display-every", "10s", "--display-for", "500ms", "--out", t.TempDir()}, strings.NewReader(""), &out, &errb)
	if code != 2 || !strings.Contains(errb.String(), "no target") {
		t.Errorf("exit %d, stderr %q; want no target", code, errb.String())
	}
}
