package main

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/sim"
)

// TestHelpText: help-text sends MCh and nothing else, and prints the
// reply alone on stdout.
func TestHelpText(t *testing.T) {
	s := startSim(t, sim.Config{Responses: map[string][]string{
		"MCh": {"MCh  help", "MCu  setup dump"},
		"MC?": {"XML=synthetic"},
	}})
	var out, errb bytes.Buffer
	code := run([]string{"help-text", "--addr", s.Addr().String()}, strings.NewReader(""), &out, &errb)
	if code != 0 {
		t.Fatalf("exit %d, stderr %s", code, errb.String())
	}
	if want := "MCh  help\nMCu  setup dump\n"; out.String() != want {
		t.Errorf("stdout %q, want %q", out.String(), want)
	}
	if got := s.Received(); !slices.Equal(got, []string{"MCh"}) {
		t.Errorf("sent %q, want only MCh", got)
	}
}

// TestHelpTextRetriesSwallowed: the machine can swallow the first command
// after the banner wait; help-text tries MCh again.
func TestHelpTextRetriesSwallowed(t *testing.T) {
	old := mcqSpacing
	mcqSpacing = 200 * time.Millisecond
	t.Cleanup(func() { mcqSpacing = old })
	addr := swallower(t, "MCh", "MCh  help")
	var out, errb bytes.Buffer
	if code := run([]string{"help-text", "--addr", addr}, strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("exit %d, stderr %s", code, errb.String())
	}
	if out.String() != "MCh  help\n" {
		t.Errorf("stdout %q", out.String())
	}
}

func TestHelpTextUsage(t *testing.T) {
	t.Setenv(envAddr, "")
	for _, args := range [][]string{{"help-text"}, {"help-text", "--addr", "x:23", "extra"}} {
		var out, errb bytes.Buffer
		if code := run(args, strings.NewReader(""), &out, &errb); code != 2 {
			t.Errorf("%q: exit %d, stderr %s", args, code, errb.String())
		}
	}
}
