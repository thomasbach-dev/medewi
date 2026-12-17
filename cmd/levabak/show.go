package main

import (
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/thomasbach-dev/medewi/backup"
)

func showCmd(args []string, firmware string, stdout, stderr io.Writer) int {
	fs := subFlags("show", stderr)
	format := addFormat(fs)
	fs.Lookup("format").Usage = "text, jsonl, csv or apply"
	newest := addNewest(fs)
	eeprom := fs.Bool("eeprom", false, "list the EEPROM entries (needs the MCm file)")
	prefix := addPath(fs)
	fields := fs.String("fields", "", "only these columns, in this order (a,b,c)")
	hideUnset := fs.Bool("hide-unset", false, "leave out settings that are not set")
	if code, done := parse(fs, args, format, stderr, "apply"); done {
		return code
	}
	if *format == "apply" {
		switch {
		case *fields != "":
			return fail(stderr, 2, "--format apply prints paths and values only: it takes no --fields")
		case *eeprom:
			return fail(stderr, 2, "--format apply reads the EEPROM anyway: it takes no --eeprom")
		}
	}
	t := table{
		cols: []string{"src", "note", "line", "path", "label", "value", "number", "unit", "flag", "raw"},
		num:  map[string]bool{"line": true, "number": true},
	}
	if *eeprom {
		t = table{
			cols: []string{"src", "note", "offset", "type", "raw", "value", "name", "confidence", "flag"},
			num:  map[string]bool{"raw": true, "value": true},
		}
	}
	if *fields != "" { // a usage error: before the files are read
		if _, bad := t.pick(strings.Split(*fields, ",")); len(bad) > 0 {
			return fail(stderr, 2, "--fields: unknown columns %s (this output has: %s)", strings.Join(bad, ", "), strings.Join(t.cols, ", "))
		}
	}
	bks, code := loadBackups(fs.Args(), *newest, stderr)
	if code != 0 {
		return code
	}
	if *format == "apply" {
		return showApply(bks, firmware, *prefix, *hideUnset, stdout, stderr)
	}
	ls := &layouts{stderr: stderr, why: "its EEPROM entries are not known, so none are shown"}
	flagged := false
	eepromFlagged := false
	missing := 0 // backups without the file this show reads
	for i := range bks {
		b := &bks[i]
		if *eeprom {
			if b.MCm == nil {
				missing++
				warn(stderr, "%s: no MCm file: --eeprom reads the EEPROM from the MCm file (*.mcm.hex); give that file, or the directory that holds both", shortSrc(b.Src))
				continue
			}
			rows := eepromRows(b, fwOf(b, firmware), *prefix, *hideUnset, ls)
			for _, r := range rows {
				eepromFlagged = eepromFlagged || r[len(r)-1] != ""
			}
			t.rows = append(t.rows, rows...)
			continue
		}
		if b.MCu == nil {
			missing++
			warn(stderr, "%s: no MCu file: show lists the settings from the MCu file (*.mcu.txt); give that file, or use --eeprom for the EEPROM entries", shortSrc(b.Src))
			continue
		}
		if len(b.MCu.Regions) > 0 {
			warn(stderr, "%s: damaged (see levabak check): settings in lines %s may sit under wrong paths; flagged damaged",
				shortSrc(b.Src), spans(b.MCu.Regions))
		}
		bad := outOfRange(b, firmware)
		noted := false
		for _, s := range b.MCu.Settings {
			if s.Menu || !strings.HasPrefix(s.Path, *prefix) || *hideUnset && backup.IsUnset(s.Value) {
				continue
			}
			var number, unit string
			if n, u, ok := backup.SplitNumber(s.Value); ok {
				number, unit = jsonNumber(n), u
			}
			flag := ""
			if s.Damaged {
				flag, flagged = "damaged", true
			} else if bad[s.Path] != nil { // a damaged row's path may be wrong
				flag, flagged = flagOutOfRange, true
			}
			if s.Path == setpointPath && !noted {
				noted = true
				noteSetpoint(stderr, b, firmware)
			}
			t.rows = append(t.rows, []string{
				b.Src, b.Note, strconv.Itoa(s.Line), s.Path, s.Label, s.Value, number, unit, flag, s.Raw,
			})
		}
	}
	if missing == len(bks) {
		return 2 // no backup has the file to show; each warning said so
	}
	if *eeprom {
		t.textHide = map[string]bool{"flag": !eepromFlagged}
	} else {
		t.textHide = map[string]bool{"number": true, "unit": true, "flag": !flagged}
	}
	if *fields != "" {
		t, _ = t.pick(strings.Split(*fields, ","))
	}
	if err := t.write(stdout, *format); err != nil {
		return fail(stderr, 1, "%v", err)
	}
	if *prefix != "" && len(t.rows) == 0 {
		noMatch(stderr, *prefix)
	}
	return 0
}

