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

// TestHelpHidesEnvAddress: a page names the variable, never its value.
func TestHelpHidesEnvAddress(t *testing.T) {
	t.Setenv(envAddr, "private.example:23")
	for _, h := range subHelps {
		var out, errb bytes.Buffer
		run([]string{h.name, "--help"}, strings.NewReader(""), &out, &errb)
		if strings.Contains(errb.String(), "private.example") {
			t.Errorf("%s --help shows the address from the environment", h.name)
		}
	}
	// The address still comes from the environment when --addr is not given.
	var out, errb bytes.Buffer
	if code := run([]string{"help-text"}, strings.NewReader(""), &out, &errb); code != 1 || !strings.Contains(errb.String(), "private.example") {
		t.Errorf("help-text without --addr: exit %d, %q", code, errb.String())
	}
}
