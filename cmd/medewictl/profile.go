package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/thomasbach-dev/medewi/apijson"
	"github.com/thomasbach-dev/medewi/backup"
)

func init() {
	recordCommands["profile"] = profileMain
}

type profileRec struct {
	ID         int64             `json:"id"`
	Name       string            `json:"name"`
	Label      string            `json:"label"`
	CreatedAt  time.Time         `json:"created_at"`
	ArchivedAt *time.Time        `json:"archived_at"`
	MadeFromID *int64            `json:"made_from_id"`
	Fields     backup.Profile    `json:"fields"`
	Lineage    []apijson.Lineage `json:"lineage"`
	InSlots    []int             `json:"in_slots"`
}

// profileBody is what PUT /api/profiles/{id} takes: both fields.
type profileBody struct {
	Name       string `json:"name"`
	MadeFromID *int64 `json:"made_from_id"`
}

func day(t time.Time) string { return t.In(time.Local).Format(time.DateOnly) }

// head is the profile's first line, as show prints it.
func (p profileRec) head() string {
	var from string
	if p.MadeFromID != nil {
		from = fmt.Sprintf("  made from #%d", *p.MadeFromID)
	}
	label := "label " + p.Label
	if p.Label == "" {
		label = "no label"
	}
	return fmt.Sprintf("#%d  %s  (%s)%s   %s", p.ID, p.Name, label, from, day(p.CreatedAt))
}

// line is the profile as list prints it.
func (p profileRec) line() string {
	if p.ArchivedAt != nil {
		return p.head() + "  archived " + day(*p.ArchivedAt)
	}
	return p.head()
}

// points is a point list as one text: "0.0 s 1.5 bar, 6.0 s 1.5 bar".
func points(ps []backup.Point) string {
	if len(ps) == 0 {
		return "-"
	}
	val := func(x *float64, unit string) string {
		if x == nil {
			return "- " + unit
		}
		return fmt.Sprintf("%.1f %s", *x, unit)
	}
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = val(p.TimeS, "s") + " " + val(p.Bar, "bar")
	}
	return strings.Join(out, ", ")
}

// detail is the profile as show prints it.
func (p profileRec) detail() string {
	var b strings.Builder
	f := p.Fields
	b.WriteString(p.head() + "\n")
	fmt.Fprintf(&b, "    PI: %s\n    shot: %s\n", points(f.PI), points(f.Shot))
	fmt.Fprintf(&b, "    PI repeat: %d   wait: %s s\n    end: %s\n", f.PIRepeat, num(f.PIWaitS), f.End)
	if f.ResizePIBar != 0 {
		fmt.Fprintf(&b, "    resize PI: %s bar\n", num(f.ResizePIBar))
	}
	if f.ResizeSBar != 0 {
		fmt.Fprintf(&b, "    resize shot: %s bar\n", num(f.ResizeSBar))
	}
	if f.TrackFlowMLS != 0 {
		fmt.Fprintf(&b, "    track flow: %s ml/s\n", num(f.TrackFlowMLS))
	}
	if f.TrackS != 0 {
		fmt.Fprintf(&b, "    track: %s s\n", num(f.TrackS))
	}
	if f.CueS != 0 {
		fmt.Fprintf(&b, "    cue: %d s\n", f.CueS)
	}
	if f.PID1C != nil {
		fmt.Fprintf(&b, "    PID 1: %.1f °C\n", *f.PID1C)
	}
	if f.PID2C != nil {
		fmt.Fprintf(&b, "    PID 2: %.1f °C\n", *f.PID2C)
	}
	if len(p.Lineage) > 1 { // the first element is the profile itself
		var chain []string
		for _, l := range p.Lineage[1:] {
			chain = append(chain, fmt.Sprintf("#%d %q", l.ID, l.Name))
		}
		fmt.Fprintf(&b, "    made from %s\n", strings.Join(chain, " ← "))
	}
	slots := "none"
	if len(p.InSlots) > 0 {
		s := make([]string, len(p.InSlots))
		for i, n := range p.InSlots {
			s[i] = strconv.Itoa(n)
		}
		slots = strings.Join(s, ", ")
	}
	fmt.Fprintf(&b, "    in slots: %s\n", slots)
	if p.ArchivedAt != nil {
		fmt.Fprintf(&b, "    archived %s\n", day(*p.ArchivedAt))
	}
	return b.String()
}

