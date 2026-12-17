package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/pflag"

	"github.com/thomasbach-dev/medewi/apijson"

	"github.com/thomasbach-dev/medewi/internal/cli"
)

// confirmWord is the word the person types to go on.
const confirmWord = "apply"

// applyForms names the forms of apply, for a usage error.
const applyForms = "apply needs exactly one of --set PATH=VALUE (or --json FILE), --confirm ID, --retry ID, --rollback ID, --close, --status"

// applyOpts is the parsed command line of apply.
type applyOpts struct {
	sets   map[string]string // the plan's body (from --set or --json)
	plan   bool              // --set or --json
	allow  bool              // --allow-out-of-range
	dryRun bool
	outDir string
	action string // "confirm", "retry", "rollback"
	id     string
	close  bool
	status bool
	yes    bool
	asJSON bool // --format json: print the plan or the status as one JSON document
}

// applyMain parses and runs apply.
func applyMain(cfg *config, args []string, e env) int {
	o, code, done := parseApply(cfg, args, e)
	if done {
		return code
	}
	client, err := cfg.client()
	if err != nil {
		return applyFail(e.stderr, 2, "%v", err)
	}
	c := &applyClient{client: client, base: strings.TrimRight(cfg.url, "/"), e: e}
	switch {
	case o.plan:
		return c.plan(o)
	case o.close:
		return c.closeOpen()
	case o.status:
		return c.status(o.outDir, o.asJSON)
	case o.action == "confirm":
		return c.confirm(o.id, o.yes)
	default:
		return c.restart(o.action, o.id, o.yes)
	}
}

func applyFail(w io.Writer, code int, format string, a ...any) int {
	return cli.Fail(w, "medewictl", code, format, a...)
}

