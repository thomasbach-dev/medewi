package main

import (
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/thomasbach-dev/medewi/backup"
)

func showCmd(args []string, firmware string, stdout, stderr io.Writer) int {
	fs := subFlags("show", stderr)
	format := addFormat(fs)
	newest := addNewest(fs)
	eeprom := fs.Bool("eeprom", false, "list the EEPROM entries (needs the MCm file)")
	prefix := addPath(fs)
	fields := fs.String("fields", "", "only these columns, in this order (a,b,c)")
	hideUnset := fs.Bool("hide-unset", false, "leave out settings that are not set")
	if code, done := parse(fs, args, format, stderr); done {
		return code
	}
	bks, code := loadBackups(fs.Args(), *newest, stderr)
	if code != 0 {
		return code
	}
	t := table{
		cols: []string{"src", "note", "line", "path", "label", "value", "number", "unit", "flag", "raw"},
		num:  map[string]bool{"line": true, "number": true},
	}
	if *eeprom {
		t = table{
			cols: []string{"src", "note", "offset", "type", "raw", "value", "name", "confidence"},
			num:  map[string]bool{"raw": true, "value": true},
		}
	}
	ls := &layouts{stderr: stderr, why: "its EEPROM entries are not known, so none are shown"}
	flagged := false
	missing := 0 // backups without the file this show reads
	for i := range bks {
		b := &bks[i]
		if *eeprom {
			if b.MCm == nil {
				missing++
				warn(stderr, "%s: no MCm file: --eeprom reads the EEPROM from the MCm file (*.mcm.hex); give that file, or the directory that holds both", shortSrc(b.Src))
				continue
			}
			t.rows = append(t.rows, eepromRows(b, fwOf(b, firmware), *prefix, *hideUnset, ls)...)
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
			}
			t.rows = append(t.rows, []string{
				b.Src, b.Note, strconv.Itoa(s.Line), s.Path, s.Label, s.Value, number, unit, flag, s.Raw,
			})
		}
	}
	if missing == len(bks) {
		return 2 // no backup has the file to show; each warning said so
	}
	if !*eeprom {
		t.textHide = map[string]bool{"number": true, "unit": true, "flag": !flagged}
	}
	if *fields != "" {
		var bad []string
		if t, bad = t.pick(strings.Split(*fields, ",")); len(bad) > 0 {
			return fail(stderr, 2, "--fields: unknown columns %s (this output has: %s)", strings.Join(bad, ", "), strings.Join(t.cols, ", "))
		}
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
	for _, e := range l.At(b.MCm.Image) {
		if !strings.HasPrefix(e.MCuPath, prefix) {
			continue
		}
		raw, v, ok := e.Decode(b.MCm.Image)
		if !ok || hideUnset && (math.IsNaN(v) || backup.IsUnset(e.Format(v))) {
			continue
		}
		rows = append(rows, []string{
			b.Src, b.Note, hex4(e.Offset), e.Type,
			strconv.FormatUint(uint64(raw), 10), e.Format(v), e.Name, e.Confidence,
		})
	}
	return rows
}
