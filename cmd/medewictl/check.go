package main

import (
	"fmt"
	"net/http"

	"github.com/thomasbach-dev/medewi/apijson"
)

func init() {
	recordCommands["check"] = checkMain
}

// checkMain is check: what is not in order, each problem with its candidate
// fixes. It exits 1 when there are problems (or the daemon cannot be asked).
func checkMain(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "check", "", "check [--since T] [--format json]")
	c.formatFlag()
	since := c.fs.StringP("since", "s", "", "count shots from this time on (default: the last 14 days)")
	if code, done := c.parse(args, 0); done {
		return code
	}
	path := "/api/check"
	if c.fs.Changed("since") {
		t, err := timeOpt("since", *since, e.now())
		if err != nil {
			return usageErr(e, "%v", err)
		}
		path += "?since=" + t
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	var doc apijson.Check
	if code := c.call(http.MethodGet, path, nil, &doc); code != 0 {
		return code
	}
	switch {
	case c.asJSON():
		if code := c.emit(doc); code != 0 {
			return code
		}
	case len(doc.Problems) == 0:
		_, _ = fmt.Fprintln(e.stdout, "nothing to check: all in order")
	default:
		for _, p := range doc.Problems {
			for _, l := range renderProblem(p) {
				_, _ = fmt.Fprintln(e.stdout, l)
			}
		}
	}
	if len(doc.Problems) > 0 {
		return 1
	}
	return 0
}

// fixPad is the width of the label column in a batch-no-doses problem: the
// longest label plus one space.
const fixPad = 18

// renderProblem is a problem as a heading line, then indented fix lines.
func renderProblem(p apijson.Problem) []string {
	id := func(n *int64) int64 {
		if n == nil {
			return 0
		}
		return *n
	}
	batch := fmt.Sprintf("batch #%d (%s)", id(p.BatchID), p.CoffeeName)
	switch p.Kind {
	case "coffee-no-batch":
		return []string{
			fmt.Sprintf("coffee #%d (%s): no batch", id(p.CoffeeID), p.CoffeeName),
			fmt.Sprintf("  - you opened a package?  batch open %d", id(p.CoffeeID)),
		}
	case "batch-no-doses":
		b := id(p.BatchID)
		heading := p.Reason
		if heading == "" {
			heading = "no doses left"
		}
		lines := []string{batch + ": " + heading}
		// The server names shots only when the batch has one recipe.
		if len(p.ShotIDs) > 0 && p.RecipeID != nil {
			lines = append(lines,
				"  - shots from before the portioning have no recipe; linking",
				"    them does not change the doses:")
			for _, s := range p.ShotIDs {
				lines = append(lines, fmt.Sprintf("      brew move %d --to %d", s, *p.RecipeID))
			}
			if p.MoreShots > 0 {
				lines = append(lines, fmt.Sprintf("      ... and %d more", p.MoreShots))
			}
		}
		return append(lines,
			fmt.Sprintf("  - %-*sbatch correct %d --by=N", fixPad-2, "dose count off?", b),
			fmt.Sprintf("  - %-*sbatch finish %d", fixPad-2, "bag is empty?", b),
		)
	case "batch-unportioned":
		return []string{
			batch + ": opened but not portioned",
			fmt.Sprintf("  - counted the doses?  batch portion %d --grams-in G --basket TEXT --doses N", id(p.BatchID)),
		}
	case "batch-no-recipe":
		return []string{
			batch + ": no recipe",
			fmt.Sprintf("  - recipe add --batch %d --drink ID --temp C --grind TEXT --out G --profile ID", id(p.BatchID)),
		}
	case "shots-unlinked":
		lines := []string{plural(len(p.ShotIDs)+p.MoreShots, "shot", "shots") + " linked to no recipe"}
		// An unlinked shot has no suggestion, so --suggested cannot work.
		for _, s := range p.ShotIDs {
			lines = append(lines, fmt.Sprintf("  - brew move %d --to RECIPE   (recipe list shows the ids)", s))
		}
		if p.MoreShots > 0 {
			lines = append(lines, fmt.Sprintf("  ... and %d more", p.MoreShots))
		}
		return lines
	}
	fix := map[string]string{
		"spec-not-ok": "machine status",
		"apply-open":  "settings apply --status",
		"read-stale":  "machine read",
	}[p.Kind]
	heading := p.Reason
	if heading == "" {
		heading = p.Kind
	}
	lines := []string{heading}
	if fix != "" {
		lines = append(lines, "  - "+fix)
	}
	return lines
}