// parseApply parses the command line. done is true when the caller
// returns code.
func parseApply(cfg *config, args []string, e env) (o applyOpts, code int, done bool) {
	fs := pflag.NewFlagSet("apply", pflag.ContinueOnError)
	fs.SetOutput(e.stderr)
	fs.Usage = func() {
		spec, _ := lookupCmd("settings", "apply")
		writeCmdHead(e.stderr, spec)
		fs.PrintDefaults()
		writeCmdTail(e.stderr, spec)
	}
	cfg.register(fs)
	var sets []string
	var jsonFile, confirmID, retryID, rollbackID, format string
	fs.StringArrayVar(&sets, "set", nil, "change the setting PATH to VALUE ('PATH=VALUE', split at the first =); repeatable; PATH as levabak show prints it (see medewictl settings apply --help)")
	fs.StringVar(&jsonFile, "json", "", "INPUT: send FILE (- for stdin) as the plan: one flat JSON object of strings, {\"PATH\": \"VALUE\"}; a key given twice: the last one wins; medewictl settings show writes one with every setting")
	fs.StringVar(&format, "format", "text", "OUTPUT: text, or json, the plan (with --dry-run) or the status as one JSON document; not the --json input")
	fs.BoolVar(&o.dryRun, "dry-run", false, "make the plan, show it, save the backup, and stop")
	fs.BoolVar(&o.allow, "allow-out-of-range", false, "take a value outside the range the menu offers; the plan marks it, with a warning")
	fs.StringVar(&o.outDir, "out", "", "directory for the pre-apply backup: the plan's dumps, the settings from before the apply (env "+envBackupDir+")")
	fs.StringVar(&confirmID, "confirm", "", "confirm the plan ID")
	fs.StringVar(&retryID, "retry", "", "open apply ID: send the new image again")
	fs.StringVar(&rollbackID, "rollback", "", "open apply ID: send the old image")
	fs.BoolVar(&o.close, "close", false, "close the open apply without a restore")
	fs.BoolVar(&o.status, "status", false, "show the current or last apply; with --out, save its pre-apply backup (not a new read of the machine)")
	fs.BoolVar(&o.yes, "yes", false, "do not ask: the barista has said yes to this plan (needs --confirm, --retry or --rollback)")
	if code, done := cli.Parse("medewictl", fs, args, e.stderr); done {
		return o, code, true
	}
	if fs.NArg() != 0 {
		return o, applyFail(e.stderr, 2, "apply takes no arguments, got %q", fs.Args()), true
	}
	usageErr := func(format string, a ...any) (applyOpts, int, bool) {
		return o, applyFail(e.stderr, 2, format, a...), true
	}
	if fs.Changed("set") && fs.Changed("json") {
		return usageErr("give --set or --json, not both")
	}
	o.plan = fs.Changed("set") || fs.Changed("json")
	forms := 0
	for _, on := range []bool{o.plan, fs.Changed("confirm"), fs.Changed("retry"), fs.Changed("rollback"), o.close, o.status} {
		if on {
			forms++
		}
	}
	if forms != 1 {
		return usageErr("%s", applyForms)
	}
	for _, f := range []struct{ name, id string }{{"confirm", confirmID}, {"retry", retryID}, {"rollback", rollbackID}} {
		if fs.Changed(f.name) {
			if f.id == "" {
				return usageErr("--%s needs an ID (the plan's id)", f.name)
			}
			if !isApplyID(f.id) {
				return usageErr("--%s wants an apply id, such as k3f9x2 (see medewictl settings apply --status); got %q", f.name, f.id)
			}
			o.action, o.id = f.name, f.id
		}
	}
	if !formatOK(format) {
		return usageErr("--format: want text or json, got %q", format)
	}
	o.asJSON = format == "json"
	if o.asJSON && !o.status && (!o.plan || !o.dryRun) {
		return usageErr("--format json goes with --dry-run (the plan) or --status; the other forms ask or restore, and print text")
	}
	if o.yes && o.action == "" {
		return usageErr("--yes needs --confirm ID, --retry ID or --rollback ID: a yes covers a plan that was shown")
	}
	if o.dryRun && !o.plan {
		return usageErr("--dry-run goes with --set or --json only")
	}
	if o.allow && !o.plan {
		return usageErr("--allow-out-of-range goes with --set or --json only: it belongs to the plan")
	}
	if fs.Changed("out") && !o.plan && !o.status {
		return usageErr("--out goes with --set, --json or --status only")
	}
	if o.plan && o.outDir == "" {
		o.outDir = os.Getenv(envBackupDir) // --status saves only with --out
	}
	if o.plan || o.status {
		if o.outDir == "-" {
			return usageErr("apply --out takes a directory; - is not taken here")
		}
	}
	switch {
	case fs.Changed("set"):
		o.sets = map[string]string{}
		for _, s := range sets {
			path, value, ok := strings.Cut(s, "=")
			if !ok || path == "" {
				return usageErr("--set %q: want PATH=VALUE", s)
			}
			if _, dup := o.sets[path]; dup {
				return usageErr("--set: the path %q is given twice; give each path once", path)
			}
			o.sets[path] = value
		}
	case fs.Changed("json"):
		var err error
		if o.sets, err = readPlanFile(jsonFile, e.stdin); err != nil {
			return usageErr("--json %s: %v", jsonFile, err)
		}
	}
	return o, 0, false
}

// applyIDAlphabet and applyIDLen are the form of an apply id, as medewid
// makes them (daemon.ApplyIDAlphabet and daemon.ApplyIDLen; a test keeps
// them equal without linking the daemon into this binary).
const (
	applyIDAlphabet = "abcdefghjkmnpqrstuvwxyz23456789"
	applyIDLen      = 6
)

// isApplyID reports whether s has the form of an apply id: applyIDLen
// characters from applyIDAlphabet.
func isApplyID(s string) bool {
	if len(s) != applyIDLen {
		return false
	}
	for _, c := range s {
		if !strings.ContainsRune(applyIDAlphabet, c) {
			return false
		}
	}
	return true
}

