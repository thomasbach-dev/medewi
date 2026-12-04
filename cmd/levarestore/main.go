// Command levarestore sends the EEPROM image of a stored backup to the
// machine's bootloader and reads it back with MCm (decision 0009). It
// checks the backup first, as levabak check does, and asks the barista
// for her yes before it touches the controller.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/pflag"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/bootloader"
	"github.com/thomasbach-dev/medewi/leva"
	"github.com/thomasbach-dev/medewi/systime"
)

const (
	envMachine     = "MEDEWI_MACHINE_ADDR"
	bootloaderPort = 2323
	imageSize      = bootloader.ImageSize
	confirmWord    = "restore"
	mcmSuffix      = ".mcm.hex"
	mcuSuffix      = ".mcu.txt"
)

// env is what the command takes from outside, so tests can replace it.
type env struct {
	stdout, stderr io.Writer
	stdoutTerminal bool // standard output is a terminal
	getenv         func(string) string
	tty            func() (io.ReadWriteCloser, error) // opens /dev/tty
	// session runs the restore; nil means the real one.
	session func(ctx context.Context, e env, j job) int
	// dialMachine and dialBootloader open the two connections; nil means
	// leva.Dial and bootloader.Dial.
	dialMachine    func(ctx context.Context, addr string) (*leva.Conn, error)
	dialBootloader func(ctx context.Context, addr string) (net.Conn, error)
}

// job is a restore that passed the checks and has the barista's yes.
type job struct {
	img        []byte // 4096 bytes
	firmware   string
	machine    string // port-23 address
	bootloader string // bootloader address
	timeout    time.Duration
	wire       io.Writer // nil without --wire-log
	args       []string  // the command line as given, without --yes
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	e := env{
		stdout:         os.Stdout,
		stderr:         os.Stderr,
		stdoutTerminal: isTerminal(os.Stdout),
		getenv:         os.Getenv,
		tty: func() (io.ReadWriteCloser, error) {
			return os.OpenFile("/dev/tty", os.O_RDWR, 0)
		},
	}
	code := run(ctx, os.Args[1:], e)
	stop()
	os.Exit(code)
}

// fail prints "levarestore: MESSAGE" to stderr and returns code.
func fail(stderr io.Writer, code int, format string, a ...any) int {
	_, _ = fmt.Fprintf(stderr, "levarestore: "+format+"\n", a...)
	return code
}

// warn prints one "levarestore: " line.
func warn(stderr io.Writer, format string, a ...any) {
	_, _ = fmt.Fprintf(stderr, "levarestore: "+format+"\n", a...)
}

// withoutYes returns args without --yes: a rerun asks again.
func withoutYes(args []string) []string {
	var out []string
	for _, a := range args {
		if a != "--yes" && !strings.HasPrefix(a, "--yes=") {
			out = append(out, a)
		}
	}
	return out
}

// opts are the parsed command line.
type opts struct {
	backupArg  string
	machine    string
	bootloader string
	timeout    time.Duration
	wireLog    string
	firmware   string
	yes        bool
}

func run(ctx context.Context, args []string, e env) int {
	o, code, done := parseArgs(args, e)
	if done {
		return code
	}
	img, fw, src, code := loadImage(o, e.stderr)
	if code != 0 {
		return code
	}
	j := job{img: img, firmware: fw, machine: o.machine, bootloader: o.bootloader, timeout: o.timeout, args: withoutYes(args)}
	if o.wireLog != "" {
		f, err := os.OpenFile(o.wireLog, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return fail(e.stderr, 1, "--wire-log: %v", err)
		}
		defer func() { _ = f.Close() }()
		j.wire = f
	}
	sum := summary(filepath.Base(src), j)
	if o.yes {
		_, _ = io.WriteString(e.stdout, sum)
	} else {
		// The terminal gets the summary together with the question. Through
		// a pipe (2>&1 | tee) the summary can arrive after the question, so
		// standard output gets it only when the answer is in, and only when
		// it is not the terminal itself.
		code := confirm(ctx, e, sum)
		if !e.stdoutTerminal {
			_, _ = io.WriteString(e.stdout, sum)
		}
		if code != 0 {
			if j.wire != nil {
				_ = os.Remove(o.wireLog) // nothing was sent: no log to keep
			}
			return code
		}
	}
	session := e.session
	if session == nil {
		session = restoreSession
	}
	return session(ctx, e, j)
}

