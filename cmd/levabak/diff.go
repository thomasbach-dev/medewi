package main

import (
	"encoding/hex"
	"fmt"
	"io"
	"strings"

	"github.com/thomasbach-dev/medewi/backup"
)

// Diff sections: the values of the section column and of --section.
const (
	secSetting = "setting"
	secEEPROM  = "eeprom"
)

// defaultLimit is the number of rows diff prints in text by default.
const defaultLimit = 50

// hexKeep is how many hex digits of a long run of changed bytes text
// prints; csv and jsonl print the whole run.
const hexKeep = 32

func diffCmd(args []string, firmware string, stdout, stderr io.Writer) int {
	fs := subFlags("diff", stderr)
	format := addFormat(fs)
	prefix := addPath(fs)
	section := fs.String("section", "", "keep only the rows of section S: setting or eeprom")
	limit := fs.Int("limit", defaultLimit, "text only: print at most N rows (0: all)")
	newestFlag := fs.Bool("newest", false, "compare the two newest complete backups, the older as A")
	if code, done := parse(fs, args, format, stderr); done {
		return code
	}
	switch *section {
	case "", secSetting, secEEPROM:
	default:
		return fail(stderr, 2, "unknown --section %q (setting or eeprom)", *section)
	}
	if *limit < 0 {
		return fail(stderr, 2, "--limit %d: give 0 (all rows) or more", *limit)
	}
	if fs.Changed("limit") && *format != "text" {
		return fail(stderr, 2, "--limit is for --format text; jsonl and csv print every row (use --section or --path to narrow them)")
	}
	newest := 0
	if *newestFlag {
		newest = 2
	}
	bks, tk, code := loadBackupsTaken(fs.Args(), newest, stderr)
	if code != 0 {
		return code
	}
	// Say which files came along from next to a file named alone, and
	// how to leave their section out.
	if len(tk.mcm) > 0 && *section != secSetting {
		warn(stderr, "took the MCm files next to them along (%s); --section setting compares the settings alone", shortList(tk.mcm))
	}
	if len(tk.mcu) > 0 && *section != secEEPROM {
		warn(stderr, "took the MCu files next to them along (%s); --section eeprom compares the EEPROM alone", shortList(tk.mcu))
	}
	if len(bks) != 2 {
		var found []string
		for _, b := range bks {
			found = append(found, "  "+shortSrc(b.Src)+" ("+kinds(b)+")")
		}
		hint := ""
		if len(bks) > 2 {
			hint = "\nlevabak diff --newest " + strings.Join(fs.Args(), " ") + " compares the two newest complete ones"
		}
		return fail(stderr, 2, "diff needs exactly two backups, found %d:\n%s%s", len(bks), strings.Join(found, "\n"), hint)
	}
	a, b := &bks[0], &bks[1]
	if (a.MCu == nil || b.MCu == nil) && (a.MCm == nil || b.MCm == nil) {
		return fail(stderr, 2, "nothing to compare: a has %s, b %s; give two backups that both have an MCu file or both an MCm file",
			onlyKind(*a), onlyKind(*b))
	}
	for _, x := range []*backup.Backup{a, b} {
		n := 0
		if x.MCu != nil {
			n += len(x.MCu.Problems)
		}
		if x.MCm != nil {
			n += len(x.MCm.Problems)
		}
		if n > 0 {
			warn(stderr, "%s: damaged, %s (see levabak check); diffing anyway", shortSrc(x.Src), count(n, "problem"))
		}
	}
	fw := fwOf(a, firmware)
	l, haveLayout := backup.LayoutFor(fw)
	changes := backup.Diff(a, b, l, haveLayout)
	// The layout only names EEPROM changes: warn about it only then.
	if a.MCm != nil && b.MCm != nil && *section != secSetting && hasSection(changes, secEEPROM) {
		if firmware == "" && a.Firmware != b.Firmware {
			warn(stderr, "firmware differs (%s, %s): using %s for the layout", a.Firmware, b.Firmware, a.Firmware)
		}
		if !haveLayout {
			warn(stderr, "%s: EEPROM changes are shown as raw bytes, without names", noLayout(fw))
		}
	}
	// The note only explains the row of PID 1/Setpoint: say it where the
	// row can be shown.
	if *section != secEEPROM && strings.HasPrefix(setpointPath, *prefix) {
		noteSetpoint(stderr, a, firmware)
		noteSetpoint(stderr, b, firmware)
	}
	// EEPROM rows carry B's offsets, also for a state block that moved.
	var entries []backup.Entry
	if haveLayout && b.MCm != nil {
		entries = l.At(b.MCm.Image)
	}
	t := table{cols: []string{"section", "key", "a", "b", "note"}}
	for _, c := range changes {
		if *section != "" && c.Section != *section || !keepChange(c, *prefix, entries) {
			continue
		}
		note := c.Note
		if c.Section == secSetting && c.Key == setpointPath && note == "" {
			note = setpointRowNote(a, b, firmware)
		}
		t.rows = append(t.rows, []string{c.Section, c.Key, c.A, c.B, note})
	}
	if len(t.rows) == 0 && *prefix != "" {
		noMatch(stderr, *prefix)
		return 0
	}
	sum := diffSummary(a, b, t.rows, *section, *prefix)
	if *format != "text" {
		if err := t.write(stdout, *format); err != nil {
			return fail(stderr, 1, "%v", err)
		}
		warn(stderr, "%s", sum)
		return 0
	}
	all := len(t.rows)
	if *limit > 0 && all > *limit {
		t.rows = t.rows[:*limit]
	}
	for _, r := range t.rows {
		if r[0] == secEEPROM {
			r[2], r[3] = shortHex(r[2]), shortHex(r[3])
		}
	}
	if err := t.write(stdout, *format); err != nil {
		return fail(stderr, 1, "%v", err)
	}
	_, _ = fmt.Fprintln(stdout, sum)
	if len(t.rows) < all {
		_, _ = fmt.Fprintf(stdout, "showing the first %d of %d rows: --limit 0 shows all; --section and --path narrow them\n", len(t.rows), all)
	}
	return 0
}