// readPlanFile reads a plan's body: one flat JSON object of strings.
func readPlanFile(name string, stdin io.Reader) (map[string]string, error) {
	var b []byte
	var err error
	if name == "-" {
		b, err = io.ReadAll(stdin)
	} else {
		b, err = os.ReadFile(name)
	}
	if err != nil {
		return nil, err
	}
	var m map[string]string
	if err := json.Unmarshal(b, &m); err != nil || m == nil {
		if path, ok := notString(b); ok {
			return nil, fmt.Errorf(`%q: the value must be a string, such as "on" or "45" (want one JSON object of strings, {"PATH": "VALUE", ...})`, path)
		}
		return nil, errors.New(`want one JSON object of strings, {"PATH": "VALUE", ...}`)
	}
	return m, nil
}

// notString returns the first path, in sort order, of a JSON object whose
// value is no string (true, 45); ok is false when b is no such object.
func notString(b []byte) (path string, ok bool) {
	var raw map[string]json.RawMessage
	if json.Unmarshal(b, &raw) != nil {
		return "", false
	}
	var bad []string
	for p, v := range raw {
		var s string
		if json.Unmarshal(v, &s) != nil {
			bad = append(bad, p)
		}
	}
	if len(bad) == 0 {
		return "", false
	}
	slices.Sort(bad)
	return bad[0], true
}

// applyClient talks to medewid's apply API.
type applyClient struct {
	client *http.Client
	base   string
	e      env
}

func (c *applyClient) fail(format string, a ...any) int {
	return applyFail(c.e.stderr, 1, format, a...)
}

func (c *applyClient) out(s string) { _, _ = io.WriteString(c.e.stdout, s) }

// apiError is the daemon's error text of an answer, or the body.
func apiError(body []byte) string {
	var r struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &r) != nil || r.Error == "" {
		return string(bytes.TrimSpace(body))
	}
	return r.Error
}

func idPath(id string) string { return "/api/apply/" + url.PathEscape(id) }

// plan makes a plan, saves its backup, shows it, and with a yes confirms it.
func (c *applyClient) plan(o applyOpts) int {
	u := c.base + "/api/apply/plan"
	if o.allow {
		u += "?allow_out_of_range=1"
	}
	resp, body, err := postJSON(c.client, u, o.sets)
	if err != nil {
		return c.fail("%v", err)
	}
	if resp.StatusCode != http.StatusOK {
		code := c.fail("plan refused (%s): %s", resp.Status, apiError(body))
		if resp.StatusCode == http.StatusBadRequest {
			c.fail(`paths are those of "levabak show"; see medewictl settings apply --help`)
		}
		return code
	}
	var p apijson.Apply
	if err := json.Unmarshal(body, &p); err != nil || p.ID == "" {
		return c.fail("plan: cannot read the answer: %s", bytes.TrimSpace(body))
	}
	backupLine, oldImage, code := c.saveBackup(p.ID, p.Firmware, o.outDir, "the settings as they are now")
	if code != 0 {
		return code
	}
	if o.asJSON { // the record on stdout; the note on the backup is for the person
		_, _ = io.WriteString(c.e.stderr, backupLine)
		return emitJSON(c.e, p)
	}
	sum := planText(p, c.e.now()) + backupLine + costText(p)
	if o.dryRun {
		c.out(sum)
		c.out(fmt.Sprintf("dry run: nothing applied. Next: medewictl settings apply --confirm %s (asks at the terminal), "+
			"or after the person's yes: medewictl settings apply --confirm %s --yes\n", p.ID, p.ID))
		return 0
	}
	hint := fmt.Sprintf("no terminal to ask on: plan %s was not applied. "+
		"Run with --dry-run, show the plan, and after a yes run: medewictl settings apply --confirm %s --yes", p.ID, p.ID)
	if code := c.ask(sum, hint); code != 0 {
		return code
	}
	return c.start("confirm", p.ID, oldImage)
}

