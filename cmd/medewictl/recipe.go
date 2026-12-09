package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

func init() {
	recordCommands["recipe"] = recipeMain
}

type versionRec struct {
	Seq          int       `json:"seq"`
	CreatedAt    time.Time `json:"created_at"`
	TemperatureC float64   `json:"temperature_c"`
	Grind        string    `json:"grind"`
	TargetOutG   float64   `json:"target_out_g"`
	Dose         string    `json:"dose"`
	DoseVolumeML *float64  `json:"dose_volume_ml"`
	Note         string    `json:"note"`
	ProfileID    *int64    `json:"profile_id"`
	ProfileName  string    `json:"profile_name"`
}

type recipeRec struct {
	ID         int64      `json:"id"`
	BatchID    int64      `json:"batch_id"`
	Finished   bool       `json:"batch_finished"`
	CoffeeName string     `json:"coffee_name"`
	DrinkName  string     `json:"drink_name"`
	GramsIn    *float64   `json:"grams_in"`
	DosesLeft  *int       `json:"doses_left"`
	Ratio      *float64   `json:"ratio"`
	Current    versionRec `json:"current"`
	Default    bool       `json:"default"`
	Next       bool       `json:"next"`
	NextUntil  *time.Time `json:"next_until"`
	// Description is the barista's line on the drink; "" when not given.
	Description string `json:"description"`
}

type recipeDetail struct {
	recipeRec
	Versions []versionRec `json:"versions"`
}

// versionBody is what the daemon takes for a version; the ratio is never sent.
type versionBody struct {
	TemperatureC float64  `json:"temperature_c"`
	Grind        string   `json:"grind"`
	TargetOutG   float64  `json:"target_out_g"`
	Dose         string   `json:"dose"`
	DoseVolumeML *float64 `json:"dose_volume_ml"`
	Note         string   `json:"note"`
	ProfileID    *int64   `json:"profile_id"`
}

type recipeAddBody struct {
	BatchID int64       `json:"batch_id"`
	DrinkID int64       `json:"drink_id"`
	Version versionBody `json:"version"`
}

// num prints a number without trailing zeros.
func num(x float64) string { return strconv.FormatFloat(x, 'f', -1, 64) }

// settings is the version's values as one text: temperature, profile (when
// it has one), grind (when withGrind), grams out and the dose.
func (v versionRec) settings(withGrind bool, outSuffix string) string {
	parts := []string{fmt.Sprintf("%.1f °C", v.TemperatureC)}
	if v.ProfileID != nil {
		parts = append(parts, fmt.Sprintf("profile %q", v.ProfileName))
	}
	if withGrind {
		parts = append(parts, "grind "+v.Grind)
	}
	parts = append(parts, num(v.TargetOutG)+" g out"+outSuffix)
	var ml string
	if v.DoseVolumeML != nil {
		ml = num(*v.DoseVolumeML) + " ml"
	}
	if dose := join(" ", v.Dose, ml); dose != "" {
		parts = append(parts, dose)
	}
	return join(", ", parts...)
}

// markWidth is the width of the first column of a recipe's lines.
const markWidth = 9

// mark is the first column: default, next, finished or open.
func (r recipeRec) mark() string {
	switch {
	case r.Default:
		return "default"
	case r.Next:
		return "next"
	case r.Finished:
		return "finished"
	}
	return "open"
}

// lines are the three lines of a recipe, as list and show print them.
func (r recipeRec) lines() string {
	var in string
	if r.GramsIn != nil {
		in = fmt.Sprintf("%.1f g in", *r.GramsIn)
	}
	var ratio string
	if r.Ratio != nil {
		ratio = fmt.Sprintf(" (1:%.1f)", *r.Ratio)
	}
	left := "not portioned"
	if r.DosesLeft != nil {
		left = strconv.Itoa(*r.DosesLeft)
	}
	batch := fmt.Sprintf("batch #%d", r.BatchID)
	if r.Finished {
		batch += ", finished"
	}
	var until string
	if r.Next && r.NextUntil != nil {
		until = "until " + r.NextUntil.In(time.Local).Format("15:04")
		if r.Default { // the column says default; the end says it is next too
			until = "next " + until
		}
		until = "  " + until
	}
	pad := strings.Repeat(" ", markWidth)
	out := fmt.Sprintf("%-*s#%d  %s / %s  (%s)   %s%s\n%s    %s\n%s    doses left: %s\n",
		markWidth, r.mark(), r.ID, r.CoffeeName, r.DrinkName, batch, join("  ", in, "grind "+r.Current.Grind), until,
		pad, r.Current.settings(false, ratio), pad, left)
	if r.Description != "" {
		out += fmt.Sprintf("%s    description: %s\n", pad, r.Description)
	}
	return out
}

