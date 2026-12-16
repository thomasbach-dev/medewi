package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/pflag"

	"github.com/thomasbach-dev/medewi/apijson"

	"github.com/thomasbach-dev/medewi/internal/cli"

	"github.com/thomasbach-dev/medewi/systime"
)

// recordCommands maps a record command to its entry; runEnv calls it the way
// it calls applyMain, with the arguments after the command's name.
var recordCommands = map[string]func(cfg *config, args []string, e env) int{}

func init() {
	recordCommands["roaster"] = roasterMain
	recordCommands["coffee"] = coffeeMain
	recordCommands["drink"] = drinkMain
	recordCommands["apply"] = applyMain
}

// apiCall runs one request and decodes a 200 body into out (nil: ignore). For
// any other status it prints "medewictl: <the body's error text>" and returns
// 1; a transport error is 1 too. body nil sends none (GET, DELETE).
func apiCall(e env, client *http.Client, method, url string, body, out any) int {
	var (
		resp *http.Response
		raw  []byte
		err  error
	)
	switch method {
	case http.MethodGet:
		resp, raw, err = get(client, url)
	case http.MethodPut:
		resp, raw, err = putJSON(client, url, body)
	case http.MethodDelete:
		var req *http.Request
		if req, err = http.NewRequest(http.MethodDelete, url, nil); err == nil {
			resp, raw, err = do(client, req)
		}
	default:
		resp, raw, err = postJSON(client, url, body)
	}
	if err != nil {
		_, _ = fmt.Fprintf(e.stderr, "medewictl: %v\n", err)
		return 1
	}
	return decodeReply(e, resp, raw, out)
}

// decodeReply decodes a 200 body into out (nil: ignore). For any other
// status it prints "medewictl: <the body's error text>" and returns 1.
func decodeReply(e env, resp *http.Response, raw []byte, out any) int {
	if resp.StatusCode != http.StatusOK {
		_, _ = fmt.Fprintf(e.stderr, "medewictl: %s\n", replyError(resp, raw))
		return 1
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			_, _ = fmt.Fprintf(e.stderr, "medewictl: decode reply: %v\n", err)
			return 1
		}
	}
	return 0
}

// replyError is the message of a reply that is not 200: the daemon's
// error text, else the status and the body.
func replyError(resp *http.Response, raw []byte) string {
	var r struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &r) == nil && r.Error != "" {
		return r.Error
	}
	return fmt.Sprintf("%s: %s", resp.Status, bytes.TrimSpace(raw))
}

// dateArg reads a date option: "none" clears (nil), otherwise a systime
// timestamp ("2026-11-24", "today", "yesterday") reduced to its local day.
func dateArg(s string, now time.Time) (*string, error) {
	if s == "none" {
		return nil, nil
	}
	t, err := systime.ParseTimestamp(s, now, time.Local)
	if err != nil {
		return nil, fmt.Errorf("bad date %q: want 2026-11-24, today, yesterday or none (%v)", s, err)
	}
	d := t.In(time.Local).Format(time.DateOnly)
	return &d, nil
}

// idArg reads a positive record id.
func idArg(s string) (int64, error) {
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id < 1 {
		return 0, fmt.Errorf("bad id %q: want a positive integer", s)
	}
	return id, nil
}

// recordCmd is the shared frame of an action: its flag set, the positional
// arguments, and the client.
type recordCmd struct {
	cfg    *config
	e      env
	fs     *pflag.FlagSet
	args   []string
	client *http.Client
	base   string
	format string // --format, once formatFlag has registered it
}

// formatFlag registers --format text|json; call it before parse. With json
// the command prints the daemon's record (an object) or records (an array)
// as one JSON document instead of its lines.
func (c *recordCmd) formatFlag() {
	c.fs.StringVar(&c.format, "format", "text", "output format: text, or json (one document: the record, or an array of them)")
}

// asJSON reports whether --format json was given.
func (c *recordCmd) asJSON() bool { return c.format == "json" }

// emit prints v as the one JSON document on stdout, indented (two spaces),
// like export. It is called when everything is read, so a failed command
// has printed nothing.
func (c *recordCmd) emit(v any) int { return emitJSON(c.e, v) }

// emitJSON prints v as one indented JSON document and a newline.
func emitJSON(e env, v any) int {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		_, _ = fmt.Fprintf(e.stderr, "medewictl: encode: %v\n", err)
		return 1
	}
	if _, err := e.stdout.Write(b.Bytes()); err != nil {
		_, _ = fmt.Fprintf(e.stderr, "medewictl: %v\n", err)
		return 1
	}
	return 0
}

