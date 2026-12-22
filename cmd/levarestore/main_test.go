package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/backup/backuptest"
)

// fakeTTY is a scripted terminal: it reads from in and records what is
// written to it.
type fakeTTY struct {
	in     io.Reader
	out    bytes.Buffer
	writes int
	closed bool
}

func (f *fakeTTY) Read(p []byte) (int, error)  { return f.in.Read(p) }
func (f *fakeTTY) Write(p []byte) (int, error) { f.writes++; return f.out.Write(p) }
func (f *fakeTTY) Close() error                { f.closed = true; return nil }

// harness is a fake env with a recording session.
type harness struct {
	stdout, stderr bytes.Buffer
	vars           map[string]string
	tty            *fakeTTY
	ttyErr         error
	ttyOpened      bool
	stdoutTerminal bool
	jobs           []job
	wireMode       os.FileMode // mode of the --wire-log file, seen in the session
}

func newHarness() *harness {
	return &harness{vars: map[string]string{}}
}

func (h *harness) env() env {
	return env{
		stdout:         &h.stdout,
		stderr:         &h.stderr,
		stdoutTerminal: h.stdoutTerminal,
		getenv:         func(k string) string { return h.vars[k] },
		tty: func() (io.ReadWriteCloser, error) {
			h.ttyOpened = true
			if h.ttyErr != nil {
				return nil, h.ttyErr
			}
			if h.tty == nil {
				return nil, errors.New("no tty scripted")
			}
			return h.tty, nil
		},
		session: func(_ context.Context, _ env, j job) int {
			h.jobs = append(h.jobs, j)
			if f, ok := j.wire.(*os.File); ok {
				if st, err := f.Stat(); err == nil {
					h.wireMode = st.Mode().Perm()
				}
			}
			return 0
		},
	}
}

func (h *harness) run(args ...string) int {
	return run(context.Background(), args, h.env())
}

// answer scripts the terminal to read s.
func (h *harness) answer(s string) { h.tty = &fakeTTY{in: strings.NewReader(s)} }

// image is a synthetic 4096-byte EEPROM image.
func image() []byte {
	img := make([]byte, imageSize)
	for i := range img {
		img[i] = byte(i*7 + i>>8)
	}
	return img
}

const stem = "2026-01-02T030405Z_3.2_test"