// saveBackup fetches the plan's two dumps (the pre-apply backup) and
// writes them into dir; both names carry firmware, the plan's. what says
// what the dumps hold, for the line. It returns the backup line and the
// old image's path ("" without dir).
func (c *applyClient) saveBackup(id, firmware, dir, what string) (line, oldImage string, code int) {
	if dir == "" {
		return "pre-apply backup: kept in medewid; save it with medewictl settings apply --status --out DIR\n", "", 0
	}
	type dump struct {
		ext  string
		body []byte
	}
	var dumps []dump
	for _, k := range []struct{ name, ext string }{{"mcu", "mcu.txt"}, {"mcm", "mcm.hex"}} {
		resp, body, err := get(c.client, c.base+idPath(id)+"/backup/"+k.name)
		if err != nil {
			return "", "", c.fail("backup %s: %v", k.name, err)
		}
		if resp.StatusCode != http.StatusOK {
			return "", "", c.fail("backup %s (%s): %s", k.name, resp.Status, apiError(body))
		}
		dumps = append(dumps, dump{k.ext, body})
	}
	stem := filepath.Join(dir, strings.TrimSuffix(backupName(c.e.now(), firmware, "pre-apply-"+id, "x"), ".x"))
	for _, d := range dumps {
		path := stem + "." + d.ext
		if err := writeAtomic(path, d.body); err != nil {
			return "", "", c.fail("backup: %v", err)
		}
		if d.ext == "mcm.hex" {
			oldImage = path
		}
	}
	return "pre-apply backup (" + what + "): " + stem + ".{mcu.txt,mcm.hex}\n", oldImage, 0
}

// planText is the plan: its id, firmware, run-out time with the time
// left from now, and changes.
func planText(p apijson.Apply, now time.Time) string {
	var b strings.Builder
	fmt.Fprintf(&b, "plan %s (firmware %s)", p.ID, p.Firmware)
	if p.Expires != nil {
		fmt.Fprintf(&b, ", good until %s %s", p.Expires.Local().Format(time.TimeOnly), leftText(p.Expires.Sub(now)))
	}
	b.WriteString("\n")
	b.WriteString(changesText(p.Changes))
	return b.String()
}

// leftText is the time a plan has left, in whole minutes rounded up (a
// fresh plan, read a moment after medewid made it, shows 15 min).
func leftText(d time.Duration) string {
	switch {
	case d <= 0:
		return "(ran out)"
	case d < time.Minute:
		return "(under a minute)"
	}
	return fmt.Sprintf("(%d min)", (d+time.Minute-1)/time.Minute)
}

// changesText lists the changes, one per line, and says so when none of
// them changes anything. Values are the menu's forms (old_menu,
// new_menu) where medewid sends them, else the MCu's text (old, new).
func changesText(cs []apijson.Change) string {
	width := 0
	for _, ch := range cs {
		width = max(width, len([]rune(ch.Path)))
	}
	var b strings.Builder
	changed := false
	outside := 0
	for _, ch := range cs {
		pad := strings.Repeat(" ", width-len([]rune(ch.Path)))
		mark := ""
		if ch.OutOfRange != "" {
			mark = "   OUT OF RANGE: the menu offers " + ch.OutOfRange
			outside++
		}
		// The menu's forms where medewid sends them; they carry the word.
		old, nw, word := ch.Old, ch.New, ch.Word
		if ch.NewMenu != "" {
			old, nw, word = ch.OldMenu, ch.NewMenu, false
		}
		switch {
		case ch.AlreadySet && word:
			fmt.Fprintf(&b, "  %s%s   %s (already set: stored as %s)%s\n", ch.Path, pad, old, nw, mark)
			continue
		case ch.AlreadySet:
			fmt.Fprintf(&b, "  %s%s   %s (already set)%s\n", ch.Path, pad, nw, mark)
			continue
		}
		changed = true
		if old == "" {
			old = "(not shown)"
		}
		note := ""
		if word {
			note = " (the number stored; the menu shows a word for it)"
		}
		fmt.Fprintf(&b, "  %s%s   %s -> %s%s%s\n", ch.Path, pad, old, nw, note, mark)
	}
	if !changed {
		b.WriteString("nothing changes; the image is written back as it is\n")
	}
	b.WriteString(outOfRangeWarning(outside))
	return b.String()
}