// formatOK checks a --format value.
func formatOK(s string) bool { return s == "text" || s == "json" }

// orEmpty is xs, or an empty slice for nil: a list prints as [], not null.
func orEmpty[T any](xs []T) []T {
	if xs == nil {
		return []T{}
	}
	return xs
}

// runErr reports a failure at run time: exit 1.
func runErr(e env, format string, a ...any) int {
	return cli.Fail(e.stderr, "medewictl", 1, format, a...)
}

// usageErr reports a usage error: exit 2.
func usageErr(e env, format string, a ...any) int {
	return cli.Fail(e.stderr, "medewictl", 2, format, a...)
}

// newAction starts a flag set for one action; line is its usage line.
func newAction(cfg *config, e env, kind, action, line string) *recordCmd {
	fs := cli.NewFlagSet(kind+" "+action, e.stderr, func(fs *pflag.FlagSet) {
		spec, ok := lookupCmd(kind, action)
		if !ok {
			_, _ = fmt.Fprintf(e.stderr, "usage: medewictl %s\n", line)
			fs.PrintDefaults()
			return
		}
		writeCmdHead(e.stderr, spec)
		fs.PrintDefaults()
		writeCmdTail(e.stderr, spec)
	})
	cfg.register(fs)
	return &recordCmd{cfg: cfg, e: e, fs: fs}
}

// parse reads the flags (anywhere among the positionals, unless the action
// turned that off). done is true when the caller returns code; wantArgs is
// the number of positional arguments, or -1 when the action checks them.
func (c *recordCmd) parse(args []string, wantArgs int) (code int, done bool) {
	if code, done := cli.Parse("medewictl", c.fs, args, c.e.stderr); done {
		return code, true
	}
	if c.fs.Lookup("format") != nil && !formatOK(c.format) {
		return usageErr(c.e, "--format: want text or json, got %q", c.format), true
	}
	c.args = c.fs.Args()
	if wantArgs >= 0 && len(c.args) != wantArgs {
		c.fs.Usage()
		return 2, true
	}
	return 0, false
}

// connect makes the client; call it after all arguments are checked.
func (c *recordCmd) connect() (code int, ok bool) {
	client, err := c.cfg.client()
	if err != nil {
		return usageErr(c.e, "%v", err), false
	}
	c.client, c.base = client, strings.TrimRight(c.cfg.url, "/")
	return 0, true
}

// recordMain dispatches the action after a record command's name. actions
// maps an action to its function; a missing or unknown one is a usage error.
// An entry under "" is the default action: it runs, with all of args, when
// there is no action or the first argument is an option.
func recordMain(kind string, cfg *config, args []string, e env, actions map[string]func(*config, []string, env) int) int {
	isHelp := len(args) > 0 && (args[0] == "-h" || args[0] == "--help")
	if def, ok := actions[""]; ok && !isHelp && (len(args) == 0 || strings.HasPrefix(args[0], "-")) {
		return def(cfg, args, e)
	}
	if len(args) == 0 {
		if writeGroup(e.stderr, kind) {
			return 2
		}
		names := make([]string, 0, len(actions))
		for n := range actions {
			if n != "" {
				names = append(names, n)
			}
		}
		sort.Strings(names)
		return usageErr(e, "%s needs an action: %s (see medewictl --help)", kind, strings.Join(names, ", "))
	}
	if args[0] == "-h" || args[0] == "--help" {
		if !writeGroup(e.stderr, kind) {
			usage(e.stderr)
		}
		return 0
	}
	f, ok := actions[args[0]]
	if !ok {
		return usageErr(e, "%s: unknown action %q (see medewictl --help)", kind, args[0])
	}
	return f(cfg, args[1:], e)
}

// call runs one request against path (see apiCall).
func (c *recordCmd) call(method, path string, body, out any) int {
	return apiCall(c.e, c.client, method, c.base+path, body, out)
}

// listAll reads the list at path into out.
func (c *recordCmd) listAll(path string, out any) int {
	return apiCall(c.e, c.client, http.MethodGet, c.base+path, nil, out)
}

// printList prints one line per record, or empty when there is none.
func printList(e env, empty string, lines []string) int {
	if len(lines) == 0 {
		_, _ = fmt.Fprintln(e.stdout, empty)
	}
	for _, l := range lines {
		_, _ = fmt.Fprintln(e.stdout, l)
	}
	return 0
}

