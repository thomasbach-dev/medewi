package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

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

// helpText sends MCh up to mcqTries times, mcqSpacing apart, until a
// reply comes: like MC?, the machine can swallow the first command after
// the banner wait. A try that got no line is the only one repeated.
func helpText(ctx context.Context, c *leva.Conn) ([]string, error) {
	for range mcqTries {
		cctx, cancel := context.WithTimeout(ctx, cmdTimeout)
		lines, err := c.CommandOpts(cctx, "MCh", mcqSpacing, mcqIdleGap)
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