// writeFile writes data to dir/name and returns the path.
func writeFile(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// mcmFile writes img as an MCm backup file named name in a new temporary
// directory and returns its path.
func mcmFile(t *testing.T, name string, img []byte) string {
	t.Helper()
	return writeFile(t, t.TempDir(), name, backup.EncodeMCm(img, false))
}

// lines joins dump lines with CR LF, as the machine sends them.
func lines(l []string) []byte { return []byte(strings.Join(l, "\r\n") + "\r\n") }

const addr = "127.0.0.1:2300"

func TestUsage(t *testing.T) {
	p := mcmFile(t, stem+".mcm.hex", image())
	cases := []struct {
		name string
		env  map[string]string
		args []string
		want string // a part of the message, if set
	}{
		{"unknown flag", nil, []string{"--machine", addr, "--frobnicate", p}, ""},
		{"no argument", nil, []string{"--machine", addr}, ""},
		{"two arguments", nil, []string{"--machine", addr, p, p}, ""},
		{"no machine address", nil, []string{p}, ""},
		{"machine without port", nil, []string{"--machine", "127.0.0.1", p}, ""},
		{"bad span", nil, []string{"--machine", addr, "--timeout", "soon", p}, ""},
		{"bootloader without port", nil, []string{"--machine", addr, "--bootloader", "127.0.0.1", p}, ""},
		{"zero span", nil, []string{"--machine", addr, "--timeout", "0", p}, ""},
		{"bad span with env address", map[string]string{"MEDEWI_MACHINE_ADDR": addr}, []string{"--timeout", "5y", p}, ""},
		{
			"machine on the bootloader port", nil,
			[]string{"--machine", "127.0.0.1:2323", p},
			"levarestore: --machine \"127.0.0.1:2323\": that is the bootloader port; give the port-23 address\n",
		},
		{
			"env machine on the bootloader port",
			map[string]string{"MEDEWI_MACHINE_ADDR": "127.0.0.1:2323"},
			[]string{p},
			"levarestore: MEDEWI_MACHINE_ADDR \"127.0.0.1:2323\": that is the bootloader port; give the port-23 address\n",
		},
		{
			"bootloader is the machine", nil,
			[]string{"--machine", addr, "--bootloader", addr, p},
			"levarestore: --bootloader \"127.0.0.1:2300\" is the machine's port-23 address; give the bootloader's address\n",
		},
		{
			"machine on the bootloader port, with a leading zero", nil,
			[]string{"--machine", "127.0.0.1:02323", p},
			"levarestore: --machine \"127.0.0.1:02323\": that is the bootloader port; give the port-23 address\n",
		},
		{
			"bootloader is the machine, port with leading zeros", nil,
			[]string{"--machine", "127.0.0.1:23", "--bootloader", "127.0.0.1:0023", p},
			"levarestore: --bootloader \"127.0.0.1:0023\" is the machine's port-23 address; give the bootloader's address\n",
		},
		{
			"bootloader is the machine, host in other case", nil,
			[]string{"--machine", "machine.example:23", "--bootloader", "MACHINE.example:23", p},
			"levarestore: --bootloader \"MACHINE.example:23\" is the machine's port-23 address; give the bootloader's address\n",
		},
		{
			"machine port not a number", nil,
			[]string{"--machine", "127.0.0.1:telnet", p},
			"levarestore: --machine \"127.0.0.1:telnet\": the port is not a number from 1 to 65535\n",
		},
		{
			"bootloader port not a number", nil,
			[]string{"--machine", addr, "--bootloader", "127.0.0.1:x2323", p},
			"levarestore: --bootloader \"127.0.0.1:x2323\": the port is not a number from 1 to 65535\n",
		},
		{
			"bootloader on another host", nil,
			[]string{"--machine", addr, "--bootloader", "127.0.0.2:2323", p},
			"levarestore: --bootloader \"127.0.0.2:2323\": its host is not the machine's host \"127.0.0.1\"; both ports are on the machine\n",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness()
			h.answer("restore\n")
			for k, v := range c.env {
				h.vars[k] = v
			}
			if code := h.run(c.args...); code != 2 {
				t.Errorf("exit %d, want 2; stderr %q", code, h.stderr.String())
			}
			if len(h.jobs) != 0 || h.ttyOpened {
				t.Errorf("session called %d times, tty opened %v", len(h.jobs), h.ttyOpened)
			}
			if !strings.HasPrefix(h.stderr.String(), "levarestore: ") {
				t.Errorf("stderr %q", h.stderr.String())
			}
			if c.want != "" && h.stderr.String() != c.want {
				t.Errorf("stderr %q, want %q", h.stderr.String(), c.want)
			}
			if h.stdout.Len() != 0 {
				t.Errorf("stdout %q", h.stdout.String())
			}
		})
	}
}

func TestYesNeedsMachineFlag(t *testing.T) {
	h := newHarness()
	h.vars["MEDEWI_MACHINE_ADDR"] = addr
	code := h.run("--yes", mcmFile(t, stem+".mcm.hex", image()))
	if code != 2 || len(h.jobs) != 0 {
		t.Errorf("exit %d, session called %d times", code, len(h.jobs))
	}
	if !strings.Contains(h.stderr.String(), "--machine") {
		t.Errorf("stderr %q", h.stderr.String())
	}
}

