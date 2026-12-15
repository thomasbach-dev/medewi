package main

import (
	"fmt"
	"io"
	"strconv"

	"github.com/thomasbach-dev/medewi/backup"
)

func checkCmd(args []string, firmware string, stdout, stderr io.Writer) int {
	fs := subFlags("check", stderr)
	format := addFormat(fs)
	newest := addNewest(fs)
	if code, done := parse(fs, args, format, stderr); done {
		return code
	}
	bks, code := loadBackups(fs.Args(), *newest, stderr)
	if code != 0 {
		return code
	}
	t := table{cols: []string{"src", "note", "line", "kind", "problem"}, num: map[string]bool{"line": true}}
	var verdicts []string
	// In text the verdict lines say what was not checked; jsonl and csv
	// have none, so they get warnings.
	text := *format == "text"
	ls := &layouts{stderr: stderr, why: "the settings were not checked against the EEPROM"}
	if text {
		ls.stderr = io.Discard
	}
	bad := false
	for i := range bks {
		b := &bks[i]
		var notChecked string
		switch {
		case b.MCu == nil:
			notChecked = "settings not checked: no MCu file"
			if !text {
				warn(stderr, "%s: no MCu file: the settings were not checked", shortSrc(b.Src))
			}
		case b.MCm == nil:
			notChecked = "EEPROM not checked: no MCm file"
			if !text {
				warn(stderr, "%s: no MCm file: the EEPROM was not checked", shortSrc(b.Src))
			}
		}
		var l backup.Layout
		haveLayout := false
		if b.MCu != nil && b.MCm != nil {
			fw := fwOf(b, firmware)
			if l, haveLayout = ls.get(fw); !haveLayout {
				notChecked = "not checked against each other: " + noLayout(fw)
			}
		}
		warnOutOfRange(stderr, b, firmware)
		probs := b.Problems(l, haveLayout)
		for _, p := range probs {
			line := ""
			if p.Line > 0 {
				line = strconv.Itoa(p.Line)
			}
			t.rows = append(t.rows, []string{problemSrc(b, p.Kind), b.Note, line, string(p.Kind), p.Text})
		}
		var regions []backup.Region
		if b.MCu != nil {
			regions = b.MCu.Regions
		}
		for _, r := range regions {
			t.rows = append(t.rows, []string{b.Src, b.Note, strconv.Itoa(r.From), string(backup.KindMCu), regionText(r)})
		}
		src := shortSrc(b.Src)
		var v string
		switch {
		case len(probs) > 0:
			bad = true
			v = fmt.Sprintf("%s: damaged, %s", src, count(len(probs), "problem"))
			if len(regions) > 0 {
				v += fmt.Sprintf(", %s (lines %s)", count(len(regions), "damaged region"), spans(regions))
			}
		case notChecked == "":
			v = src + ": ok"
		case b.MCu == nil:
			v = src + ": EEPROM ok"
		case b.MCm == nil:
			v = src + ": settings ok"
		default:
			v = src + ": settings ok, EEPROM ok"
		}
		if notChecked != "" {
			v += "; " + notChecked
		}
		verdicts = append(verdicts, v)
	}
	if err := t.write(stdout, *format); err != nil {
		return fail(stderr, 1, "%v", err)
	}
	if *format == "text" {
		for _, v := range verdicts {
			_, _ = fmt.Fprintln(stdout, v)
		}
	}
	if bad {
		return 1
	}
	return 0
}

// problemSrc is the file a problem of kind k is in: the MCm file for an
// mcm problem, the MCu file for an mcu one, and the backup's src (the MCu
// file of a pair) for a contradiction between the two.
func problemSrc(b *backup.Backup, k backup.Kind) string {
	switch {
	case k == backup.KindMCm && b.MCmPath != "":
		return b.MCmPath
	case k == backup.KindMCu && b.MCuPath != "":
		return b.MCuPath
	}
	return b.Src
}

// count is "1 problem", "2 problems".
func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// regionText is the problem text of a damaged-region row.
func regionText(r backup.Region) string {
	in := ""
	if r.Section != "" {
		in = ", starting in section " + r.Section
	}
	return fmt.Sprintf("damaged region: lines %d-%d%s; lines may be lost here and the settings in it may sit under wrong paths", r.From, r.To, in)
}
