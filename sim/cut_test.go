package sim

import (
	"testing"
)

// A cut reply sends its first lines, then the rest once the test's gate
// closes; a command that arrives meanwhile is counted, as one sent into
// a running dump on the machine. The counter is the test's assertion.
func TestCutReply(t *testing.T) {
	gate := make(chan struct{})
	asked := map[string]int{}
	s := start(t, Config{
		Responses: map[string][]string{"MCu": {"one", "two", "three"}, "MCh": {"help"}},
		CutReply: func(cmd string) (int, <-chan struct{}) {
			asked[cmd]++
			if cmd == "MCu" && asked[cmd] == 1 {
				return 1, gate
			}
			return 0, nil
		},
	})
	c, r := dial(t, s)
	readLine(t, r, c)
	if _, err := c.Write([]byte("MCu\r\n")); err != nil {
		t.Fatal(err)
	}
	if got := readLine(t, r, c); got != "one\r\n" {
		t.Fatalf("got %q", got)
	}
	waitUntil(t, "the cut", func() bool { return s.CutPending() == 1 })
	if _, err := c.Write([]byte("MCh\r\n")); err != nil { // into the cut dump
		t.Fatal(err)
	}
	if got := readLine(t, r, c); got != "help\r\n" {
		t.Fatalf("got %q", got)
	}
	if n := s.IntoCut(); n != 1 {
		t.Errorf("IntoCut = %d, want 1", n)
	}
	close(gate)
	for _, want := range []string{"two\r\n", "three\r\n"} {
		if got := readLine(t, r, c); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	waitUntil(t, "the rest", func() bool { return s.CutPending() == 0 })
	if _, err := c.Write([]byte("MCu\r\n")); err != nil { // not cut, after the rest
		t.Fatal(err)
	}
	for _, want := range []string{"one\r\n", "two\r\n", "three\r\n"} {
		if got := readLine(t, r, c); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	if n := s.IntoCut(); n != 1 {
		t.Errorf("IntoCut = %d, want 1", n)
	}
}