// findByID returns the record with the id, or nil.
func findByID[T any](recs []T, id int64, idOf func(T) int64) *T {
	for i := range recs {
		if idOf(recs[i]) == id {
			return &recs[i]
		}
	}
	return nil
}

// noRecord reports an unknown id.
func noRecord(e env, kind string, id int64) int {
	_, _ = fmt.Fprintf(e.stderr, "medewictl: no %s %d\n", kind, id)
	return 1
}

// join puts the non-empty parts after one another, separated by sep.
func join(sep string, parts ...string) string {
	var kept []string
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, sep)
}

// --- roasters ---

type roasterRec apijson.Roaster

// roasterBody is what POST and PUT take: the record without its id.
type roasterBody struct {
	Name     string `json:"name"`
	Location string `json:"location"`
	Website  string `json:"website"`
	Notes    string `json:"notes"`
}

// notesLine is a record's notes as an indented second line, "" when empty.
func notesLine(notes string) string {
	if notes == "" {
		return ""
	}
	return "\n    " + notes
}

func (r roasterRec) line() string {
	return fmt.Sprintf("#%d  %s", r.ID, join("  ", join(", ", r.Name, r.Location), r.Website)) + notesLine(r.Notes)
}

func roasterMain(cfg *config, args []string, e env) int {
	return recordMain("roaster", cfg, args, e, map[string]func(*config, []string, env) int{
		"list": roasterList, "add": roasterAdd, "set": roasterSet,
	})
}

func roasterList(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "roaster", "list", "roaster list")
	c.formatFlag()
	if code, done := c.parse(args, 0); done {
		return code
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	var rs []roasterRec
	if code := c.listAll("/api/roasters", &rs); code != 0 {
		return code
	}
	if c.asJSON() {
		return c.emit(orEmpty(rs))
	}
	var lines []string
	for _, r := range rs {
		lines = append(lines, r.line())
	}
	return printList(e, "no roasters", lines)
}

func roasterFlags(c *recordCmd, b *roasterBody) {
	c.fs.StringVar(&b.Location, "location", "", "city")
	c.fs.StringVar(&b.Website, "website", "", "web address")
	c.fs.StringVar(&b.Notes, "notes", "", "free text")
}

func roasterAdd(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "roaster", "add", "roaster add NAME [--location CITY] [--website URL] [--notes TEXT]")
	c.formatFlag()
	var b roasterBody
	roasterFlags(c, &b)
	if code, done := c.parse(args, 1); done {
		return code
	}
	b.Name = c.args[0]
	if code, ok := c.connect(); !ok {
		return code
	}
	var r roasterRec
	if code := apiCall(e, c.client, http.MethodPost, c.base+"/api/roasters", b, &r); code != 0 {
		return code
	}
	if c.asJSON() {
		return c.emit(r)
	}
	_, _ = fmt.Fprintln(e.stdout, r.line())
	return 0
}

func roasterSet(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "roaster", "set", "roaster set ID [--name NAME] [--location CITY] [--website URL] [--notes TEXT]")
	c.formatFlag()
	var b roasterBody
	c.fs.StringVar(&b.Name, "name", "", "new name")
	roasterFlags(c, &b)
	if code, done := c.parse(args, 1); done {
		return code
	}
	id, err := idArg(c.args[0])
	if err != nil {
		return usageErr(e, "%v", err)
	}
	if !anyChanged(c.fs, "name", "location", "website", "notes") {
		return usageErr(e, "roaster set needs at least one of --name, --location, --website, --notes")
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	var rs []roasterRec
	if code := c.listAll("/api/roasters", &rs); code != 0 {
		return code
	}
	cur := findByID(rs, id, func(r roasterRec) int64 { return r.ID })
	if cur == nil {
		return noRecord(e, "roaster", id)
	}
	nb := roasterBody{cur.Name, cur.Location, cur.Website, cur.Notes}
	if c.fs.Changed("name") {
		nb.Name = b.Name
	}
	if c.fs.Changed("location") {
		nb.Location = b.Location
	}
	if c.fs.Changed("website") {
		nb.Website = b.Website
	}
	if c.fs.Changed("notes") {
		nb.Notes = b.Notes
	}
	var r roasterRec
	if code := apiCall(e, c.client, http.MethodPut, fmt.Sprintf("%s/api/roasters/%d", c.base, id), nb, &r); code != 0 {
		return code
	}
	if c.asJSON() {
		return c.emit(r)
	}
	_, _ = fmt.Fprintln(e.stdout, r.line())
	return 0
}