func TestBackupRefused(t *testing.T) {
	two := t.TempDir()
	writeFile(t, two, "2026-01-02T030405Z_3.2_a.mcm.hex", backup.EncodeMCm(image(), false))
	writeFile(t, two, "2026-01-03T030405Z_3.2_b.mcm.hex", backup.EncodeMCm(image(), false))

	onlyMCu := writeFile(t, t.TempDir(), stem+".mcu.txt", lines(backuptest.ValidMCu()))

	enc := backup.EncodeMCm(image(), false)
	damaged := slices.Clone(enc)
	i := bytes.IndexByte(damaged, '\n') - 1 // the last checksum digit of the first record
	if damaged[i] == '0' {                  // a wrong checksum
		damaged[i] = '1'
	} else {
		damaged[i] = '0'
	}
	damagedPath := writeFile(t, t.TempDir(), stem+".mcm.hex", damaged)

	pair := t.TempDir()
	kc := image()
	kc[0x173], kc[0x174] = 88, 0 // Kc 8.8 in the EEPROM
	u := append([]string{backuptest.Cell(0, "PID 1..."), backuptest.Cell(1, "Kc    9.9 %/\xb0")},
		backuptest.ValidMCu()...)
	writeFile(t, pair, stem+".mcu.txt", lines(u))
	writeFile(t, pair, stem+".mcm.hex", backup.EncodeMCm(kc, false))

	noVersion := mcmFile(t, "image.mcm.hex", image())
	short := mcmFile(t, stem+".mcm.hex", image()[:2048])

	cases := []struct {
		name, arg, want string
	}{
		{"two backups", two, "found 2 backups"},
		{"only MCu", onlyMCu, "no MCm file"},
		{"damaged MCm", damagedPath, "damaged: not restored"},
		{"cross-check", pair, "MCu says 9.9"},
		{"cross-check with the MCm file", filepath.Join(pair, stem+".mcm.hex"), "MCu says 9.9"},
		{"no firmware version", noVersion, "--firmware"},
		{"short image", short, "2048 bytes"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness()
			h.answer("restore\n")
			code := h.run("--machine", addr, c.arg)
			if code != 1 {
				t.Errorf("exit %d, want 1; stderr %q", code, h.stderr.String())
			}
			if h.stdout.Len() != 0 {
				t.Errorf("summary printed: %q", h.stdout.String())
			}
			if h.ttyOpened || len(h.jobs) != 0 {
				t.Errorf("tty opened %v, session called %d times", h.ttyOpened, len(h.jobs))
			}
			if !strings.Contains(h.stderr.String(), c.want) {
				t.Errorf("stderr %q, want %q", h.stderr.String(), c.want)
			}
		})
	}
	const closing = "levarestore: the backup is damaged: not restored\n" +
		"levarestore: Take the newest backup that \"levabak check\" calls ok.\n"
	// mcmProblem is the lines for the problems of the damaged MCm file at path.
	mcmProblem := func(path string) string {
		s := ""
		for _, p := range backup.ParseMCm(backup.SplitLines(damaged)).Problems {
			s += "levarestore: " + path + ": line " + strconv.Itoa(p.Line) + ", mcm: " + p.Text + "\n"
		}
		return s
	}
	t.Run("damaged MCm alone", func(t *testing.T) {
		h := newHarness()
		h.run("--machine", addr, damagedPath)
		if want := mcmProblem(damagedPath) + closing; h.stderr.String() != want {
			t.Errorf("stderr\n%q\nwant\n%q", h.stderr.String(), want)
		}
	})
	t.Run("damaged MCm in a pair", func(t *testing.T) {
		d := t.TempDir()
		writeFile(t, d, stem+".mcu.txt", lines(backuptest.ValidMCu()))
		m := writeFile(t, d, stem+".mcm.hex", damaged)
		for _, arg := range []string{d, m} {
			h := newHarness()
			h.run("--machine", addr, arg)
			s := h.stderr.String()
			if !strings.HasPrefix(s, mcmProblem(m)) || !strings.HasSuffix(s, closing) {
				t.Errorf("%s: stderr\n%q\nwant it to start with\n%q\nand end with\n%q", arg, s, mcmProblem(m), closing)
			}
			if strings.Contains(s, ".mcu.txt: line") {
				t.Errorf("%s: a problem of the MCm file is put in the MCu file: %q", arg, s)
			}
		}
	})
	t.Run("cross-check worded like levabak check", func(t *testing.T) {
		mcu, mcm := filepath.Join(pair, stem+".mcu.txt"), filepath.Join(pair, stem+".mcm.hex")
		want := "levarestore: " + mcu + ": line 2, pair with " + mcm + ": PID 1/Kc: MCu says 9.9 %/°, EEPROM 0x0173 says 8.8\n" +
			closing
		for _, arg := range []string{pair, mcm} {
			h := newHarness()
			h.run("--machine", addr, arg)
			if h.stderr.String() != want {
				t.Errorf("%s: stderr\n%q\nwant\n%q", arg, h.stderr.String(), want)
			}
		}
	})
}

