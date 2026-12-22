package main

import (
	"bytes"
	"strings"
	"testing"
)

// TestSubcommandHelp: each subcommand's --help has its usage line, its
// summary, its flags, a Touches: line and examples of its own (#122).
func TestSubcommandHelp(t *testing.T) {
	t.Setenv(envAddr, "")
	for _, h := range subHelps {
		var out, errb bytes.Buffer
		if code := run([]string{h.name, "--help"}, strings.NewReader(""), &out, &errb); code != 0 {
			t.Errorf("%s --help: exit %d", h.name, code)
		}
		page := errb.String()
		if !strings.HasPrefix(page, "usage: levacap "+h.name+" ") {
			t.Errorf("%s --help does not start with its usage line:\n%s", h.name, page)
		}
		for _, w := range []string{h.summary, "\nTouches: ", "\nExamples:\n  levacap " + h.name, "--addr", "\nExit codes: ", "MEDEWI_MACHINE_ADDR"} {
			if !strings.Contains(page, w) {
				t.Errorf("%s --help lacks %q:\n%s", h.name, w, page)
			}
		}
		if len(h.examples) < 1 || len(h.examples) > 3 {
			t.Errorf("%s: %d examples, want 1 to 3", h.name, len(h.examples))
		}
	}
}

// TestUsagePage: the bare page lists each subcommand with its summary and
// what it touches, then exit codes and the environment, in one place.
func TestUsagePage(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{"--help"}, strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("exit %d", code)
	}
	page := out.String()
	for _, h := range subHelps {
		if !strings.Contains(page, "  "+h.name+" ") || !strings.Contains(page, h.summary) {
			t.Errorf("--help lacks %s or its summary %q", h.name, h.summary)
		}
	}
	for _, w := range []string{"Touches:", "Exit codes:", "MEDEWI_MACHINE_ADDR", "MEDEWI_XML_PATH", "levacap SUBCOMMAND --help", "medewictl machine release"} {
		if !strings.Contains(page, w) {
			t.Errorf("--help lacks %q:\n%s", w, page)
		}
	}
}

// TestHelpHidesEnvAddress: a page names the variable, never its value;
// without --addr every subcommand still dials the address from it (a
// closed port on loopback: no network).
func TestHelpHidesEnvAddress(t *testing.T) {
	const addr = "127.0.0.1:1"
	t.Setenv(envAddr, addr)
	for _, h := range subHelps {
		var out, errb bytes.Buffer
		run([]string{h.name, "--help"}, strings.NewReader(""), &out, &errb)
		if strings.Contains(errb.String(), addr) {
			t.Errorf("%s --help shows the address from the environment", h.name)
		}
	}
	t.Setenv(envXML, "")
	for _, args := range [][]string{
		{"conform", "--yes"}, {"capture", "--out", t.TempDir()}, {"session-reset"}, {"help-text"},
	} {
		var out, errb bytes.Buffer
		if code := run(args, strings.NewReader(""), &out, &errb); code != 1 || !strings.Contains(out.String()+errb.String(), addr) {
			t.Errorf("%q without --addr: exit %d, stdout %q, stderr %q; want 1 naming %s", args, code, out.String(), errb.String(), addr)
		}
	}
}

// TestHelpLineLength: help lines fit 80 columns; example and flag lines
// may run longer.
func TestHelpLineLength(t *testing.T) {
	var out, errb bytes.Buffer
	run([]string{"--help"}, strings.NewReader(""), &out, &errb)
	texts := []string{out.String()}
	for _, h := range subHelps {
		var o, e bytes.Buffer
		run([]string{h.name, "--help"}, strings.NewReader(""), &o, &e)
		texts = append(texts, e.String())
	}
	for _, text := range texts {
		for _, l := range strings.Split(text, "\n") {
			if strings.HasPrefix(l, "  levacap ") || strings.HasPrefix(l, "      --") {
				continue
			}
			if n := len([]rune(l)); n > 80 {
				t.Errorf("help line of %d columns: %q", n, l)
			}
		}
	}
}
