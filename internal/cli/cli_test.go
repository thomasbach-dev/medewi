package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/pflag"
)

func TestFail(t *testing.T) {
	var b bytes.Buffer
	if code := Fail(&b, "levatool", 2, "bad %s", "flag"); code != 2 {
		t.Errorf("code = %d, want 2", code)
	}
	if got, want := b.String(), "levatool: bad flag\n"; got != want {
		t.Errorf("output %q, want %q", got, want)
	}
}

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		name     string
		args     []string
		code     int
		done     bool
		stderr   string
		usageRun bool
	}{
		{name: "ok", args: []string{"--n", "3", "rest"}},
		{name: "help", args: []string{"--help"}, done: true, usageRun: true},
		{
			name: "unknown flag", args: []string{"--bogus"}, code: 2, done: true,
			stderr: "levatool: unknown flag: --bogus\n", // no usage, only the error
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer
			usageRun := false
			var fs *pflag.FlagSet
			fs = NewFlagSet("sub", &stderr, func(got *pflag.FlagSet) { usageRun = got == fs })
			n := fs.Int("n", 0, "a number")
			code, done := Parse("levatool", fs, tc.args, &stderr)
			if code != tc.code || done != tc.done {
				t.Fatalf("Parse = %d, %v; want %d, %v", code, done, tc.code, tc.done)
			}
			if got := stderr.String(); got != tc.stderr {
				t.Errorf("stderr %q, want %q", got, tc.stderr)
			}
			if usageRun != tc.usageRun {
				t.Errorf("usage run %v, want %v", usageRun, tc.usageRun)
			}
			if !done && (*n != 3 || len(fs.Args()) != 1 || fs.Args()[0] != "rest") {
				t.Errorf("n=%d args=%q", *n, fs.Args())
			}
		})
	}
}

func TestEnv(t *testing.T) {
	t.Setenv("CLI_TEST_A", "")
	t.Setenv("CLI_TEST_B", "b")
	t.Setenv("CLI_TEST_C", "c")
	if got := Env("def", "CLI_TEST_A", "CLI_TEST_B", "CLI_TEST_C"); got != "b" {
		t.Errorf("first set wins: got %q, want b", got)
	}
	if got := Env("def", "CLI_TEST_A"); got != "def" {
		t.Errorf("empty counts as unset: got %q, want def", got)
	}
	if got := Env("def"); got != "def" {
		t.Errorf("no keys: got %q, want def", got)
	}
}

func TestIsTerminal(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "f"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if IsTerminal(f) {
		t.Error("a regular file is no terminal")
	}
	if IsTerminal(os.NewFile(^uintptr(0), "bad")) {
		t.Error("a file that cannot be stat'ed is no terminal")
	}
}
