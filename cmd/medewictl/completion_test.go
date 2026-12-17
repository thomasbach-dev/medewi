package main

import (
	"bytes"
	"slices"
	"strings"
	"testing"
)

func TestCompletionWords(t *testing.T) {
	var names []string
	for _, g := range groups {
		names = append(names, g.Name)
	}
	if got := completionWords(nil); !slices.Equal(got, names) {
		t.Errorf("nil: got %v, want %v", got, names)
	}
	if got := completionWords([]string{""}); !slices.Equal(got, names) {
		t.Errorf("empty word: got %v", got)
	}
	if got := completionWords([]string{"ba"}); !slices.Equal(got, []string{"batch"}) {
		t.Errorf("ba: got %v", got)
	}
	got := completionWords([]string{"batch", ""})
	for _, w := range []string{"open", "portion", "finish", "--help"} {
		if !slices.Contains(got, w) {
			t.Errorf("batch: %q missing from %v", w, got)
		}
	}
	if slices.Contains(got, "") {
		t.Errorf("batch: empty candidate in %v", got)
	}
	if got := completionWords([]string{"batch", "po"}); !slices.Equal(got, []string{"portion"}) {
		t.Errorf("batch po: got %v", got)
	}
	if got := completionWords([]string{"nosuch", ""}); len(got) != 0 {
		t.Errorf("unknown group: got %v", got)
	}
	if got := completionWords([]string{"--"}); !slices.Equal(got, []string{"--url", "--cert", "--key", "--ca", "--insecure"}) {
		t.Errorf("--: got %v", got)
	}
	if got := completionWords([]string{"--url", "https://x", "batch", ""}); !slices.Contains(got, "open") {
		t.Errorf("after --url VALUE: got %v", got)
	}
	if got := completionWords([]string{"--insecure", "batch", ""}); !slices.Contains(got, "open") {
		t.Errorf("after --insecure: got %v", got)
	}
	if got := completionWords([]string{"--url", ""}); len(got) != 0 {
		t.Errorf("a value of --url: got %v", got)
	}
	if got := completionWords([]string{"--url=x", "ba"}); !slices.Equal(got, []string{"batch"}) {
		t.Errorf("--url=x ba: got %v", got)
	}
	if got := completionWords([]string{"completion", ""}); !slices.Equal(got, []string{"bash", "zsh", "--help"}) {
		t.Errorf("completion: got %v", got)
	}
	if got := completionWords([]string{"batch", "open", ""}); len(got) != 0 {
		t.Errorf("past the subcommand: got %v", got)
	}
}

func TestCompletionScripts(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{"completion", "zsh"}, &out, &errb); code != 0 {
		t.Fatalf("zsh: exit %d, %q", code, errb.String())
	}
	if !strings.HasPrefix(out.String(), "#compdef medewictl\n") || !strings.Contains(out.String(), "__complete") {
		t.Errorf("zsh script: %q", out.String())
	}
	if !strings.Contains(out.String(), "(( ${#candidates} )) && compadd -a candidates") {
		t.Errorf("zsh script offers an empty candidate when nothing matches: %q", out.String())
	}
	out.Reset()
	if code := run([]string{"completion", "bash"}, &out, &errb); code != 0 {
		t.Fatalf("bash: exit %d", code)
	}
	if !strings.Contains(out.String(), "complete -F") || !strings.Contains(out.String(), "__complete") {
		t.Errorf("bash script: %q", out.String())
	}
	for _, args := range [][]string{{"completion", "fish"}, {"completion"}} {
		out.Reset()
		errb.Reset()
		if code := run(args, &out, &errb); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
		if !strings.Contains(errb.String(), "medewictl: completion: want bash or zsh") {
			t.Errorf("%v: stderr %q", args, errb.String())
		}
		if out.Len() != 0 {
			t.Errorf("%v: stdout %q", args, out.String())
		}
	}
}

func TestHiddenCompleteCommand(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{"__complete", "batch", "po"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d, %q", code, errb.String())
	}
	if out.String() != "portion\n" {
		t.Errorf("got %q", out.String())
	}
	out.Reset()
	errb.Reset()
	run([]string{"--help"}, &out, &errb)
	run(nil, &out, &errb)
	if strings.Contains(out.String()+errb.String(), "__complete") {
		t.Error("__complete shown in help")
	}
}