func (v versionRec) line() string {
	s := fmt.Sprintf("    v%d  %s  %s", v.Seq, v.CreatedAt.In(time.Local).Format("2006-01-02 15:04"), v.settings(true, ""))
	if v.Note != "" {
		s += "  — " + v.Note
	}
	return s
}

func recipeMain(cfg *config, args []string, e env) int {
	return recordMain("recipe", cfg, args, e, map[string]func(*config, []string, env) int{
		"": recipeList, "list": recipeList, "add": recipeAdd, "set": recipeSet, "show": recipeShow,
		"default": recipeDefault, "next": recipeNext, "describe": recipeDescribe,
	})
}

func recipeList(cfg *config, args []string, e env) int {
	if len(args) > 0 && args[0] == "list" {
		args = args[1:]
	}
	c := newAction(cfg, e, "recipe", "list", "recipe [list] [--all]")
	all := c.fs.Bool("all", false, "include recipes of finished batches")
	if code, done := c.parse(args, 0); done {
		return code
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	path := "/api/recipes"
	if *all {
		path += "?all=1"
	}
	var rs []recipeRec
	if code := c.listAll(path, &rs); code != 0 {
		return code
	}
	if len(rs) == 0 {
		_, _ = fmt.Fprintln(e.stdout, "no recipes")
	}
	hasDefault := false
	for _, r := range rs {
		hasDefault = hasDefault || r.Default
	}
	// The default first, then the next, then the rest in the daemon's order.
	rank := func(r recipeRec) int {
		switch {
		case r.Default:
			return 0
		case r.Next:
			return 1
		}
		return 2
	}
	sort.SliceStable(rs, func(i, j int) bool { return rank(rs[i]) < rank(rs[j]) })
	for _, r := range rs {
		_, _ = fmt.Fprint(e.stdout, r.lines())
	}
	// With --all, an empty list means there are no recipes to choose from.
	if !hasDefault && (len(rs) > 0 || !*all) {
		_, _ = fmt.Fprintln(e.stdout, noDefaultMsg)
	}
	return 0
}

// noDefaultMsg says that shots link to nothing.
const noDefaultMsg = `no default recipe: shots link to nothing; set one with "medewictl recipe default ID"`

// sayNoDefault prints noDefaultMsg when the daemon has no default. It is a
// hint only: a failed question prints nothing.
func (c *recordCmd) sayNoDefault() {
	resp, raw, err := get(c.client, c.base+"/api/choice")
	if err != nil || resp.StatusCode != http.StatusOK {
		return
	}
	var ch struct {
		DefaultRecipeID *int64 `json:"default_recipe_id"`
	}
	if json.Unmarshal(raw, &ch) == nil && ch.DefaultRecipeID == nil {
		_, _ = fmt.Fprintln(c.e.stdout, noDefaultMsg)
	}
}

func recipeShow(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "recipe", "show", "recipe show ID")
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
	var d recipeDetail
	if code := c.listAll(fmt.Sprintf("/api/recipes/%d", id), &d); code != 0 {
		return code
	}
	_, _ = fmt.Fprint(e.stdout, d.lines())
	sort.Slice(d.Versions, func(i, j int) bool { return d.Versions[i].Seq > d.Versions[j].Seq })
	for _, v := range d.Versions {
		_, _ = fmt.Fprintln(e.stdout, v.line())
	}
	return 0
}

