package main

import (
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/thomasbach-dev/medewi/systime"
)

func init() {
	recordCommands["brews"] = brewsList
	recordCommands["brew"] = brewMain
}

// maxBrews is the most brews the daemon lists in one answer.
const maxBrews = 500

type brewRecipeRec struct {
	RecipeID   int64  `json:"recipe_id"`
	VersionSeq int    `json:"version_seq"`
	CoffeeName string `json:"coffee_name"`
	DrinkName  string `json:"drink_name"`
	// BatchGramsInG is the grams in of the recipe's batch; nil without.
	BatchGramsInG *float64 `json:"batch_grams_in_g"`
}

type reportedRec struct {
	Label       string   `json:"label"`
	SetpointC   *float64 `json:"setpoint_c"`
	ProfileID   *int64   `json:"profile_id"`
	ProfileName string   `json:"profile_name"`
}

type deviationRec struct {
	Profile     string `json:"profile"`
	Temperature string `json:"temperature"`
	Says        struct {
		ProfileID    *int64   `json:"profile_id"`
		ProfileName  string   `json:"profile_name"`
		ProfileLabel string   `json:"profile_label"`
		TemperatureC float64  `json:"temperature_c"`
		Dose         string   `json:"dose"`
		DoseVolumeML *float64 `json:"dose_volume_ml"`
	} `json:"says"`
}

type suggestionRec struct {
	RecipeID   int64  `json:"recipe_id"`
	CoffeeName string `json:"coffee_name"`
	DrinkName  string `json:"drink_name"`
}

type brewRec struct {
	ID         int64          `json:"id"`
	StartedAt  time.Time      `json:"started_at"`
	Kind       string         `json:"kind"`
	DurationS  float64        `json:"duration_s"`
	VolumeML   *float64       `json:"volume_ml"`
	Notes      string         `json:"notes"`
	Link       string         `json:"link"`
	Recipe     *brewRecipeRec `json:"recipe"`
	Reported   reportedRec    `json:"reported"`
	GramsInG   *float64       `json:"grams_in_g"`
	GramsOutG  *float64       `json:"grams_out_g"`
	Deviation  *deviationRec  `json:"deviation"`
	Suggestion *suggestionRec `json:"suggestion"`
}

// weights is "18.2 g in  44 g out (1:2.4)", or only the weight that is set.
// The ratio is grams out per gram in: the brew's own grams in, else the
// batch's. Without grams out there is none.
func (b brewRec) weights() string {
	var in, out, ratio string
	if b.GramsInG != nil {
		in = fmt.Sprintf("%.1f g in", *b.GramsInG)
	}
	if b.GramsOutG != nil {
		out = num(*b.GramsOutG) + " g out"
	}
	base := b.GramsInG
	if base == nil && b.Recipe != nil {
		base = b.Recipe.BatchGramsInG
	}
	if base != nil && b.GramsOutG != nil {
		ratio = fmt.Sprintf(" (1:%.1f)", *b.GramsOutG / *base)
	}
	return join("  ", in, out) + ratio
}

// ranWith says in what the brew differs from its recipe; "" when it does not.
func (b brewRec) ranWith() string {
	d := b.Deviation
	if d == nil {
		return ""
	}
	prof, temp := d.Profile == "differs", d.Temperature == "differs" && b.Reported.SetpointC != nil
	recipeProfile := fmt.Sprintf("%q", d.Says.ProfileName)
	if d.Says.ProfileName == "" {
		recipeProfile = "no profile"
	}
	label := b.Reported.Label
	if label == "" {
		label = b.Reported.ProfileName
	}
	if label == "" {
		label = "no profile"
	}
	// The same label on both sides: the profile ids tell them apart.
	if prof && b.Reported.Label != "" && b.Reported.Label == d.Says.ProfileLabel {
		if id := b.Reported.ProfileID; id != nil {
			label += fmt.Sprintf(" (profile #%d)", *id)
		}
		if id := d.Says.ProfileID; id != nil {
			recipeProfile += fmt.Sprintf(" (profile #%d)", *id)
		}
	}
	switch {
	case prof && temp:
		return fmt.Sprintf("ran with %s at %.1f °C; the recipe says %s at %.1f °C", label, *b.Reported.SetpointC, recipeProfile, d.Says.TemperatureC)
	case prof:
		return fmt.Sprintf("ran with %s; the recipe says %s", label, recipeProfile)
	case temp:
		return fmt.Sprintf("ran at %.1f °C; the recipe says %.1f °C", *b.Reported.SetpointC, d.Says.TemperatureC)
	}
	return ""
}