// outOfRangeWarning is the warning for n changes outside the range the
// menu offers; empty for none.
func outOfRangeWarning(n int) string {
	switch n {
	case 0:
		return ""
	case 1:
		return "warning: 1 value outside the range the menu offers (--allow-out-of-range); how the firmware treats it is not known\n"
	}
	return fmt.Sprintf("warning: %d values outside the range the menu offers (--allow-out-of-range); how the firmware treats them is not known\n", n)
}

// outOfRange counts the changes marked outside the range the menu offers.
func outOfRange(cs []apijson.Change) int {
	n := 0
	for _, ch := range cs {
		if ch.OutOfRange != "" {
			n++
		}
	}
	return n
}

// resetText is what any restore costs.
const resetText = `This resets the controller. The machine is away for about a minute
and comes back as after a power-on: it heats, and cold mode is lost.
`

// costText is what the plan costs.
func costText(p apijson.Apply) string {
	s := resetText
	switch p.Power {
	case "eco", "standby":
		s += fmt.Sprintf("Power is %s now; medewid switches back to %s afterwards.\n", p.Power, p.Power)
	case "cold":
		s += "The machine is in cold mode; cold mode will be lost.\n"
	case "active":
	default:
		s += "The power state is not known; medewid does not switch it back.\n"
	}
	if p.Blind {
		s += "medewid cannot see whether a program runs.\n"
	}
	return s + "If it fails, nothing is restored by itself: you choose retry, rollback\nor close.\n"
}

// ask shows sum and the question on the terminal in one write. Standard
// output gets sum too, right after that write and before the answer is
// read, unless it is the terminal. It returns 0 for a yes. noTTY is the
// refusal when there is no terminal.
func (c *applyClient) ask(sum, noTTY string) int {
	t, err := c.e.tty()
	if err != nil {
		c.out(sum)
		return c.fail("%s", noTTY)
	}
	defer func() { _ = t.Close() }()
	_, werr := fmt.Fprintf(t, "%sType %q to go on: ", sum, confirmWord)
	if !c.e.stdoutTerminal {
		c.out(sum)
	}
	if werr != nil {
		return c.fail("write to the terminal: %v: not applied", werr)
	}
	line, _ := bufio.NewReader(t).ReadString('\n')
	if strings.TrimSpace(line) != confirmWord {
		return c.fail("not applied: no yes")
	}
	return 0
}

// getApply fetches the current or last apply; nil with a nil error for none.
func (c *applyClient) getApply() (*apijson.Apply, error) {
	resp, body, err := get(c.client, c.base+"/api/apply")
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", resp.Status, apiError(body))
	}
	var a apijson.Apply
	if err := json.Unmarshal(body, &a); err != nil {
		return nil, fmt.Errorf("cannot read the answer: %w", err)
	}
	return &a, nil
}

// ranOut is the refusal of a plan that medewid no longer holds.
func (c *applyClient) ranOut(id string) int {
	return c.fail("plan %s is gone: it ran out (a plan is good for 15 minutes) or a newer plan replaced it; run the command again for a new plan", id)
}

// confirm confirms the plan id. It shows the plan medewid holds first:
// with yes it prints it (so what was confirmed is in the output), without
// it asks.
func (c *applyClient) confirm(id string, yes bool) int {
	p, err := c.getApply()
	if err != nil {
		return c.fail("%v", err)
	}
	switch {
	case p != nil && p.ID == id && p.State != "planned":
		return c.fail("apply %s was already confirmed; see: medewictl settings apply --status", id)
	case p == nil || p.ID != id:
		return c.ranOut(id)
	}
	sum := planText(*p, c.e.now()) + costText(*p)
	if yes {
		c.out(sum)
	} else {
		hint := fmt.Sprintf("no terminal to ask on: plan %s was not applied. "+
			"After a yes to the plan shown by --dry-run, run: medewictl settings apply --confirm %s --yes", id, id)
		if code := c.ask(sum, hint); code != 0 {
			return code
		}
	}
	return c.start("confirm", id, "")
}