// mlArg reads --dose-ml; "none" (when allowed) clears it.
func mlArg(s string, allowNone bool) (*float64, error) {
	if s == "none" && allowNone {
		return nil, nil
	}
	x, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil, fmt.Errorf("--dose-ml: bad number %q", s)
	}
	return &x, nil
}

func recipeAdd(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "recipe", "add",
		"recipe add --batch ID --drink ID --temp C --grind TEXT --out G --profile ID [--dose NAME] [--dose-ml ML] [--note TEXT]")
	batch := c.fs.Int64("batch", 0, "the batch (one portioning of a coffee)")
	drink := c.fs.Int64("drink", 0, "the drink")
	temp := c.fs.Float64("temp", 0, "brew temperature in °C")
	grind := c.fs.String("grind", "", "grinder setting")
	out := c.fs.Float64("out", 0, "grams in the cup")
	dose := c.fs.String("dose", "", "name of the dose (portioning on the machine)")
	doseML := c.fs.String("dose-ml", "", "volume of the dose in ml")
	note := c.fs.String("note", "", "a note on this version")
	profile := c.fs.Int64("profile", 0, "the profile (see medewictl profile list)")
	if code, done := c.parse(args, 0); done {
		return code
	}
	for _, f := range []string{"batch", "drink", "temp", "grind", "out", "profile"} {
		if !c.fs.Changed(f) {
			return usageErr(e, "recipe add needs --%s", f)
		}
	}
	if *batch < 1 || *drink < 1 || *profile < 1 {
		return usageErr(e, "--batch, --drink and --profile want a positive id")
	}
	body := recipeAddBody{*batch, *drink, versionBody{TemperatureC: *temp, Grind: *grind, TargetOutG: *out, Dose: *dose, Note: *note, ProfileID: profile}}
	if c.fs.Changed("dose-ml") {
		ml, err := mlArg(*doseML, false)
		if err != nil {
			return usageErr(e, "%v", err)
		}
		body.Version.DoseVolumeML = ml
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	var r struct {
		recipeRec
		Warnings []string `json:"warnings"`
	}
	if code := apiCall(e, c.client, http.MethodPost, c.base+"/api/recipes", body, &r); code != 0 {
		return code
	}
	_, _ = fmt.Fprint(e.stdout, r.lines())
	if !r.Default {
		c.sayNoDefault()
	}
	printWarnings(e, r.Warnings)
	return 0
}

func recipeSet(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "recipe", "set",
		"recipe set ID [--temp C] [--grind TEXT] [--out G] [--dose NAME] [--dose-ml ML|none] [--profile ID] [--note TEXT]")
	temp := c.fs.Float64("temp", 0, "brew temperature in °C")
	grind := c.fs.String("grind", "", "grinder setting")
	out := c.fs.Float64("out", 0, "grams in the cup")
	dose := c.fs.String("dose", "", "name of the dose")
	doseML := c.fs.String("dose-ml", "", "volume of the dose in ml, or none")
	note := c.fs.String("note", "", "a note on the new version")
	profile := c.fs.Int64("profile", 0, "the profile of the new version (default: the current one's)")
	if code, done := c.parse(args, 1); done {
		return code
	}
	id, err := idArg(c.args[0])
	if err != nil {
		return usageErr(e, "%v", err)
	}
	if !anyChanged(c.fs, "temp", "grind", "out", "dose", "dose-ml", "profile") {
		return usageErr(e, "recipe set changes nothing: give at least one of --temp, --grind, --out, --dose, --dose-ml, --profile")
	}
	if c.fs.Changed("profile") && *profile < 1 {
		return usageErr(e, "--profile wants a positive id")
	}
	var ml *float64
	if c.fs.Changed("dose-ml") {
		if ml, err = mlArg(*doseML, true); err != nil {
			return usageErr(e, "%v", err)
		}
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	var cur recipeDetail
	if code := c.listAll(fmt.Sprintf("/api/recipes/%d", id), &cur); code != 0 {
		return code
	}
	v := cur.Current
	body := versionBody{v.TemperatureC, v.Grind, v.TargetOutG, v.Dose, v.DoseVolumeML, *note, v.ProfileID}
	if c.fs.Changed("profile") {
		body.ProfileID = profile
	}
	if body.ProfileID == nil {
		return usageErr(e, "the recipe's current version has no profile; give --profile")
	}
	if c.fs.Changed("temp") {
		body.TemperatureC = *temp
	}
	if c.fs.Changed("grind") {
		body.Grind = *grind
	}
	if c.fs.Changed("out") {
		body.TargetOutG = *out
	}
	if c.fs.Changed("dose") {
		body.Dose = *dose
	}
	if c.fs.Changed("dose-ml") {
		body.DoseVolumeML = ml
	}
	var nv struct {
		versionRec
		Warnings []string `json:"warnings"`
	}
	if code := apiCall(e, c.client, http.MethodPost, fmt.Sprintf("%s/api/recipes/%d/versions", c.base, id), body, &nv); code != 0 {
		return code
	}
	_, _ = fmt.Fprintln(e.stdout, nv.line())
	printWarnings(e, nv.Warnings)
	return 0
}