func profileMain(cfg *config, args []string, e env) int {
	return recordMain("profile", cfg, args, e, map[string]func(*config, []string, env) int{
		"": profileList, "list": profileList, "show": profileShow, "set": profileSet, "import": profileImport,
		"archive":   func(cfg *config, args []string, e env) int { return profileArchive(cfg, args, e, "archive") },
		"unarchive": func(cfg *config, args []string, e env) int { return profileArchive(cfg, args, e, "unarchive") },
	})
}

func profileList(cfg *config, args []string, e env) int {
	if len(args) > 0 && args[0] == "list" {
		args = args[1:]
	}
	c := newAction(cfg, e, "profile", "list", "profile [list] [--all]")
	c.formatFlag()
	all := c.fs.Bool("all", false, "include archived profiles")
	if code, done := c.parse(args, 0); done {
		return code
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	path := "/api/profiles"
	if *all {
		path += "?all=1"
	}
	var out struct {
		Profiles []profileRec `json:"profiles"`
	}
	if code := c.listAll(path, &out); code != 0 {
		return code
	}
	if c.asJSON() {
		return c.emit(orEmpty(out.Profiles))
	}
	lines := make([]string, len(out.Profiles))
	for i, p := range out.Profiles {
		lines[i] = p.line()
	}
	return printList(e, `no profiles; run "medewictl machine read" to read them from the machine, or "medewictl profile import FILE"`, lines)
}

func profileShow(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "profile", "show", "profile show ID")
	c.formatFlag()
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
	var p profileRec
	if code := c.listAll(fmt.Sprintf("/api/profiles/%d", id), &p); code != 0 {
		return code
	}
	if c.asJSON() {
		return c.emit(p)
	}
	_, _ = fmt.Fprint(e.stdout, p.detail())
	return 0
}

func profileSet(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "profile", "set", "profile set ID [--name TEXT] [--made-from ID|none]")
	c.formatFlag()
	name := c.fs.String("name", "", "the library name")
	madeFrom := c.fs.String("made-from", "", "the profile this one was made from, or none")
	if code, done := c.parse(args, 1); done {
		return code
	}
	id, err := idArg(c.args[0])
	if err != nil {
		return usageErr(e, "%v", err)
	}
	if !anyChanged(c.fs, "name", "made-from") {
		return usageErr(e, "profile set changes nothing: give at least one of --name, --made-from")
	}
	var from *int64
	if c.fs.Changed("made-from") && *madeFrom != "none" {
		n, err := idArg(*madeFrom)
		if err != nil {
			return usageErr(e, "--made-from: %v", err)
		}
		from = &n
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	var cur profileRec
	if code := c.listAll(fmt.Sprintf("/api/profiles/%d", id), &cur); code != 0 {
		return code
	}
	body := profileBody{cur.Name, cur.MadeFromID}
	if c.fs.Changed("name") {
		body.Name = *name
	}
	if c.fs.Changed("made-from") {
		body.MadeFromID = from
	}
	var p profileRec
	if code := apiCall(e, c.client, http.MethodPut, fmt.Sprintf("%s/api/profiles/%d", c.base, id), body, &p); code != 0 {
		return code
	}
	if c.asJSON() {
		return c.emit(p)
	}
	_, _ = fmt.Fprintln(e.stdout, p.line())
	return 0
}

func profileArchive(cfg *config, args []string, e env, action string) int {
	c := newAction(cfg, e, "profile", action, "profile "+action+" ID")
	c.formatFlag()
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
	var p profileRec
	if code := apiCall(e, c.client, http.MethodPost, fmt.Sprintf("%s/api/profiles/%d/%s", c.base, id, action), nil, &p); code != 0 {
		return code
	}
	if c.asJSON() {
		return c.emit(p)
	}
	_, _ = fmt.Fprintln(e.stdout, p.line())
	return 0
}

// profileImportBody is what POST /api/profiles takes.
type profileImportBody struct {
	Fields json.RawMessage `json:"fields"`
	Label  string          `json:"label"`
	Name   *string         `json:"name,omitempty"`
}