// restart is retry or rollback of the open apply id.
func (c *applyClient) restart(action, id string, yes bool) int {
	what := "the new image again (the settings of the plan)"
	if action == "rollback" {
		what = "the old image (the settings before the apply)"
	}
	sum := fmt.Sprintf("%s %s: medewid sends %s.\n", action, id, what)
	if action == "retry" {
		// The new image carries the plan's values; a rollback sends the old
		// ones, so it has nothing to warn about. The retry does not depend
		// on the plan, but the question says so when it could not be read.
		if p, err := c.getApply(); err == nil && p != nil && p.ID == id {
			sum += outOfRangeWarning(outOfRange(p.Changes))
		} else {
			sum += "note: the apply could not be read; values outside the menu's range, if any, are not shown here\n"
		}
	}
	sum += resetText
	if yes {
		c.out(sum)
	} else {
		hint := fmt.Sprintf("no terminal to ask on: nothing was sent. After a yes, run: medewictl settings apply --%s %s --yes", action, id)
		if code := c.ask(sum, hint); code != 0 {
			return code
		}
	}
	return c.start(action, id, "")
}

// start posts confirm, retry or rollback and follows the apply to its end.
func (c *applyClient) start(action, id, oldImage string) int {
	resp, body, err := postJSON(c.client, c.base+idPath(id)+"/"+action, struct{}{})
	if err != nil {
		return c.fail("%s: %v", action, err)
	}
	if resp.StatusCode != http.StatusAccepted {
		code := c.fail("%s refused (%s): %s", action, resp.Status, apiError(body))
		if action == "confirm" && resp.StatusCode == http.StatusNotFound {
			return c.ranOut(id)
		}
		return code
	}
	return c.follow(id, oldImage)
}

// follow polls the apply, prints each new step once, and ends when it is
// closed or open.
func (c *applyClient) follow(id, oldImage string) int {
	printed, fails := 0, 0
	for first := true; ; first = false {
		if !first {
			time.Sleep(c.e.pollEvery)
		}
		a, err := c.getApply()
		if err == nil && a == nil {
			err = errors.New("no apply")
		}
		if err != nil {
			if fails++; fails >= 3 {
				return c.fail("lost medewid; the apply runs on: medewictl settings apply --status")
			}
			continue
		}
		fails = 0
		if a.ID != id {
			return c.fail("medewid shows apply %s, not %s; see medewictl settings apply --status", a.ID, id)
		}
		printed = min(printed, len(a.Steps))
		for _, s := range a.Steps[printed:] {
			c.out(s.Text + "\n")
		}
		printed = len(a.Steps)
		switch a.State {
		case "running":
		case "closed":
			c.out(messageLine(*a))
			return c.closedEnd(*a)
		case "open":
			c.out(messageLine(*a))
			c.openEnd(c.e.stderr, *a, oldImage)
			return 1
		default:
			return c.fail("unexpected state %s; see: medewictl settings apply --status", a.State)
		}
	}
}

// messageLine is the closing message as a line, or "" when there is none
// or it is the last step already (medewid stores it as one).
func messageLine(a apijson.Apply) string {
	if a.Message == "" || (len(a.Steps) > 0 && a.Steps[len(a.Steps)-1].Text == a.Message) {
		return ""
	}
	return a.Message + "\n"
}

// closedEnd maps a closed apply's result to the exit code.
func (c *applyClient) closedEnd(a apijson.Apply) int {
	for _, f := range a.Findings {
		c.out("finding: " + f + "\n")
	}
	switch a.Result {
	case "applied", "rolled-back":
		return 0
	case "applied-unchecked":
		_, _ = fmt.Fprintln(c.e.stderr, "medewictl: warning: the image was sent and read back, but the settings as the machine shows them were not checked; look at them with medewictl settings backup and levabak show")
		return 0
	}
	return 1
}