// parseArgs parses the command line. done is true when run returns code.
func parseArgs(args []string, e env) (o opts, code int, done bool) {
	fs := pflag.NewFlagSet("levarestore", pflag.ContinueOnError)
	fs.SetOutput(e.stderr)
	timeout := "90s"
	// No default from the environment here: the help would show its value.
	fs.StringVar(&o.machine, "machine", "", "the machine's port-23 address `HOST:PORT`, for the read-back (default: the env var "+envMachine+")")
	fs.StringVar(&o.bootloader, "bootloader", "", "the bootloader's address `HOST:PORT` (default: the host of --machine, port "+strconv.Itoa(bootloaderPort)+")")
	fs.StringVar(&timeout, "timeout", timeout, "how long the firmware may take to come back and answer MCm, a systemd.time `SPAN`")
	fs.StringVar(&o.wireLog, "wire-log", "", "write every chunk of the bootloader session to `FILE` (must not exist; mode 0600; holds the license key)")
	fs.StringVar(&o.firmware, "firmware", "", "firmware version `V`, for a file whose name has no version (a different one than the name's is refused)")
	fs.BoolVar(&o.yes, "yes", false, "answer the prompt: the barista has said yes to this run (needs --machine on the command line)")
	help := fs.Bool("help", false, "print this help and exit")
	if err := fs.Parse(args); err != nil {
		return o, fail(e.stderr, 2, "%v (see levarestore --help)", err), true
	}
	if *help {
		usage(e.stdout, fs)
		return o, 0, true
	}
	if fs.NArg() != 1 {
		return o, fail(e.stderr, 2, "want exactly one BACKUP, got %d arguments (see levarestore --help)", fs.NArg()), true
	}
	o.backupArg = fs.Arg(0)
	from := "--machine" // where the machine's address comes from
	if !fs.Changed("machine") {
		o.machine, from = e.getenv(envMachine), envMachine
	}
	if o.machine == "" {
		return o, fail(e.stderr, 2, "no machine address: pass --machine HOST:PORT or set %s", envMachine), true
	}
	if o.yes && !fs.Changed("machine") {
		return o, fail(e.stderr, 2, "--yes needs --machine on the command line; the address from %s is not taken without a prompt", envMachine), true
	}
	host, port, err := splitAddr(o.machine)
	if err != nil {
		return o, fail(e.stderr, 2, "%s %q: %v", from, o.machine, err), true
	}
	if port == bootloaderPort {
		return o, fail(e.stderr, 2, "%s %q: that is the bootloader port; give the port-23 address", from, o.machine), true
	}
	if o.bootloader == "" {
		o.bootloader = net.JoinHostPort(host, strconv.Itoa(bootloaderPort))
	}
	bhost, bport, err := splitAddr(o.bootloader)
	switch {
	case err != nil:
		return o, fail(e.stderr, 2, "--bootloader %q: %v", o.bootloader, err), true
	case strings.EqualFold(bhost, host) && bport == port:
		return o, fail(e.stderr, 2, "--bootloader %q is the machine's port-23 address; give the bootloader's address", o.bootloader), true
	case !strings.EqualFold(bhost, host):
		return o, fail(e.stderr, 2, "--bootloader %q: its host is not the machine's host %q; both ports are on the machine", o.bootloader, host), true
	}
	o.timeout, err = systime.ParseSpan(timeout)
	if err != nil {
		return o, fail(e.stderr, 2, "--timeout: %v", err), true
	}
	if o.timeout <= 0 {
		return o, fail(e.stderr, 2, "--timeout must be more than 0"), true
	}
	return o, 0, false
}

// splitAddr splits HOST:PORT and parses the port as a number, so that
// "02323" is port 2323.
func splitAddr(addr string) (host string, port int, err error) {
	host, p, err := net.SplitHostPort(addr)
	if err != nil {
		return "", 0, err
	}
	n, err := strconv.ParseUint(p, 10, 16)
	if err != nil || n == 0 {
		return "", 0, errors.New("the port is not a number from 1 to 65535")
	}
	return host, int(n), nil
}

// loadImage resolves, loads and checks the backup. It returns the image,
// the firmware version and the MCm file's path, or a non-zero code.
func loadImage(o opts, stderr io.Writer) (img []byte, fw, src string, code int) {
	bks, notes, err := backup.Resolve([]string{o.backupArg})
	if err != nil {
		return nil, "", "", fail(stderr, 1, "%v", err)
	}
	unpaired := "" // an MCu file next to a lone MCm file that does not pair with it
	if len(bks) == 1 && bks[0].MCuPath == "" {
		bks, notes, unpaired, err = withSibling(bks, notes)
		if err != nil {
			return nil, "", "", fail(stderr, 1, "%v", err)
		}
	}
	lone := len(bks) == 1 && bks[0].MCuPath == ""
	for _, n := range notes {
		if lone && n == "unpaired "+string(backup.KindMCm)+" file "+bks[0].MCmPath {
			continue // said below in plain words
		}
		warn(stderr, "%s", n)
	}
	if len(bks) != 1 {
		return nil, "", "", fail(stderr, 1, "%s: found %d backups, want exactly one", o.backupArg, len(bks))
	}
	b := &bks[0]
	if b.MCmPath == "" {
		return nil, "", "", fail(stderr, 1, "%s: no MCm file: there is no image to restore", filepath.Base(b.Src))
	}
	if err := b.Load(); err != nil {
		return nil, "", "", fail(stderr, 1, "%v", err)
	}
	fw = b.Firmware
	switch {
	case fw == "":
		fw = o.firmware
	case o.firmware != "" && o.firmware != fw:
		return nil, "", "", fail(stderr, 2, "--firmware %s, but the file name says firmware %s; --firmware is only for a file whose name has no version", o.firmware, fw)
	}
	if fw == "" {
		return nil, "", "", fail(stderr, 1, "%s: no firmware version in the file name; give it with --firmware", filepath.Base(b.MCmPath))
	}
	l, haveLayout := backup.LayoutFor(fw)
	if b.MCu != nil && !haveLayout {
		warn(stderr, "no layout for firmware %s: the settings were not checked against the image", fw)
	}
	if probs := b.Problems(l, haveLayout); len(probs) > 0 {
		for _, p := range probs {
			warn(stderr, "%s", problemLine(b, p))
		}
		warn(stderr, "the backup is damaged: not restored")
		return nil, "", "", fail(stderr, 1, "Take the newest backup that \"levabak check\" calls ok.")
	}
	if n := len(b.MCm.Image); n != imageSize {
		return nil, "", "", fail(stderr, 1, "%s: the image has %d bytes, want %d: not restored", filepath.Base(b.MCmPath), n, imageSize)
	}
	switch {
	case lone && unpaired != "":
		warn(stderr, "%s is next to it, but the names are not backup names, so the two do not pair: the settings were not cross-checked", filepath.Base(unpaired))
	case lone:
		warn(stderr, "no MCu file next to it: the settings were not cross-checked")
	}
	return b.MCm.Image, fw, b.MCmPath, 0
}