func anyChanged(fs *pflag.FlagSet, names ...string) bool {
	for _, n := range names {
		if fs.Changed(n) {
			return true
		}
	}
	return false
}

// --- coffees ---

type coffeeRec apijson.Coffee

// coffeeBody is what POST and PUT take.
type coffeeBody struct {
	Name          string  `json:"name"`
	RoasterID     *int64  `json:"roaster_id"`
	RoastedOn     *string `json:"roasted_on"`
	FirstFrozenOn *string `json:"first_frozen_on"`
	Notes         string  `json:"notes"`
}

func (c coffeeRec) line() string {
	name := c.Name
	if c.RoasterName != "" {
		name += " (" + c.RoasterName + ")"
	}
	var roasted, frozen string
	if c.RoastedOn != nil {
		roasted = "roasted " + *c.RoastedOn
	}
	if c.FirstFrozenOn != nil {
		frozen = "frozen " + *c.FirstFrozenOn
		if c.AgeAtFreezing != nil {
			unit := "days"
			if *c.AgeAtFreezing == 1 {
				unit = "day"
			}
			frozen += fmt.Sprintf(" (%d %s old)", *c.AgeAtFreezing, unit)
		}
	}
	return fmt.Sprintf("#%d  %s", c.ID, join("  ", name, join(", ", roasted, frozen))) + notesLine(c.Notes)
}

func coffeeMain(cfg *config, args []string, e env) int {
	return recordMain("coffee", cfg, args, e, map[string]func(*config, []string, env) int{
		"list": coffeeList, "add": coffeeAdd, "set": coffeeSet,
	})
}

func coffeeList(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "coffee", "list", "coffee list")
	c.formatFlag()
	if code, done := c.parse(args, 0); done {
		return code
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	var cs []coffeeRec
	if code := c.listAll("/api/coffees", &cs); code != 0 {
		return code
	}
	if c.asJSON() {
		return c.emit(orEmpty(cs))
	}
	var lines []string
	for _, r := range cs {
		lines = append(lines, r.line())
	}
	return printList(e, "no coffees", lines)
}

// coffeeFlags registers the options add and set share; the strings are read
// by coffeeFields once the flags are parsed.
type coffeeFlags struct {
	roaster, roasted, frozen string
}

func (f *coffeeFlags) register(fs *pflag.FlagSet, set bool) {
	none := ""
	if set {
		none = "|none"
	}
	fs.StringVar(&f.roaster, "roaster", "", "roaster ID"+none)
	fs.StringVar(&f.roasted, "roasted", "", "roast date, e.g. 2026-11-03 or today"+none)
	fs.StringVar(&f.frozen, "frozen", "", "date first frozen"+none)
}

// apply puts the flags given into b. A bad value is a usage error naming
// the flag.
func (f *coffeeFlags) apply(fs *pflag.FlagSet, b *coffeeBody, now time.Time) error {
	if fs.Changed("roaster") {
		b.RoasterID = nil
		if f.roaster != "none" {
			id, err := idArg(f.roaster)
			if err != nil {
				return fmt.Errorf("--roaster: %w", err)
			}
			b.RoasterID = &id
		}
	}
	for _, d := range []struct {
		flag string
		val  string
		to   **string
	}{{"roasted", f.roasted, &b.RoastedOn}, {"frozen", f.frozen, &b.FirstFrozenOn}} {
		if !fs.Changed(d.flag) {
			continue
		}
		v, err := dateArg(d.val, now)
		if err != nil {
			return fmt.Errorf("--%s: %w", d.flag, err)
		}
		*d.to = v
	}
	return nil
}

func coffeeAdd(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "coffee", "add", "coffee add NAME [--roaster ID] [--roasted DATE] [--frozen DATE] [--notes TEXT]")
	c.formatFlag()
	var b coffeeBody
	var f coffeeFlags
	f.register(c.fs, false)
	c.fs.StringVar(&b.Notes, "notes", "", "free text")
	if code, done := c.parse(args, 1); done {
		return code
	}
	b.Name = c.args[0]
	if err := f.apply(c.fs, &b, e.now()); err != nil {
		return usageErr(e, "%v", err)
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	var r coffeeRec
	if code := apiCall(e, c.client, http.MethodPost, c.base+"/api/coffees", b, &r); code != 0 {
		return code
	}
	if c.asJSON() {
		return c.emit(r)
	}
	_, _ = fmt.Fprintln(e.stdout, r.line())
	return 0
}