// openEnd says that the apply is open and what to do.
func (c *applyClient) openEnd(w io.Writer, a apijson.Apply, oldImage string) {
	retry := fmt.Sprintf("  medewictl settings apply --retry %s      send the new settings again\n", a.ID)
	rollback := fmt.Sprintf("  medewictl settings apply --rollback %s   send the old settings\n", a.ID)
	lines := retry + rollback
	if a.Advice == "rollback" {
		rollback = fmt.Sprintf("  medewictl settings apply --rollback %s   send the old settings (advised: the bootloader refused the image)\n", a.ID)
		lines = rollback + retry
	}
	if a.Advice == "" {
		lines = "Either way works here: --retry sends the new settings, --rollback the old ones.\n" + lines
	}
	_, _ = fmt.Fprintf(w, "The apply %s is open. The machine may show wrong settings.\n%s"+
		"  medewictl settings apply --close             close it, after a repair by other means\n"+
		"To see what the machine holds now: medewictl settings backup --out DIR, then levabak diff with the pre-apply backup.\n", a.ID, lines)
	if oldImage != "" {
		_, _ = fmt.Fprintf(w, "The old image: %s\n", oldImage)
	}
}

// closeOpen closes the open apply without a restore.
func (c *applyClient) closeOpen() int {
	resp, body, err := postJSON(c.client, c.base+"/api/apply/close", struct{}{})
	if err != nil {
		return c.fail("close: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		return c.fail("close refused (%s): %s", resp.Status, apiError(body))
	}
	var a apijson.Apply
	if err := json.Unmarshal(body, &a); err != nil {
		return c.fail("close: cannot read the answer: %s", bytes.TrimSpace(body))
	}
	c.out(a.Message + "\n")
	return 0
}

// status prints the current or last apply; with dir it saves its dumps.
func (c *applyClient) status(dir string, asJSON bool) int {
	a, err := c.getApply()
	if err != nil {
		return c.fail("%v", err)
	}
	if asJSON {
		if a == nil { // none: the document is null
			return emitJSON(c.e, nil)
		}
		if dir != "" {
			line, _, code := c.saveBackup(a.ID, a.Firmware, dir, "the settings from before the apply")
			if code != 0 {
				return code
			}
			_, _ = io.WriteString(c.e.stderr, line)
		}
		return emitJSON(c.e, a)
	}
	if a == nil {
		c.out("no apply\n")
		return 0
	}
	if a.State == "planned" {
		c.out(planText(*a, c.e.now()) + costText(*a))
	} else {
		var b strings.Builder
		fmt.Fprintf(&b, "apply %s (firmware %s): %s", a.ID, a.Firmware, a.State)
		if a.Action != "" {
			fmt.Fprintf(&b, ", %s", a.Action)
		}
		if a.Result != "" && a.State == "closed" {
			fmt.Fprintf(&b, ", %s", a.Result)
		}
		b.WriteString("\n" + changesText(a.Changes))
		for _, s := range a.Steps {
			fmt.Fprintf(&b, "%s %s\n", s.At.Local().Format(time.TimeOnly), s.Text)
		}
		b.WriteString(messageLine(*a))
		if a.FirstOpen != "" && a.FirstOpen != a.Message {
			b.WriteString("first open because: " + a.FirstOpen + "\n")
		}
		for _, f := range a.Findings {
			b.WriteString("finding: " + f + "\n")
		}
		c.out(b.String())
		if a.State == "open" {
			c.openEnd(c.e.stdout, *a, "")
		}
	}
	if dir != "" {
		line, _, code := c.saveBackup(a.ID, a.Firmware, dir, "the settings from before the apply")
		if code != 0 {
			return code
		}
		c.out(line)
	}
	return 0
}