// problemLine words a problem of b with the path of the file it is in:
// the MCm file's, the MCu file's, or for a problem between the two both
// (its line is the MCu file's).
func problemLine(b *backup.Backup, p backup.Problem) string {
	line := ""
	if p.Line > 0 {
		line = fmt.Sprintf(" line %d,", p.Line)
	}
	switch p.Kind {
	case backup.KindMCm:
		return fmt.Sprintf("%s:%s %s: %s", b.MCmPath, line, p.Kind, p.Text)
	case backup.KindPair:
		return fmt.Sprintf("%s:%s %s with %s: %s", b.MCuPath, line, p.Kind, b.MCmPath, p.Text)
	}
	return fmt.Sprintf("%s:%s %s: %s", b.MCuPath, line, p.Kind, p.Text)
}

// withSibling takes the MCu file next to a lone MCm file (the same stem,
// ".mcu.txt"), if there is one, and resolves the two files again, so that
// backup.Resolve pairs them by its own rules. When they do not pair, it
// returns bks and notes as they were, and the MCu file's path as unpaired.
func withSibling(bks []backup.Backup, notes []string) (_ []backup.Backup, _ []string, unpaired string, _ error) {
	m := bks[0].MCmPath
	if !strings.HasSuffix(m, mcmSuffix) {
		return bks, notes, "", nil
	}
	u := strings.TrimSuffix(m, mcmSuffix) + mcuSuffix
	if st, err := os.Stat(u); err != nil || !st.Mode().IsRegular() {
		return bks, notes, "", nil
	}
	pb, pn, err := backup.Resolve([]string{m, u})
	if err != nil {
		return nil, nil, "", err
	}
	if len(pb) != 1 || pb[0].MCuPath != u || pb[0].MCmPath != m {
		return bks, notes, u, nil
	}
	return pb, pn, "", nil
}

// summary says what is restored where, and what it costs.
func summary(name string, j job) string {
	return fmt.Sprintf("image:    %s  (check: ok, firmware %s)\n", name, j.firmware) +
		fmt.Sprintf("machine:  %s, bootloader %s\n", j.machine, j.bootloader) +
		costText +
		"medewid must be released for at least 15 more minutes (medewictl release).\n"
}

// isTerminal reports whether f is a character device, as a terminal is.
func isTerminal(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

// costText is what a restore costs; the summary and the help share it.
const costText = `This resets the controller. The machine is away for about a minute
and comes back as after a power-on: it heats, and cold mode is lost.
All settings are overwritten with the image.
`

// confirm shows the summary and asks for the word "restore", both on the
// controlling terminal and in one write. It returns 0 for a yes.
func confirm(ctx context.Context, e env, sum string) int {
	t, err := e.tty()
	if err != nil {
		return fail(e.stderr, 2, "no terminal to ask on; a person runs this at a terminal, or pass --yes once the barista has said yes to this run")
	}
	defer func() { _ = t.Close() }()
	if _, err := fmt.Fprintf(t, "%sType %q to go on: ", sum, confirmWord); err != nil {
		return fail(e.stderr, 1, "write to the terminal: %v: nothing was sent", err)
	}
	answer := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(t).ReadString('\n')
		answer <- line
	}()
	select {
	case <-ctx.Done():
		return fail(e.stderr, 1, "interrupted: nothing was sent")
	case line := <-answer:
		if strings.TrimSpace(line) != confirmWord {
			return fail(e.stderr, 1, "not confirmed: nothing was sent")
		}
	}
	if ctx.Err() != nil { // an interrupt that came with the answer
		return fail(e.stderr, 1, "interrupted: nothing was sent")
	}
	return 0
}
