package main

import "strings"

// moved maps the first word of a command that moved to where it is now.
var moved = map[string]string{
	"note":    "brew note",
	"brews":   "brew list",
	"power":   "machine power",
	"release": "machine release",
	"reclaim": "machine reclaim",
	"mark":    "machine mark",
	"backup":  "settings backup",
	"apply":   "settings apply",
}

// movedHint says where a retired command went: "NAME moved to: NEW". args
// are the words after the global options. A settings call that starts with
// an option is the old settings, now settings show.
func movedHint(args []string) (string, bool) {
	if len(args) == 0 {
		return "", false
	}
	if to, ok := moved[args[0]]; ok {
		return args[0] + " moved to: " + to, true
	}
	if args[0] == "settings" && len(args) > 1 && strings.HasPrefix(args[1], "-") && args[1] != "-h" && args[1] != "--help" {
		return "settings moved to: settings show", true
	}
	return "", false
}
