// Package cli holds what the medewi commands share on the command line
// (docs/cli-conventions.md): messages prefixed with the program's name,
// flag parsing with its exit codes, defaults from the environment.
package cli

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/spf13/pflag"
)

// Fail writes "prog: " and the formatted message as one line to w and
// returns code, so a caller can end with return cli.Fail(...).
func Fail(w io.Writer, prog string, code int, format string, a ...any) int {
	_, _ = fmt.Fprintf(w, prog+": "+format+"\n", a...)
	return code
}

// NewFlagSet returns a flag set named name that reports parse errors to
// the caller (pflag.ContinueOnError), writes to stderr and runs usage,
// with the flag set, on --help.
func NewFlagSet(name string, stderr io.Writer, usage func(*pflag.FlagSet)) *pflag.FlagSet {
	fs := pflag.NewFlagSet(name, pflag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { usage(fs) }
	return fs
}

// Parse parses args into fs. done is true when the caller returns code:
// 0 after --help (fs's usage has run), 2 after a flag error, which it
// reports as a "prog: " line.
func Parse(prog string, fs *pflag.FlagSet, args []string, stderr io.Writer) (code int, done bool) {
	err := fs.Parse(args)
	switch {
	case err == nil:
		return 0, false
	case errors.Is(err, pflag.ErrHelp):
		return 0, true
	default:
		return Fail(stderr, prog, 2, "%v", err), true
	}
}

// Env returns the value of the first of keys that is set and not empty,
// else def.
func Env(def string, keys ...string) string {
	for _, k := range keys {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return def
}

// IsTerminal reports whether f is a terminal (a character device).
func IsTerminal(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}
