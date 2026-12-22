package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/thomasbach-dev/medewi/internal/cli"
	"github.com/thomasbach-dev/medewi/leva"
)

// runHelpText sends MCh and nothing else, once the machine is ready, and
// prints the reply on stdout: the firmware update runbook reads a new
// firmware's help text before anything else is sent (#166). The text is
// vendor-authored: it goes to stdout only, never to a file here.
func runHelpText(args []string, stdout, stderr io.Writer) int {
	fs, addr := newFlagSet("help-text", stderr)
	if code, done := cli.Parse("levacap", fs, args, stderr); done {
		return code
	}
	if *addr == "" {
		*addr = os.Getenv(envAddr) // after parsing: help shows no address
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "levacap: help-text takes no arguments, got %q\n", fs.Args())
		return 2
	}
	if *addr == "" {
		_, _ = fmt.Fprintf(stderr, "levacap: no target: set $%s or pass --addr\n", envAddr)
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	// leva.Dial refuses the bootloader port 2323 before connecting.
	c, err := leva.Dial(ctx, *addr, dialOpts...)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "levacap: %v\n", err)
		return 1
	}
	defer func() { _ = c.Close() }()

	received, removeRX := watchRX(c)
	defer removeRX()
	if err := waitBanner(ctx, c, received); err != nil {
		_, _ = fmt.Fprintf(stderr, "levacap: %v\n", err)
		return 1
	}
	lines, err := helpText(ctx, c)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "levacap: MCh: %v\n", err)
		return 1
	}
	for _, l := range lines {
		if _, err := fmt.Fprintln(stdout, l); err != nil {
			_, _ = fmt.Fprintf(stderr, "levacap: %v\n", err)
			return 1
		}
	}
	return 0
}

// helpIdleGap ends the help text: a pause this long after a line. The
// text is many lines, and a cut-off one would read as a missing command
// in the firmware runbook (shrunk in tests).
var helpIdleGap = time.Second

// helpText sends MCh up to mcqTries times until a reply comes: like MC?,
// the machine can swallow the first command after the banner wait. A try
// that got no line within mcqSpacing may still be answered late, so the
// next try first waits for mcqSpacing of silence, discarding a late
// reply: a command sent into a running reply restarted the controller
// once.
func helpText(ctx context.Context, c *leva.Conn) ([]string, error) {
	for i := range mcqTries {
		if i > 0 {
			if err := c.WaitQuiet(ctx, mcqSpacing); err != nil {
				return nil, err
			}
		}
		cctx, cancel := context.WithTimeout(ctx, cmdTimeout)
		lines, err := c.CommandOpts(cctx, "MCh", mcqSpacing, helpIdleGap)
		cancel()
		if err != nil {
			return nil, err
		}
		if len(lines) > 0 {
			return lines, nil
		}
	}
	return nil, fmt.Errorf("no reply after %d tries", mcqTries)
}