// printWarnings writes what the daemon warns about on stderr; the command
// still succeeds.
func printWarnings(e env, ws []string) {
	for _, w := range ws {
		_, _ = fmt.Fprintf(e.stderr, "medewictl: warning: %s\n", w)
	}
}

func recipeDefault(cfg *config, args []string, e env) int {
	return recipeChoice(cfg, args, e, "default")
}

func recipeNext(cfg *config, args []string, e env) int { return recipeChoice(cfg, args, e, "next") }

// recipeDescribe sets the recipe's description; an empty text clears it.
func recipeDescribe(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "recipe", "describe", "recipe describe ID TEXT")
	if code, done := c.parse(args, 2); done {
		return code
	}
	id, err := idArg(c.args[0])
	if err != nil {
		return usageErr(e, "%v", err)
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	body := struct {
		Description string `json:"description"`
	}{c.args[1]}
	var r recipeRec
	if code := apiCall(e, c.client, http.MethodPut, fmt.Sprintf("%s/api/recipes/%d", c.base, id), body, &r); code != 0 {
		return code
	}
	text := r.Description
	if text == "" {
		text = "no description"
	}
	_, _ = fmt.Fprintf(e.stdout, "%s / %s: %s\n", r.CoffeeName, r.DrinkName, text)
	return 0
}

// recipeChoice sets the default or the next recipe: an id, or none.
func recipeChoice(cfg *config, args []string, e env, which string) int {
	c := newAction(cfg, e, "recipe", which, "recipe "+which+" ID|none")
	if code, done := c.parse(args, 1); done {
		return code
	}
	var body struct {
		RecipeID *int64 `json:"recipe_id"`
	}
	if c.args[0] != "none" {
		id, err := idArg(c.args[0])
		if err != nil {
			return usageErr(e, "%v (or none)", err)
		}
		body.RecipeID = &id
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	var ch struct {
		DefaultRecipeID *int64     `json:"default_recipe_id"`
		NextRecipeID    *int64     `json:"next_recipe_id"`
		NextUntil       *time.Time `json:"next_until"`
	}
	if code := apiCall(e, c.client, http.MethodPut, c.base+"/api/choice/"+which, body, &ch); code != 0 {
		return code
	}
	set := ch.DefaultRecipeID
	if which == "next" {
		set = ch.NextRecipeID
	}
	if set == nil {
		_, _ = fmt.Fprintf(e.stdout, "%s: none\n", which)
		return 0
	}
	var r recipeRec
	if code := c.listAll(fmt.Sprintf("/api/recipes/%d", *set), &r); code != 0 {
		return code
	}
	line := fmt.Sprintf("%s: %s / %s", which, r.CoffeeName, r.DrinkName)
	if which == "next" && ch.NextUntil != nil {
		line += " (until " + ch.NextUntil.In(time.Local).Format("15:04") + ")"
	}
	_, _ = fmt.Fprintln(e.stdout, line)
	return 0
}
