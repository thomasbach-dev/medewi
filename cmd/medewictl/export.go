package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
)

func init() {
	recordCommands["export"] = exportMain
}

// exportMain writes the daemon's export document, indented, to stdout or
// to a file.
func exportMain(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "export", "",
		"export [--coffee ID | --batch ID | --recipe ID] [--since T] [--until T] [--curve] [--output FILE]")
	ids := map[string]*int64{
		"coffee": c.fs.Int64("coffee", 0, "only this coffee, with all its batches"),
		"batch":  c.fs.Int64("batch", 0, "only this batch"),
		"recipe": c.fs.Int64("recipe", 0, "only this recipe"),
	}
	since := c.fs.StringP("since", "s", "", "only shots from this time on (inclusive)")
	until := c.fs.StringP("until", "u", "", "only shots that started before this time (exclusive)")
	curve := c.fs.Bool("curve", false, "with every shot's curve")
	output := c.fs.StringP("output", "o", "", "write to this file instead of stdout")
	if code, done := c.parse(args, 0); done {
		return code
	}
	q := url.Values{}
	for _, name := range []string{"coffee", "batch", "recipe"} {
		if !c.fs.Changed(name) {
			continue
		}
		if len(q) > 0 {
			return usageErr(e, "give only one of --coffee, --batch and --recipe")
		}
		if *ids[name] <= 0 {
			return usageErr(e, "--%s: want a positive number", name)
		}
		q.Set(name, strconv.FormatInt(*ids[name], 10))
	}
	for _, o := range []struct{ name, val string }{{"since", *since}, {"until", *until}} {
		if !c.fs.Changed(o.name) {
			continue
		}
		t, err := timeOpt(o.name, o.val, e.now())
		if err != nil {
			return usageErr(e, "%v", err)
		}
		q.Set(o.name, t)
	}
	if *curve {
		q.Set("curve", "1")
	}
	if c.fs.Changed("output") && *output == "" {
		return usageErr(e, "--output: want a file name")
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	path := "/api/export"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var raw json.RawMessage
	if code := c.listAll(path, &raw); code != 0 {
		return code
	}
	var doc bytes.Buffer
	if err := json.Indent(&doc, raw, "", "  "); err != nil {
		_, _ = fmt.Fprintf(e.stderr, "medewictl: the daemon's answer is no JSON: %v\n", err)
		return 1
	}
	doc.WriteByte('\n')
	if *output == "" {
		_, _ = e.stdout.Write(doc.Bytes())
		return 0
	}
	if err := writeAtomic(*output, doc.Bytes()); err != nil {
		_, _ = fmt.Fprintf(e.stderr, "medewictl: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintf(e.stdout, "wrote %s\n", *output)
	return 0
}
