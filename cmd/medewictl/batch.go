package main

import (
	"fmt"
	"net/http"
	"time"
)

func init() {
	recordCommands["batch"] = batchMain
}

type batchRec struct {
	ID          int64      `json:"id"`
	CoffeeID    int64      `json:"coffee_id"`
	CoffeeName  string     `json:"coffee_name"`
	OpenedOn    string     `json:"opened_on"`
	GramsIn     *float64   `json:"grams_in"`
	Basket      string     `json:"basket"`
	DosesFrozen *int       `json:"doses_frozen"`
	FrozenOn    *string    `json:"frozen_on"`
	PortionedAt *time.Time `json:"portioned_at"`
	Correction  int        `json:"correction"`
	FinishedAt  *time.Time `json:"finished_at"`
	DosesLeft   *int       `json:"doses_left"`
}

// batchBody is what PUT /api/batches/{id} takes: the whole record.
type batchBody struct {
	OpenedOn    string   `json:"opened_on"`
	GramsIn     *float64 `json:"grams_in"`
	Basket      string   `json:"basket"`
	Correction  int      `json:"correction"`
	DosesFrozen *int     `json:"doses_frozen"`
	FrozenOn    *string  `json:"frozen_on"`
}

type openBody struct {
	CoffeeID int64  `json:"coffee_id"`
	OpenedOn string `json:"opened_on"`
}

type portionBody struct {
	GramsIn  float64 `json:"grams_in"`
	Basket   string  `json:"basket"`
	Doses    int     `json:"doses"`
	FrozenOn string  `json:"frozen_on"`
}

func (b batchRec) body() batchBody {
	return batchBody{b.OpenedOn, b.GramsIn, b.Basket, b.Correction, b.DosesFrozen, b.FrozenOn}
}

func (b batchRec) line() string {
	var portion string
	if b.GramsIn != nil || b.PortionedAt != nil {
		var in string
		if b.GramsIn != nil {
			in = fmt.Sprintf("%.1f g in", *b.GramsIn)
		}
		portion = join(", ", in, b.Basket)
	} else {
		portion = "not portioned"
	}
	var frozen, left, finished string
	if b.FrozenOn != nil {
		frozen = "frozen " + *b.FrozenOn
	}
	if b.DosesLeft != nil {
		left = fmt.Sprintf("doses left: %d", *b.DosesLeft)
		var inner []string
		if b.DosesFrozen != nil {
			inner = append(inner, fmt.Sprintf("%d frozen", *b.DosesFrozen))
		}
		if b.Correction != 0 {
			inner = append(inner, fmt.Sprintf("%+d corrected", b.Correction))
		}
		if len(inner) > 0 {
			left += " (" + join(", ", inner...) + ")"
		}
	}
	if b.FinishedAt != nil {
		finished = "finished " + b.FinishedAt.In(time.Local).Format(time.DateOnly)
	}
	return fmt.Sprintf("#%d  %s", b.ID, join("  ", b.CoffeeName, "opened "+b.OpenedOn, portion, frozen, left, finished))
}

func batchMain(cfg *config, args []string, e env) int {
	return recordMain("batch", cfg, args, e, map[string]func(*config, []string, env) int{
		"list": batchList, "open": batchOpen, "portion": batchPortion, "set": batchSet,
		"correct": batchCorrect, "finish": batchFinish, "reopen": batchReopen,
	})
}

func batchList(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "batch", "list", "batch list [--all]")
	all := c.fs.Bool("all", false, "include finished batches")
	if code, done := c.parse(args, 0); done {
		return code
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	path, empty := "/api/batches", "no open batches"
	if *all {
		path, empty = "/api/batches?all=1", "no batches"
	}
	var bs []batchRec
	if code := c.listAll(path, &bs); code != 0 {
		return code
	}
	var lines []string
	for _, b := range bs {
		lines = append(lines, b.line())
	}
	return printList(e, empty, lines)
}

// dayArg reads a date option that must be a day (not "none").
func dayArg(flag, s string, now time.Time) (string, error) {
	d, err := dateArg(s, now)
	if err != nil {
		return "", fmt.Errorf("--%s: %w", flag, err)
	}
	if d == nil {
		return "", fmt.Errorf("--%s: want a date", flag)
	}
	return *d, nil
}

// postBatch POSTs body and prints the batch the daemon answers with.
func (c *recordCmd) postBatch(path string, body any) int {
	var r batchRec
	if code := apiCall(c.e, c.client, http.MethodPost, c.base+path, body, &r); code != 0 {
		return code
	}
	_, _ = fmt.Fprintln(c.e.stdout, r.line())
	return 0
}

func batchOpen(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "batch", "open", "batch open COFFEE_ID [--opened DATE]")
	opened := c.fs.String("opened", "today", "day the batch was opened")
	if code, done := c.parse(args, 1); done {
		return code
	}
	coffee, err := idArg(c.args[0])
	if err != nil {
		return usageErr(e, "%v", err)
	}
	day, err := dayArg("opened", *opened, e.now())
	if err != nil {
		return usageErr(e, "%v", err)
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	return c.postBatch("/api/batches", openBody{coffee, day})
}