// spans lists regions as "5-6, 9-10".
func spans(rs []backup.Region) string {
	var s []string
	for _, r := range rs {
		s = append(s, fmt.Sprintf("%d-%d", r.From, r.To))
	}
	return strings.Join(s, ", ")
}

// jsonNumber turns a SplitNumber number into valid JSON number syntax:
// no leading "+", no bare ".5" or "5.", no superfluous leading zeros.
// Anything still invalid prints as a string in jsonl.
func jsonNumber(n string) string {
	sign := ""
	if n != "" && (n[0] == '-' || n[0] == '+') {
		if n[0] == '-' {
			sign = "-"
		}
		n = n[1:]
	}
	n = strings.TrimSuffix(n, ".")
	n = strings.TrimLeft(n, "0")
	if n == "" || n[0] == '.' {
		n = "0" + n
	}
	return sign + n
}

// eepromRows lists the known EEPROM entries of b, which has an MCm.
func eepromRows(b *backup.Backup, fw, prefix string, hideUnset bool, ls *layouts) [][]string {
	l, ok := ls.get(fw)
	if !ok {
		return nil
	}
	var rows [][]string
	bad := outOfRange(b, fw)
	for _, e := range l.At(b.MCm.Image) {
		if !strings.HasPrefix(e.MCuPath, prefix) {
			continue
		}
		raw, v, ok := e.Decode(b.MCm.Image)
		if !ok || hideUnset && (math.IsNaN(v) || backup.IsUnset(e.Format(v))) {
			continue
		}
		flag := ""
		if e.MCuPath != "" && bad[e.MCuPath] != nil {
			flag = flagOutOfRange
		}
		rows = append(rows, []string{
			b.Src, b.Note, hex4(e.Offset), e.Type,
			strconv.FormatUint(uint64(raw), 10), e.Format(v), e.Name, e.Confidence, flag,
		})
	}
	return rows
}

// showApply prints the settings of one backup's EEPROM image that an
// apply can set, as the JSON object medewictl settings apply --json takes.
func showApply(bks []backup.Backup, firmware, prefix string, hideUnset bool, stdout, stderr io.Writer) int {
	if len(bks) != 1 {
		return fail(stderr, 2, "--format apply takes exactly one backup, found %d", len(bks))
	}
	b := &bks[0]
	if b.MCm == nil {
		return fail(stderr, 1, "%s: no MCm file: no EEPROM image to read", shortSrc(b.Src))
	}
	if len(b.MCm.Problems) > 0 {
		return fail(stderr, 1, "%s: the MCm dump is damaged (see levabak check)", shortSrc(b.MCmPath))
	}
	fw := fwOf(b, firmware)
	l, ok := backup.LayoutFor(fw)
	if !ok {
		if fw == "" {
			return fail(stderr, 1, "no firmware known (not in the file name; use --firmware): --format apply needs a layout")
		}
		return fail(stderr, 1, "no layout for firmware %s: --format apply needs one", fw)
	}
	if b.MCu == nil {
		warn(stderr, "%s: no MCu file: the settings come in the image's order, not the menu's", shortSrc(b.Src))
	}
	vals, notes := l.ApplyForm(b.MCu, b.MCm.Image, prefix)
	for _, n := range notes {
		warn(stderr, "%s", n)
	}
	if hideUnset {
		vals = slices.DeleteFunc(vals, func(v backup.FormValue) bool { return backup.IsUnset(v.Value) })
	}
	if err := backup.WriteApplyForm(stdout, vals); err != nil {
		return fail(stderr, 1, "%v", err)
	}
	if prefix != "" && len(vals) == 0 {
		noMatch(stderr, prefix)
	}
	return 0
}