// diffSummary says per section how many rows differ, or why the section
// was not compared or not shown: "settings: 3 rows differ; EEPROM: not
// compared: b has no MCm file".
func diffSummary(a, b *backup.Backup, rows [][]string, section, prefix string) string {
	part := func(sec, name, kind string, has func(*backup.Backup) bool) string {
		switch {
		case section != "" && section != sec:
			return name + ": not shown (--section " + section + ")"
		case !has(a) && !has(b):
			return name + ": not compared: neither backup has an " + kind + " file"
		case !has(a):
			return name + ": not compared: a has no " + kind + " file"
		case !has(b):
			return name + ": not compared: b has no " + kind + " file"
		}
		n := 0
		for _, r := range rows {
			if r[0] == sec {
				n++
			}
		}
		switch n {
		case 0:
			return name + ": no differences"
		case 1:
			return name + ": 1 row differs"
		}
		return fmt.Sprintf("%s: %d rows differ", name, n)
	}
	s := part(secSetting, "settings", "MCu", func(x *backup.Backup) bool { return x.MCu != nil }) + "; " +
		part(secEEPROM, "EEPROM", "MCm", func(x *backup.Backup) bool { return x.MCm != nil })
	if prefix != "" {
		s += fmt.Sprintf(" (rows that match --path %q)", prefix)
	}
	return s
}

// hasSection reports whether a change of section sec is in cs.
func hasSection(cs []backup.Change, sec string) bool {
	for _, c := range cs {
		if c.Section == sec {
			return true
		}
	}
	return false
}

// shortHex shortens a long run of hex digits for text: its start, then
// "… (N bytes)". Anything else is returned as it is.
func shortHex(s string) string {
	if len(s) <= hexKeep+len("… (000 bytes)") {
		return s
	}
	if _, err := hex.DecodeString(s); err != nil {
		return s
	}
	return fmt.Sprintf("%s… (%d bytes)", s[:hexKeep], len(s)/2)
}

// keepChange applies --path: a setting row by its key, a section row
// ("<label>/") when either path is a prefix of the other, an EEPROM row by
// its layout entry's MCuPath (unknown byte runs and the row of a moved
// state block have none and are dropped). entries are those of B's image.
func keepChange(c backup.Change, prefix string, entries []backup.Entry) bool {
	if prefix == "" {
		return true
	}
	switch {
	case c.Section == secEEPROM:
		if c.Note == "state block moved" || strings.HasPrefix(c.Note, "in the state block") {
			return false
		}
		for _, e := range entries {
			if hex4(e.Offset) == c.Key {
				return strings.HasPrefix(e.MCuPath, prefix)
			}
		}
		return false
	case strings.HasPrefix(c.Note, "section only in "):
		return strings.HasPrefix(prefix, c.Key) || strings.HasPrefix(c.Key, prefix)
	}
	return strings.HasPrefix(c.Key, prefix)
}

// shortList is the paths shortened (shortSrc), comma-separated.
func shortList(paths []string) string {
	s := make([]string, len(paths))
	for i, p := range paths {
		s[i] = shortSrc(p)
	}
	return strings.Join(s, ", ")
}

// kinds says which dumps b holds.
func kinds(b backup.Backup) string {
	switch {
	case b.MCu != nil && b.MCm != nil:
		return "MCu+MCm"
	case b.MCu != nil:
		return "MCu only"
	}
	return "MCm only"
}

// onlyKind says which one file b has: "only an MCu file".
func onlyKind(b backup.Backup) string {
	if b.MCu != nil {
		return "only an MCu file"
	}
	return "only an MCm file"
}