func batchPortion(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "batch", "portion", "batch portion ID --grams-in G --basket TEXT --doses N [--frozen DATE]")
	grams := c.fs.Float64("grams-in", 0, "grams of beans in each dose")
	basket := c.fs.String("basket", "", "the basket, e.g. \"18 g VST\"")
	doses := c.fs.Int("doses", 0, "number of doses frozen")
	frozen := c.fs.String("frozen", "today", "day the doses were frozen")
	if code, done := c.parse(args, 1); done {
		return code
	}
	id, err := idArg(c.args[0])
	if err != nil {
		return usageErr(e, "%v", err)
	}
	for _, f := range []string{"grams-in", "basket", "doses"} {
		if !c.fs.Changed(f) {
			return usageErr(e, "batch portion needs --%s", f)
		}
	}
	day, err := dayArg("frozen", *frozen, e.now())
	if err != nil {
		return usageErr(e, "%v", err)
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	return c.postBatch(fmt.Sprintf("/api/batches/%d/portion", id),
		portionBody{*grams, *basket, *doses, day})
}

// putBatch reads batch id from the list of all batches, lets change edit its
// record and PUTs the whole of it.
func (c *recordCmd) putBatch(id int64, change func(*batchBody)) int {
	var bs []batchRec
	if code := c.listAll("/api/batches?all=1", &bs); code != 0 {
		return code
	}
	cur := findByID(bs, id, func(b batchRec) int64 { return b.ID })
	if cur == nil {
		return noRecord(c.e, "batch", id)
	}
	body := cur.body()
	change(&body)
	var r batchRec
	if code := apiCall(c.e, c.client, http.MethodPut, fmt.Sprintf("%s/api/batches/%d", c.base, id), body, &r); code != 0 {
		return code
	}
	_, _ = fmt.Fprintln(c.e.stdout, r.line())
	return 0
}

func batchSet(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "batch", "set", "batch set ID [--opened DATE] [--grams-in G] [--basket TEXT] [--doses N] [--frozen DATE]")
	opened := c.fs.String("opened", "", "day the batch was opened")
	grams := c.fs.Float64("grams-in", 0, "grams of beans in each dose")
	basket := c.fs.String("basket", "", "the basket")
	doses := c.fs.Int("doses", 0, "number of doses frozen")
	frozen := c.fs.String("frozen", "", "day the doses were frozen")
	if code, done := c.parse(args, 1); done {
		return code
	}
	id, err := idArg(c.args[0])
	if err != nil {
		return usageErr(e, "%v", err)
	}
	if !anyChanged(c.fs, "opened", "grams-in", "basket", "doses", "frozen") {
		return usageErr(e, "batch set needs at least one of --opened, --grams-in, --basket, --doses, --frozen")
	}
	var openedDay string
	if c.fs.Changed("opened") {
		if openedDay, err = dayArg("opened", *opened, e.now()); err != nil {
			return usageErr(e, "%v", err)
		}
	}
	var frozenDay *string
	if c.fs.Changed("frozen") {
		if frozenDay, err = dateArg(*frozen, e.now()); err != nil {
			return usageErr(e, "--frozen: %v", err)
		}
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	return c.putBatch(id, func(b *batchBody) {
		if c.fs.Changed("opened") {
			b.OpenedOn = openedDay
		}
		if c.fs.Changed("grams-in") {
			b.GramsIn = grams
		}
		if c.fs.Changed("basket") {
			b.Basket = *basket
		}
		if c.fs.Changed("doses") {
			b.DosesFrozen = doses
		}
		if c.fs.Changed("frozen") {
			b.FrozenOn = frozenDay
		}
	})
}

func batchCorrect(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "batch", "correct", "batch correct ID --by=N")
	by := c.fs.Int("by", 0, "add N (may be negative) to the correction")
	if code, done := c.parse(args, 1); done {
		return code
	}
	id, err := idArg(c.args[0])
	if err != nil {
		return usageErr(e, "%v", err)
	}
	if *by == 0 {
		return usageErr(e, "batch correct needs --by=N with N other than 0")
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	return c.putBatch(id, func(b *batchBody) { b.Correction += *by })
}

// batchFinish finishes the batch and tells what that cleared.
func batchFinish(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "batch", "finish", "batch finish ID")
	if code, done := c.parse(args, 1); done {
		return code
	}
	id, err := idArg(c.args[0])
	if err != nil {
		return usageErr(e, "%v", err)
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	var r struct {
		batchRec
		Cleared struct {
			Default bool `json:"default"`
			Next    bool `json:"next"`
		} `json:"cleared"`
	}
	if code := apiCall(e, c.client, http.MethodPost, fmt.Sprintf("%s/api/batches/%d/finish", c.base, id), nil, &r); code != 0 {
		return code
	}
	_, _ = fmt.Fprintln(e.stdout, r.line())
	if r.Cleared.Default {
		_, _ = fmt.Fprintln(e.stdout, "the default recipe is cleared; shots link to nothing until you set one")
	}
	if r.Cleared.Next {
		_, _ = fmt.Fprintln(e.stdout, "the next recipe is cleared")
	}
	return 0
}

func batchReopen(cfg *config, args []string, e env) int { return batchAction(cfg, args, e, "reopen") }

// batchAction is reopen: one POST on the batch, no body.
func batchAction(cfg *config, args []string, e env, action string) int {
	c := newAction(cfg, e, "batch", action, "batch "+action+" ID")
	if code, done := c.parse(args, 1); done {
		return code
	}
	id, err := idArg(c.args[0])
	if err != nil {
		return usageErr(e, "%v", err)
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	return c.postBatch(fmt.Sprintf("/api/batches/%d/%s", id, action), nil)
}