func TestSummary(t *testing.T) {
	p := mcmFile(t, stem+".mcm.hex", image())
	want := func(boot string) string {
		return "image:    " + stem + ".mcm.hex  (check: ok, firmware 3.2)\n" +
			"machine:  " + addr + ", bootloader " + boot + "\n" +
			"This resets the controller. The machine is away for about a minute\n" +
			"and comes back as after a power-on: it heats, and cold mode is lost.\n" +
			"All settings are overwritten with the image.\n" +
			"medewid must be released for at least 15 more minutes (medewictl machine release).\n"
	}
	h := newHarness()
	h.answer("restore\n")
	if code := h.run("--machine", addr, p); code != 0 {
		t.Fatalf("exit %d: %s", code, h.stderr.String())
	}
	if got := h.stdout.String(); got != want("127.0.0.1:2323") {
		t.Errorf("summary\n%s\nwant\n%s", got, want("127.0.0.1:2323"))
	}

	h = newHarness()
	h.answer("restore\n")
	if code := h.run("--machine", addr, "--bootloader", "127.0.0.1:4000", p); code != 0 {
		t.Fatalf("exit %d: %s", code, h.stderr.String())
	}
	if got := h.stdout.String(); got != want("127.0.0.1:4000") {
		t.Errorf("summary with --bootloader\n%s", got)
	}
	if h.jobs[0].bootloader != "127.0.0.1:4000" {
		t.Errorf("job bootloader %q", h.jobs[0].bootloader)
	}
}

func TestConfirm(t *testing.T) {
	img := image()
	p := mcmFile(t, stem+".mcm.hex", img)

	h := newHarness()
	h.vars["MEDEWI_MACHINE_ADDR"] = addr
	h.answer("  restore \n")
	if code := h.run("--timeout", "2min", p); code != 0 {
		t.Fatalf("exit %d: %s", code, h.stderr.String())
	}
	if len(h.jobs) != 1 {
		t.Fatalf("session called %d times", len(h.jobs))
	}
	j := h.jobs[0]
	if !bytes.Equal(j.img, img) || j.firmware != "3.2" || j.machine != addr ||
		j.bootloader != "127.0.0.1:2323" || j.timeout != 2*time.Minute || j.wire != nil {
		t.Errorf("job %+v", j)
	}
	// The summary and the question reach the terminal as one piece: a
	// summary that goes through a pipe (tee) can arrive after the question.
	sum := h.stdout.String()
	if !strings.HasPrefix(sum, "image:    ") || !strings.HasSuffix(sum, "(medewictl machine release).\n") {
		t.Errorf("stdout %q", sum)
	}
	if got := h.tty.out.String(); got != sum+`Type "restore" to go on: ` {
		t.Errorf("tty got %q", got)
	}
	if h.tty.writes != 1 {
		t.Errorf("%d writes to the tty, want 1", h.tty.writes)
	}
	if strings.Contains(h.stdout.String(), "Type") {
		t.Errorf("question on stdout: %q", h.stdout.String())
	}
	if !h.tty.closed {
		t.Error("tty not closed")
	}

	for _, in := range []string{"yes\n", "\n", "", "restore it\n"} {
		h := newHarness()
		h.answer(in)
		code := h.run("--machine", addr, p)
		if code != 1 || len(h.jobs) != 0 {
			t.Errorf("answer %q: exit %d, session called %d times", in, code, len(h.jobs))
		}
		if !strings.Contains(h.stderr.String(), "not confirmed: nothing was sent") {
			t.Errorf("answer %q: stderr %q", in, h.stderr.String())
		}
	}
}

