package main

import (
	"fmt"
	"net/http"
	"net/url"

	"github.com/thomasbach-dev/medewi/apijson"
	"github.com/thomasbach-dev/medewi/backup"
)

func init() {
	recordCommands["settings"] = settingsMain
}

// settingsMain dispatches the settings group: show, backup and apply.
func settingsMain(cfg *config, args []string, e env) int {
	return recordMain("settings", cfg, args, e, map[string]func(*config, []string, env) int{
		"show": settingsShow, "backup": backupMain, "apply": applyMain,
	})
}

// settingsShow prints the machine's settings that an apply can set, read
// now by medewid, as the one JSON object apply --json takes. It takes no
// --format: the object is its output.
func settingsShow(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "settings", "show", "settings show [--path PREFIX]")
	prefix := c.fs.String("path", "", "only the settings whose path starts with PREFIX ('Profiles/')")
	if code, done := c.parse(args, 0); done {
		return code
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	path := "/api/settings"
	if *prefix != "" {
		path += "?path=" + url.QueryEscape(*prefix)
	}
	var out apijson.Settings
	if code := c.call(http.MethodGet, path, nil, &out); code != 0 {
		return code
	}
	vals := make([]backup.FormValue, len(out.Settings))
	for i, s := range out.Settings {
		vals[i] = backup.FormValue{Path: s.Path, Value: s.Value}
	}
	for _, n := range out.Notes {
		_, _ = fmt.Fprintf(e.stderr, "medewictl: %s\n", n)
	}
	if err := backup.WriteApplyForm(e.stdout, vals); err != nil {
		_, _ = fmt.Fprintf(e.stderr, "medewictl: %v\n", err)
		return 1
	}
	return 0
}
