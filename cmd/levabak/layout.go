package main

import (
	"fmt"
	"io"
	"strconv"

	"github.com/thomasbach-dev/medewi/backup"
)

func layoutCmd(args []string, firmware string, stdout, stderr io.Writer) int {
	fs := subFlags("layout", stderr)
	format := addFormat(fs)
	if code, done := parse(fs, args, format, stderr); done {
		return code
	}
	var fws []string
	if len(fs.Args()) == 0 {
		fw := firmware
		if fw == "" {
			fw = "3.2"
		}
		fws = []string{fw}
	} else {
		bks, code := loadBackups(fs.Args(), false, stderr)
		if code != 0 {
			return code
		}
		seen := map[string]bool{}
		for i := range bks {
			if fw := fwOf(&bks[i], firmware); !seen[fw] {
				seen[fw] = true
				fws = append(fws, fw)
			}
		}
	}
	t := table{
		cols: []string{"firmware", "offset", "type", "scale", "name", "confidence", "evidence", "range", "range_source"},
		num:  map[string]bool{"scale": true},
	}
	for _, fw := range fws {
		l, ok := backup.LayoutFor(fw)
		if !ok {
			if fw == "" {
				return fail(stderr, 1, "no firmware known (not in the file name; use --firmware)")
			}
			return fail(stderr, 1, "no layout for firmware %s", fw)
		}
		row := func(offset string, e backup.Entry) {
			rng, src := l.RangeText(e)
			t.rows = append(t.rows, []string{
				l.Firmware, offset, e.Type,
				strconv.FormatFloat(e.Scale, 'f', -1, 64), e.Name, e.Confidence, e.Evidence, rng, src,
			})
		}
		// The state block has no fixed place: its entries come first,
		// with the offset inside the block.
		for _, e := range l.State.Entries {
			row(fmt.Sprintf("state+0x%02X", e.Offset), e)
		}
		for _, e := range l.Entries {
			row(hex4(e.Offset), e)
		}
		// The test tables come last, after the fixed entries.
		for _, tb := range l.Tables {
			for _, e := range tb.Entries {
				row(hex4(e.Offset), e)
			}
		}
	}
	if err := t.write(stdout, *format); err != nil {
		return fail(stderr, 1, "%v", err)
	}
	return 0
}