// blockingTTY answers nothing until release is closed.
type blockingTTY struct {
	fakeTTY
	release chan struct{}
}

func (b *blockingTTY) Read([]byte) (int, error) {
	<-b.release
	return 0, io.EOF
}

// cancelTTY answers "restore" and cancels the run's context while it does,
// as an interrupt that races with the answer.
type cancelTTY struct {
	fakeTTY
	cancel context.CancelFunc
}

func (c *cancelTTY) Read(p []byte) (int, error) {
	c.cancel()
	return copy(p, "restore\n"), nil
}

func TestInterruptWithAnswer(t *testing.T) {
	p := mcmFile(t, stem+".mcm.hex", image())
	h := newHarness()
	e := h.env()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.tty = func() (io.ReadWriteCloser, error) { return &cancelTTY{cancel: cancel}, nil }
	code := run(ctx, []string{"--machine", addr, p}, e)
	if code != 1 || len(h.jobs) != 0 {
		t.Errorf("exit %d, session called %d times", code, len(h.jobs))
	}
	if !strings.Contains(h.stderr.String(), "interrupted: nothing was sent") {
		t.Errorf("stderr %q", h.stderr.String())
	}
}

func TestInterruptAtPrompt(t *testing.T) {
	p := mcmFile(t, stem+".mcm.hex", image())
	h := newHarness()
	e := h.env()
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	e.tty = func() (io.ReadWriteCloser, error) { return &blockingTTY{release: release}, nil }
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	code := run(ctx, []string{"--machine", addr, p}, e)
	if code != 1 || len(h.jobs) != 0 {
		t.Errorf("exit %d, session called %d times", code, len(h.jobs))
	}
	if !strings.Contains(h.stderr.String(), "nothing was sent") {
		t.Errorf("stderr %q", h.stderr.String())
	}
}

func TestNoTerminal(t *testing.T) {
	h := newHarness()
	h.ttyErr = errors.New("open /dev/tty: no such device or address")
	code := h.run("--machine", addr, mcmFile(t, stem+".mcm.hex", image()))
	if code != 2 || len(h.jobs) != 0 {
		t.Errorf("exit %d, session called %d times", code, len(h.jobs))
	}
	if s := h.stderr.String(); !strings.Contains(s, "--yes") || !strings.Contains(s, "barista") {
		t.Errorf("stderr %q", s)
	}
}

// With standard output on the terminal the summary is shown once, by
// the question; nothing repeats it.
func TestConfirmStdoutTerminal(t *testing.T) {
	h := newHarness()
	h.stdoutTerminal = true
	h.answer("restore\n")
	if code := h.run("--machine", addr, mcmFile(t, stem+".mcm.hex", image())); code != 0 {
		t.Fatalf("exit %d: %s", code, h.stderr.String())
	}
	if h.stdout.Len() != 0 {
		t.Errorf("stdout %q, want nothing", h.stdout.String())
	}
	if got := h.tty.out.String(); !strings.HasPrefix(got, "image:    ") {
		t.Errorf("tty got %q", got)
	}
}

func TestYes(t *testing.T) {
	h := newHarness()
	code := h.run("--yes", "--machine", addr, mcmFile(t, stem+".mcm.hex", image()))
	if code != 0 || len(h.jobs) != 1 {
		t.Errorf("exit %d, session called %d times; stderr %q", code, len(h.jobs), h.stderr.String())
	}
	if h.ttyOpened {
		t.Error("tty opened with --yes")
	}
	if !strings.Contains(h.stdout.String(), "image:    ") {
		t.Errorf("no summary: %q", h.stdout.String())
	}
}

