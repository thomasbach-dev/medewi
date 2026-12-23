package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/pflag"
)

// subHelp is one subcommand's help page; the bare page lists the
// summaries. Touches says what the subcommand does to the machine
// (docs/cli-conventions.md, "Help pages").
type subHelp struct {
	name     string
	usage    string // after "usage: levacap "
	summary  string // one line
	notes    string
	touches  string
	examples []string // "  levacap ...  # what" lines
}

var subHelps = []subHelp{
	{
		name:    "conform",
		usage:   "conform [--addr HOST:PORT] [--max readonly|stream] [--yes]",
		summary: "Check the protocol model against the machine",
		notes: `conform runs the conformance suite against the machine: the read-only
checks, and with --max stream also the ones that turn the report stream
on and off. It asks first ("machine idle, nobody brewing?"); --yes
answers for a caller that already has the barista's yes. One line per
check: name, class, ok/skipped/not-run/failed. With $MEDEWI_XML_PATH
set, reports are decoded and checked too.`,
		touches: "reads the machine; --max stream also toggles the report stream",
		examples: []string{
			"  levacap conform                       # the read-only checks, after the prompt",
			"  levacap conform --max stream          # also the stream checks",
		},
	},
	{
		name: "capture",
		usage: "capture --out DIR [--notes TEXT] [--force] [--addr HOST:PORT]\n" +
			"         [--for SPAN] [--display-every SPAN [--display-for SPAN]]\n" +
			"       levacap capture --commands --out DIR [--notes TEXT] [--force]\n" +
			"         [--addr HOST:PORT]",
		summary: "Record the report stream (or the whitelist commands) into DIR",
		notes: `capture turns the report stream on and writes it into DIR as
log.jsonl and manifest.json (a fixture levalog and levasim read), until
an empty line on stdin, or EOF; "m" + Enter marks a moment. --for SPAN
stops it after SPAN, and the manifest notes say so: an empty line still
stops earlier, and EOF does not stop it, so stdin may be closed.
An Enter, an EOF or a --for stop ends alike: exit 0, log.jsonl and
manifest.json; a lost connection writes log.partial.jsonl (exit 1).
--display-every also samples the LCD mirror (MC@) this often, which
costs report samples meanwhile. --commands sends each whitelist command once
(MCh MC? MCu MCm MCb MCf) instead: the output holds the license key, so
it goes to private storage only (private/, never the repo). An existing
log.jsonl or manifest.json in DIR is not overwritten without --force.`,
		touches: "reads the machine; toggles the report stream, with --display-every\n" +
			"         also the LCD mirror (MC@); --commands toggles nothing",
		examples: []string{
			"  levacap capture --out captures/shot-2026-11-12 --notes 'one shot, 18 g'  # Enter to stop",
			"  levacap capture --out captures/menu --for 2min --display-every 10s  # stops after 2 min",
			"  levacap capture --commands --out private/commands-3.2  # each whitelist command once",
		},
	},
	{
		name:    "session-reset",
		usage:   "session-reset [--addr HOST:PORT]",
		summary: "Stop a report or display stream another client left on",
		notes: `session-reset sends "MC " (stop) only when the machine streams without a
banner, then waits for the banner to come back. On an idle machine it
sends nothing. It cannot see idle connections of other devices.`,
		touches: `stops the report and display stream ("MC "), only if one is on`,
		examples: []string{
			"  levacap session-reset                 # before a capture",
		},
	},
	{
		name:    "help-text",
		usage:   "help-text [--addr HOST:PORT]",
		summary: "Send MCh alone and print the firmware's help text",
		notes: `help-text sends MCh and nothing else, once the machine is ready, and
prints the reply on stdout: the firmware update runbook reads a new
firmware's help text before anything else is sent. The text is
vendor-authored: keep it out of the repo.`,
		touches: "reads the machine (MCh)",
		examples: []string{
			"  levacap help-text | less              # read it, do not save it in the repo",
		},
	},
}

// helpCommon closes every page: the target, exit codes and the rule of
// one client.
const helpCommon = `Only one client may talk to the machine. When medewid runs, release it
first: medewictl machine release makes medewid let go of the machine for
a while (see docs/deployment.md). Stream toggles are global machine state:
they act for every client.
Environment: --addr defaults to MEDEWI_MACHINE_ADDR; the report decode
spec comes from MEDEWI_XML_PATH.
Exit codes: 0 done; 1 the machine or a file failed, a check failed, or
it refused (a declined prompt, a capture already there); 2 wrong usage.`

func usage(w io.Writer) {
	var b strings.Builder
	b.WriteString("usage: levacap SUBCOMMAND [OPTIONS]\n\n" +
		"levacap talks to the machine on port 23 with the read-only commands only.\n\n")
	for _, h := range subHelps {
		fmt.Fprintf(&b, "  %-14s %s\n", h.name, h.summary)
	}
	b.WriteString("\nTouches:\n")
	for _, h := range subHelps {
		fmt.Fprintf(&b, "  %s: %s\n", h.name, strings.ReplaceAll(h.touches, "\n         ", "\n    "))
	}
	b.WriteString("\nlevacap SUBCOMMAND --help prints its usage, notes, flags and examples.\n\n" + helpCommon + "\n")
	_, _ = io.WriteString(w, b.String())
}

// subUsage prints the page of subcommand name.
func subUsage(w io.Writer, name string, fs *pflag.FlagSet) {
	for _, h := range subHelps {
		if h.name != name {
			continue
		}
		_, _ = fmt.Fprintf(w, "usage: levacap %s\n\n%s.\n\n%s\n\nFlags:\n", h.usage, h.summary, h.notes)
		fs.PrintDefaults()
		_, _ = fmt.Fprintf(w, "\nTouches: %s\n\nExamples:\n%s\n\n%s\n", h.touches, strings.Join(h.examples, "\n"), helpCommon)
		return
	}
}