// readProfileFile reads an import's file: a profile's fields, or an
// object with them under "fields" and maybe a label and a name, as
// profile show --format json prints it. Its other keys (id, lineage, ...)
// belong to the library it came from and are left out.
func readProfileFile(name string, stdin io.Reader) (profileImportBody, error) {
	var b []byte
	var err error
	if name == "-" {
		b, err = io.ReadAll(stdin)
	} else {
		b, err = os.ReadFile(name)
	}
	if err != nil {
		return profileImportBody{}, err
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil || top == nil {
		return profileImportBody{}, errUsage{errors.New("want one JSON object: a profile's fields, or profile show --format json")}
	}
	raw, ok := top["fields"]
	if !ok {
		return profileImportBody{Fields: b}, nil
	}
	for k := range top {
		if !slices.Contains(showKeys, k) {
			return profileImportBody{}, errUsage{fmt.Errorf("unknown key %q (a file with \"fields\" takes the keys profile show --format json prints)", k)}
		}
	}
	var body profileImportBody
	if len(raw) == 0 || raw[0] != '{' {
		return body, errUsage{errors.New(`"fields": want a JSON object`)}
	}
	body.Fields = raw
	if l, ok := top["label"]; ok {
		if err := json.Unmarshal(l, &body.Label); err != nil {
			return body, errUsage{errors.New(`"label": want a string`)}
		}
	}
	if n, ok := top["name"]; ok {
		var s *string
		if err := json.Unmarshal(n, &s); err != nil {
			return body, errUsage{errors.New(`"name": want a string or null`)}
		}
		body.Name = s
	}
	return body, nil
}

// showKeys are the keys profile show --format json prints (and created,
// which import prints): a file with "fields" may hold these and no other.
var showKeys = []string{
	"id", "name", "label", "origin", "created_at", "archived_at", "made_from_id",
	"fields", "lineage", "in_slots", "created",
}

// errUsage marks a file whose content is wrong: exit 2, not 1.
type errUsage struct{ error }

func profileImport(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "profile", "import", "profile import FILE|- [--label TEXT] [--name TEXT]")
	c.formatFlag()
	label := c.fs.String("label", "", "the slot label it carries (at most 9 characters); default: the file's")
	name := c.fs.String("name", "", "the library name; default: the file's, else the label")
	if code, done := c.parse(args, 1); done {
		return code
	}
	body, err := readProfileFile(c.args[0], e.stdin)
	var ue errUsage
	switch {
	case errors.As(err, &ue):
		return usageErr(e, "%s: %v", c.args[0], ue.error)
	case err != nil:
		return runErr(e, "%v", err)
	}
	if c.fs.Changed("label") {
		body.Label = *label
	}
	if c.fs.Changed("name") {
		body.Name = name
	}
	if body.Name != nil && strings.TrimSpace(*body.Name) == "" {
		body.Name = nil // no name: the label names it
	}
	// The daemon checks the same; checked here, a bad file or flag is a
	// usage error and nothing is sent.
	if _, err := backup.ParseProfile(body.Fields); err != nil {
		return usageErr(e, "%s: %v", c.args[0], err)
	}
	if body.Label, err = backup.CheckLabel(body.Label); err != nil {
		return usageErr(e, "%v", err)
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	var p struct {
		profileRec
		Created bool `json:"created"`
	}
	if code := apiCall(e, c.client, http.MethodPost, c.base+"/api/profiles", body, &p); code != 0 {
		return code
	}
	if c.asJSON() {
		return c.emit(p)
	}
	if !p.Created {
		_, _ = fmt.Fprintln(e.stdout, "already in the library: "+p.line())
		if body.Name != nil && strings.TrimSpace(*body.Name) != p.Name {
			_, _ = fmt.Fprintf(e.stderr, "medewictl: the library keeps its name; rename it with: medewictl profile set %d --name ...\n", p.ID)
		}
		if body.Label != "" && body.Label != p.Label {
			_, _ = fmt.Fprintf(e.stderr, "medewictl: the library keeps the label %q it was first stored with\n", p.Label)
		}
		if p.ArchivedAt != nil {
			_, _ = fmt.Fprintf(e.stderr, "medewictl: it is archived; a recipe can use it after: medewictl profile unarchive %d\n", p.ID)
		}
		return 0
	}
	_, _ = fmt.Fprintln(e.stdout, "imported: "+p.line())
	return 0
}