func TestSessionExitCode(t *testing.T) {
	h := newHarness()
	e := h.env()
	e.session = func(context.Context, env, job) int { return 1 }
	if code := run(context.Background(), []string{"--yes", "--machine", addr, mcmFile(t, stem+".mcm.hex", image())}, e); code != 1 {
		t.Errorf("exit %d, want the session's 1", code)
	}
}

func TestFirmwareFlag(t *testing.T) {
	h := newHarness()
	code := h.run("--yes", "--machine", addr, "--firmware", "3.2", mcmFile(t, "image.mcm.hex", image()))
	if code != 0 || len(h.jobs) != 1 || h.jobs[0].firmware != "3.2" {
		t.Errorf("exit %d, jobs %d; stderr %q", code, len(h.jobs), h.stderr.String())
	}
	if !strings.Contains(h.stdout.String(), "(check: ok, firmware 3.2)") {
		t.Errorf("summary %q", h.stdout.String())
	}
}

func TestFirmwareMismatch(t *testing.T) {
	p := mcmFile(t, stem+".mcm.hex", image())
	h := newHarness()
	h.answer("restore\n")
	code := h.run("--machine", addr, "--firmware", "3.1", p)
	if code != 2 || h.stdout.Len() != 0 || h.ttyOpened || len(h.jobs) != 0 {
		t.Errorf("exit %d, stdout %q, tty opened %v, jobs %d", code, h.stdout.String(), h.ttyOpened, len(h.jobs))
	}
	if s := h.stderr.String(); !strings.Contains(s, "3.1") || !strings.Contains(s, "3.2") || !strings.Contains(s, "--firmware") {
		t.Errorf("stderr %q", s)
	}

	h = newHarness()
	if code := h.run("--yes", "--machine", addr, "--firmware", "3.2", p); code != 0 || len(h.jobs) != 1 {
		t.Errorf("same version: exit %d, jobs %d; stderr %q", code, len(h.jobs), h.stderr.String())
	}
}

func TestCrossCheckNote(t *testing.T) {
	const note = "levarestore: no MCu file next to it: the settings were not cross-checked\n"
	h := newHarness()
	if code := h.run("--yes", "--machine", addr, mcmFile(t, stem+".mcm.hex", image())); code != 0 {
		t.Fatalf("exit %d: %s", code, h.stderr.String())
	}
	if s := h.stderr.String(); s != note {
		t.Errorf("lone MCm: stderr %q, want %q", s, note)
	}

	d := t.TempDir()
	writeFile(t, d, stem+".mcu.txt", lines(backuptest.ValidMCu()))
	writeFile(t, d, stem+".mcm.hex", backup.EncodeMCm(image(), false))
	for _, arg := range []string{d, filepath.Join(d, stem+".mcm.hex")} {
		h = newHarness()
		if code := h.run("--yes", "--machine", addr, arg); code != 0 {
			t.Fatalf("pair %s: exit %d: %s", arg, code, h.stderr.String())
		}
		if s := h.stderr.String(); s != "" {
			t.Errorf("pair %s: stderr %q", arg, s)
		}
		if len(h.jobs) != 1 {
			t.Errorf("pair %s: session called %d times", arg, len(h.jobs))
		}
	}
}