// doseLine is the linked version's dose and dose volume, shown next to the
// brew's volume; "" when it has neither.
func (b brewRec) doseLine() string {
	d := b.Deviation
	if d == nil {
		return ""
	}
	var vol string
	if v := d.Says.DoseVolumeML; v != nil {
		vol = num(*v) + " ml"
	}
	if s := join(" ", d.Says.Dose, vol); s != "" {
		return "dose: " + s
	}
	return ""
}

// reportedLine is what the brew reported when it opened.
func (b brewRec) reportedLine() string {
	r := b.Reported
	var parts []string
	if r.Label != "" {
		parts = append(parts, r.Label)
	}
	if r.SetpointC != nil {
		at := fmt.Sprintf("%.1f °C", *r.SetpointC)
		if r.Label != "" {
			at = "at " + at
		}
		parts = append(parts, at)
	}
	if r.ProfileID != nil {
		parts = append(parts, fmt.Sprintf("(profile #%d %q)", *r.ProfileID, r.ProfileName))
	}
	if len(parts) == 0 {
		return "reported: nothing"
	}
	return "reported: " + strings.Join(parts, " ")
}

func sameDay(a, b time.Time) bool {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd
}

// lines are the brew's lines as brews prints them; today decides whether
// the date goes before the time.
func (b brewRec) lines(today time.Time) string {
	st := b.StartedAt.In(time.Local)
	at := st.Format("15:04")
	if !sameDay(st, today.In(time.Local)) {
		at = st.Format("2006-01-02 15:04")
	}
	vol := "? ml"
	if b.VolumeML != nil {
		vol = fmt.Sprintf("%.0f ml", *b.VolumeML)
	}
	var recipe, link string
	switch {
	case b.Recipe != nil:
		recipe = fmt.Sprintf("%s / %s v%d", b.Recipe.CoffeeName, b.Recipe.DrinkName, b.Recipe.VersionSeq)
		if b.Link != "" {
			link = "(" + b.Link + ")"
		}
	case b.Kind != "flush":
		recipe = "(not linked)"
	}
	first := fmt.Sprintf("#%d %s  %s  %.1f s  %s", b.ID, at, b.Kind, b.DurationS, vol)
	first = join("  ", first, b.weights(), recipe, link)
	if b.Notes != "" {
		first += "  — " + b.Notes
	}
	s := first + "\n"
	if r := b.ranWith(); r != "" {
		s += "     " + r + "\n"
	}
	if sg := b.Suggestion; sg != nil {
		s += fmt.Sprintf("     fits: %s / %s   →  medewictl brew move %d --suggested\n", sg.CoffeeName, sg.DrinkName, b.ID)
	}
	return s
}

func brewMain(cfg *config, args []string, e env) int {
	return recordMain("brew", cfg, args, e, map[string]func(*config, []string, env) int{
		"show": brewShow, "move": brewMove, "weigh": brewWeigh, "drop-suggestion": brewDropSuggestion,
	})
}

// timeOpt reads a --since or --until value and gives it as RFC 3339.
func timeOpt(flag, s string, now time.Time) (string, error) {
	t, err := systime.ParseTimestamp(s, now, time.Local)
	if err != nil {
		return "", fmt.Errorf("--%s: %v", flag, err)
	}
	return t.UTC().Format(time.RFC3339Nano), nil
}

func brewsList(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "brews", "", "brews [--since T] [--until T] [--limit N]")
	since := c.fs.StringP("since", "s", "", "only brews from this time on (inclusive)")
	until := c.fs.StringP("until", "u", "", "only brews up to and including this time")
	limit := c.fs.Int("limit", 20, "the most brews to list")
	if code, done := c.parse(args, 0); done {
		return code
	}
	if *limit < 1 || *limit > maxBrews {
		return usageErr(e, "--limit: want a number from 1 to %d", maxBrews)
	}
	q := "?limit=" + strconv.Itoa(*limit)
	for _, o := range []struct{ name, val string }{{"since", *since}, {"until", *until}} {
		if !c.fs.Changed(o.name) {
			continue
		}
		t, err := timeOpt(o.name, o.val, e.now())
		if err != nil {
			return usageErr(e, "%v", err)
		}
		q += "&" + o.name + "=" + t
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	var bs []brewRec
	if code := c.listAll("/api/brews"+q, &bs); code != 0 {
		return code
	}
	if len(bs) == 0 {
		_, _ = fmt.Fprintln(e.stdout, "no brews")
	}
	for _, b := range bs {
		_, _ = fmt.Fprint(e.stdout, b.lines(e.now()))
	}
	return 0
}