func coffeeSet(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "coffee", "set", "coffee set ID [--name NAME] [--roaster ID|none] [--roasted DATE|none] [--frozen DATE|none] [--notes TEXT]")
	c.formatFlag()
	var name, notes string
	var f coffeeFlags
	c.fs.StringVar(&name, "name", "", "new name")
	f.register(c.fs, true)
	c.fs.StringVar(&notes, "notes", "", "free text")
	if code, done := c.parse(args, 1); done {
		return code
	}
	id, err := idArg(c.args[0])
	if err != nil {
		return usageErr(e, "%v", err)
	}
	if !anyChanged(c.fs, "name", "roaster", "roasted", "frozen", "notes") {
		return usageErr(e, "coffee set needs at least one of --name, --roaster, --roasted, --frozen, --notes")
	}
	var b coffeeBody
	if err := f.apply(c.fs, &b, e.now()); err != nil {
		return usageErr(e, "%v", err)
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	var cs []coffeeRec
	if code := c.listAll("/api/coffees", &cs); code != 0 {
		return code
	}
	cur := findByID(cs, id, func(r coffeeRec) int64 { return r.ID })
	if cur == nil {
		return noRecord(e, "coffee", id)
	}
	nb := coffeeBody{cur.Name, cur.RoasterID, cur.RoastedOn, cur.FirstFrozenOn, cur.Notes}
	if c.fs.Changed("name") {
		nb.Name = name
	}
	if c.fs.Changed("roaster") {
		nb.RoasterID = b.RoasterID
	}
	if c.fs.Changed("roasted") {
		nb.RoastedOn = b.RoastedOn
	}
	if c.fs.Changed("frozen") {
		nb.FirstFrozenOn = b.FirstFrozenOn
	}
	if c.fs.Changed("notes") {
		nb.Notes = notes
	}
	var r coffeeRec
	if code := apiCall(e, c.client, http.MethodPut, fmt.Sprintf("%s/api/coffees/%d", c.base, id), nb, &r); code != 0 {
		return code
	}
	if c.asJSON() {
		return c.emit(r)
	}
	_, _ = fmt.Fprintln(e.stdout, r.line())
	return 0
}

// --- drinks ---

type drinkRec apijson.Drink

func (d drinkRec) line() string { return fmt.Sprintf("#%d  %s", d.ID, d.Name) }

func drinkMain(cfg *config, args []string, e env) int {
	return recordMain("drink", cfg, args, e, map[string]func(*config, []string, env) int{
		"list": drinkList, "add": drinkAdd, "rename": drinkRename,
	})
}

func drinkList(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "drink", "list", "drink list")
	c.formatFlag()
	if code, done := c.parse(args, 0); done {
		return code
	}
	if code, ok := c.connect(); !ok {
		return code
	}
	var ds []drinkRec
	if code := c.listAll("/api/drinks", &ds); code != 0 {
		return code
	}
	if c.asJSON() {
		return c.emit(orEmpty(ds))
	}
	var lines []string
	for _, d := range ds {
		lines = append(lines, d.line())
	}
	return printList(e, "no drinks", lines)
}

func drinkAdd(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "drink", "add", "drink add NAME")
	c.formatFlag()
	if code, done := c.parse(args, 1); done {
		return code
	}
	return c.saveDrink(http.MethodPost, "/api/drinks", c.args[0])
}

func drinkRename(cfg *config, args []string, e env) int {
	c := newAction(cfg, e, "drink", "rename", "drink rename ID NAME")
	c.formatFlag()
	if code, done := c.parse(args, 2); done {
		return code
	}
	id, err := idArg(c.args[0])
	if err != nil {
		return usageErr(e, "%v", err)
	}
	return c.saveDrink(http.MethodPut, fmt.Sprintf("/api/drinks/%d", id), c.args[1])
}

func (c *recordCmd) saveDrink(method, path, name string) int {
	if code, ok := c.connect(); !ok {
		return code
	}
	var d drinkRec
	if code := apiCall(c.e, c.client, method, c.base+path, map[string]string{"name": name}, &d); code != 0 {
		return code
	}
	if c.asJSON() {
		return c.emit(d)
	}
	_, _ = fmt.Fprintln(c.e.stdout, d.line())
	return 0
}