func TestWireLogExists(t *testing.T) {
	p := mcmFile(t, stem+".mcm.hex", image())
	dir := t.TempDir()

	old := writeFile(t, dir, "old.log", []byte("keep me\n"))
	h := newHarness()
	h.answer("restore\n")
	if code := h.run("--machine", addr, "--wire-log", old, p); code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	if h.stdout.Len() != 0 || len(h.jobs) != 0 || h.ttyOpened {
		t.Errorf("went on: stdout %q, jobs %d", h.stdout.String(), len(h.jobs))
	}
	if b, _ := os.ReadFile(old); string(b) != "keep me\n" {
		t.Errorf("existing file changed: %q", b)
	}

	fresh := filepath.Join(dir, "new.log")
	h = newHarness()
	h.answer("restore\n")
	if code := h.run("--machine", addr, "--wire-log", fresh, p); code != 0 {
		t.Fatalf("exit %d: %s", code, h.stderr.String())
	}
	if len(h.jobs) != 1 || h.jobs[0].wire == nil {
		t.Fatalf("session got no wire log")
	}
	if h.wireMode != 0o600 {
		t.Errorf("mode %o", h.wireMode)
	}

	gone := filepath.Join(dir, "refused.log")
	h = newHarness()
	h.answer("no\n")
	if code := h.run("--machine", addr, "--wire-log", gone, p); code != 1 {
		t.Errorf("exit %d", code)
	}
	if _, err := os.Stat(gone); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("wire log of a refused run is left: %v", err)
	}
}

func TestHelp(t *testing.T) {
	h := newHarness()
	if code := h.run("--help"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	out := strings.Join(strings.Fields(h.stdout.String()), " ") // lines wrap
	for _, s := range []string{
		"--yes", "medewictl machine release", "medewictl machine reclaim", "partly written", "power-on",
		"eeprom-restore.md", "--machine", "--bootloader", "--timeout", "--wire-log",
		"--firmware", "--help", "MEDEWI_MACHINE_ADDR", "levabak diff", "barista",
		"sent, but not verified", "Only counters differ", "More than counters differ",
		"it asks every time", "machine's version",
		"You can run this again (it asks for the yes again).",
		"Run the same command again now (it asks for the yes again). Do not reclaim, and do not change settings by hand.",
		"the tool saw a report stream or display frames", "connecting alone changes nothing",
		"Examples (D=private/backups", "levarestore \"$D\"", "Environment: MEDEWI_MACHINE_ADDR",
	} {
		if !strings.Contains(out, s) {
			t.Errorf("help lacks %q", s)
		}
	}
	if h.stderr.Len() != 0 {
		t.Errorf("stderr %q", h.stderr.String())
	}
	// A restore says what it touches at the top, before anything else.
	first, _, _ := strings.Cut(h.stdout.String(), "\n\n")
	if _, after, _ := strings.Cut(h.stdout.String(), first+"\n\n"); !strings.HasPrefix(after, "Touches: restore: the controller resets") {
		t.Errorf("no Touches: line right after the usage lines:\n%s", h.stdout.String())
	}
}

// The help names the env var but never shows its value: it may be a
// private host name.
func TestHelpHidesEnvAddress(t *testing.T) {
	h := newHarness()
	h.vars["MEDEWI_MACHINE_ADDR"] = "secret.example:23"
	if code := h.run("--help"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if out := h.stdout.String(); strings.Contains(out, "secret.example") || !strings.Contains(out, "MEDEWI_MACHINE_ADDR") {
		t.Errorf("help:\n%s", out)
	}
}

// An MCu file next to the image whose name does not pair with it (no
// time in the name): the tool says so and does not claim there is none.
func TestSiblingUnpaired(t *testing.T) {
	d := t.TempDir()
	writeFile(t, d, "image.mcu.txt", lines(backuptest.ValidMCu()))
	p := writeFile(t, d, "image.mcm.hex", backup.EncodeMCm(image(), false))
	h := newHarness()
	if code := h.run("--yes", "--machine", addr, "--firmware", "3.2", p); code != 0 {
		t.Fatalf("exit %d: %s", code, h.stderr.String())
	}
	want := "levarestore: image.mcu.txt is next to it, but the names are not backup names, so the two do not pair: the settings were not cross-checked\n"
	if s := h.stderr.String(); s != want {
		t.Errorf("stderr %q, want %q", s, want)
	}
}
