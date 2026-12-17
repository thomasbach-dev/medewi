package main

import (
	"fmt"
	"slices"
	"strings"
)

func init() {
	recordCommands["completion"] = completionMain
}

// globalFlags are the options of every command (config.register); the first
// four take a value.
var (
	globalFlags     = []string{"--url", "--cert", "--key", "--ca", "--insecure"}
	globalWithValue = []string{"--url", "--cert", "--key", "--ca"}
)

const bashScript = `# medewictl completion for bash
_medewictl() {
    local IFS=$'\n'
    COMPREPLY=($(medewictl __complete "${COMP_WORDS[@]:1:COMP_CWORD}" 2>/dev/null))
}
complete -F _medewictl medewictl
`

const zshScript = `#compdef medewictl
# medewictl completion for zsh
_medewictl() {
    local -a candidates
    candidates=("${(@f)$(medewictl __complete "${(@)words[2,CURRENT]}" 2>/dev/null)}")
    (( ${#candidates} )) && compadd -a candidates
}
if [ "$funcstack[1]" = "_medewictl" ]; then
    _medewictl "$@"
else
    compdef _medewictl medewictl
fi
`

// completionMain is completion: print the script for a shell.
func completionMain(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "completion", "", "completion bash|zsh")
	if code, done := c.parse(args, -1); done {
		return code
	}
	if len(c.args) == 1 {
		switch c.args[0] {
		case "bash":
			_, _ = fmt.Fprint(e.stdout, bashScript)
			return 0
		case "zsh":
			_, _ = fmt.Fprint(e.stdout, zshScript)
			return 0
		}
	}
	return usageErr(e, "completion: want bash or zsh")
}

// completeMain is the hidden __complete: one candidate per line for the
// words typed so far, the last being the one being completed. It reads only
// the table, never the daemon.
func completeMain(args []string, e env) int {
	for _, w := range completionWords(args) {
		_, _ = fmt.Fprintln(e.stdout, w)
	}
	return 0
}

// completionWords returns the candidates for the last of args (the word being
// completed, "" when none): group names, the subcommands of a group, and the
// global options. Options of a subcommand and ids are not completed.
func completionWords(args []string) []string {
	cur := ""
	if len(args) > 0 {
		cur, args = args[len(args)-1], args[:len(args)-1]
	}
	var pos []string // words before cur that are not global options
	for i := 0; i < len(args); i++ {
		w := args[i]
		switch {
		case slices.Contains(globalWithValue, w):
			i++ // its value
		case strings.HasPrefix(w, "-") && len(pos) == 0:
			// --insecure, --url=VALUE
		default:
			pos = append(pos, w)
		}
	}
	if len(args) > 0 && slices.Contains(globalWithValue, args[len(args)-1]) {
		return nil // cur is the value of a global option
	}
	var all []string
	switch len(pos) {
	case 0:
		if strings.HasPrefix(cur, "-") {
			all = globalFlags
		} else {
			for _, g := range groups {
				all = append(all, g.Name)
			}
		}
	case 1:
		if pos[0] == "completion" {
			all = []string{"bash", "zsh", "--help"}
			break
		}
		for _, g := range groups {
			if g.Name != pos[0] {
				continue
			}
			for _, c := range g.Cmds {
				if c.Name != "" {
					all = append(all, c.Name)
				}
			}
			all = append(all, "--help")
		}
	}
	var out []string
	for _, w := range all {
		if strings.HasPrefix(w, cur) {
			out = append(out, w)
		}
	}
	return out
}