// findBrew reads one brew; an unknown id is "no brew N".
func (c *recordCmd) findBrew(id int64) (*brewRec, int) {
	resp, raw, err := get(c.client, fmt.Sprintf("%s/api/brews/%d", c.base, id))
	if err != nil {
		_, _ = fmt.Fprintf(c.e.stderr, "medewictl: %v\n", err)
		return nil, 1
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, noRecord(c.e, "brew", id)
	}
	var b brewRec
	if code := decodeReply(c.e, resp, raw, &b); code != 0 {
		return nil, code
	}
	return &b, 0
}

func brewShow(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "brew", "show", "brew show ID")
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
	b, code := c.findBrew(id)
	if b == nil {
		return code
	}
	_, _ = fmt.Fprint(e.stdout, b.lines(e.now()))
	if dl := b.doseLine(); dl != "" {
		_, _ = fmt.Fprintln(e.stdout, "     "+dl)
	}
	_, _ = fmt.Fprintln(e.stdout, "     "+b.reportedLine())
	return 0
}

// printBrew sends one request and prints the brew the daemon answers with.
func (c *recordCmd) printBrew(method, path string, body any) int {
	var b brewRec
	if code := apiCall(c.e, c.client, method, c.base+path, body, &b); code != 0 {
		return code
	}
	_, _ = fmt.Fprint(c.e.stdout, b.lines(c.e.now()))
	return 0
}

func brewMove(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "brew", "move", "brew move ID (--to RECIPE | --suggested | --none)")
	to := c.fs.Int64("to", 0, "the recipe to link the brew to")
	suggested := c.fs.Bool("suggested", false, "link the brew to its suggestion")
	none := c.fs.Bool("none", false, "unlink the brew")
	if code, done := c.parse(args, 1); done {
		return code
	}
	id, err := idArg(c.args[0])
	if err != nil {
		return usageErr(e, "%v", err)
	}
	var body map[string]any
	chosen := 0
	if c.fs.Changed("to") {
		chosen++
		if *to < 1 {
			return usageErr(e, "--to: bad recipe id: want a positive integer")
		}
		body = map[string]any{"recipe_id": *to}
	}
	if *suggested {
		chosen++
		body = map[string]any{"suggested": true}
	}
	if *none {
		chosen++
		body = map[string]any{"recipe_id": nil}
	}
	if chosen != 1 {
		return usageErr(e, "brew move needs exactly one of --to, --suggested, --none")
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	return c.printBrew(http.MethodPost, fmt.Sprintf("/api/brews/%d/move", id), body)
}

// weightArg reads --in or --out; "none" clears.
func weightArg(flag, s string) (*float64, error) {
	if s == "none" {
		return nil, nil
	}
	x, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(x) || math.IsInf(x, 0) {
		return nil, fmt.Errorf("--%s: bad number %q (or none)", flag, s)
	}
	return &x, nil
}

// weightsBody is what PUT /api/brews/{id}/weights takes: both weights.
type weightsBody struct {
	GramsInG  *float64 `json:"grams_in_g"`
	GramsOutG *float64 `json:"grams_out_g"`
}

func brewWeigh(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "brew", "weigh", "brew weigh ID [--in G|none] [--out G|none]")
	in := c.fs.String("in", "", "grams of coffee in, or none")
	out := c.fs.String("out", "", "grams in the cup, or none")
	if code, done := c.parse(args, 1); done {
		return code
	}
	id, err := idArg(c.args[0])
	if err != nil {
		return usageErr(e, "%v", err)
	}
	if !anyChanged(c.fs, "in", "out") {
		return usageErr(e, "brew weigh needs at least one of --in, --out")
	}
	var body weightsBody
	if c.fs.Changed("in") {
		if body.GramsInG, err = weightArg("in", *in); err != nil {
			return usageErr(e, "%v", err)
		}
	}
	if c.fs.Changed("out") {
		if body.GramsOutG, err = weightArg("out", *out); err != nil {
			return usageErr(e, "%v", err)
		}
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	if !c.fs.Changed("in") || !c.fs.Changed("out") {
		cur, code := c.findBrew(id)
		if cur == nil {
			return code
		}
		if !c.fs.Changed("in") {
			body.GramsInG = cur.GramsInG
		}
		if !c.fs.Changed("out") {
			body.GramsOutG = cur.GramsOutG
		}
	}
	return c.printBrew(http.MethodPut, fmt.Sprintf("/api/brews/%d/weights", id), body)
}

func brewDropSuggestion(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "brew", "drop-suggestion", "brew drop-suggestion ID")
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
	return c.printBrew(http.MethodDelete, fmt.Sprintf("/api/brews/%d/suggestion", id), nil)
}
