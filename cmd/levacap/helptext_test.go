package main

import (
	"bufio"
	"bytes"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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

// lateMachine sends idle banners and answers MCh with lines, the rest
// gap apart. The first reply starts delay after the command, later ones
// at once. into counts commands that arrive while a reply is running.
func lateMachine(t *testing.T, delay, gap time.Duration, lines []string) (addr string, into, got func() int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var nInto, nGot atomic.Int32
	var replying atomic.Bool
	done := make(chan struct{})
	t.Cleanup(func() { close(done); _ = ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		var wmu sync.Mutex
		write := func(s string) {
			wmu.Lock()
			defer wmu.Unlock()
			_, _ = c.Write([]byte(s + "\r\n"))
		}
		go func() {
			tick := time.NewTicker(30 * time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case <-done:
					return
				case <-tick.C:
					if !replying.Load() {
						write("$id: leva! 3.2")
					}
				}
			}
		}()
		sc := bufio.NewScanner(c)
		for sc.Scan() {
			if strings.TrimRight(sc.Text(), "\r") != "MCh" {
				continue
			}
			nGot.Add(1)
			if replying.Load() {
				nInto.Add(1)
				continue
			}
			replying.Store(true)
			wait := delay
			if nGot.Load() > 1 {
				wait = 10 * time.Millisecond
			}
			go func() {
				defer replying.Store(false)
				time.Sleep(wait)
				for i, l := range lines {
					if i > 0 {
						time.Sleep(gap)
					}
					write(l)
				}
			}()
		}
	}()
	return ln.Addr().String(), func() int { return int(nInto.Load()) }, func() int { return int(nGot.Load()) }
}

// TestHelpTextLateReply: a reply that starts after the first try's
// window is late, not swallowed. The retry must not go into it: it waits
// for silence first, then asks again and prints the whole text once.
func TestHelpTextLateReply(t *testing.T) {
	old := mcqSpacing
	mcqSpacing = 200 * time.Millisecond
	t.Cleanup(func() { mcqSpacing = old })
	lines := []string{"MCh  help", "MCu  setup dump", "MCm  eeprom", "MCr  reports"}
	addr, into, got := lateMachine(t, 300*time.Millisecond, 60*time.Millisecond, lines)
	var out, errb bytes.Buffer
	if code := run([]string{"help-text", "--addr", addr}, strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("exit %d, stderr %s", code, errb.String())
	}
	if n := into(); n != 0 {
		t.Errorf("%d MCh sent into a running reply", n)
	}
	if want := strings.Join(lines, "\n") + "\n"; out.String() != want {
		t.Errorf("stdout %q, want %q", out.String(), want)
	}
	if n := got(); n != 2 {
		t.Errorf("MCh received %d times, want 2 (the late reply is waited out, then asked again)", n)
	}
}
