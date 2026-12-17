package main

import (
	"encoding/json"
	"strings"
	"testing"
)

const limitRange = "0.2–1.0 g (menu, 2026-12-07)"

// outOfRangePlan is a plan made with the override: one change outside
// its range, one inside.
func outOfRangePlan() tApply {
	p := testPlan()
	p.Allow = true
	p.Changes = []tChange{
		{Path: "PID 1/Eco", Old: "77.0°", New: "79.0°"},
		{Path: "Profiles/Limit", Old: "0.2g", New: "1.5g", OutOfRange: limitRange},
	}
	return p
}

const (
	limitLine   = "  Profiles/Limit   0.2g -> 1.5g   OUT OF RANGE: the menu offers " + limitRange + "\n"
	rangeWarn   = "warning: 1 value outside the range the menu offers (--allow-out-of-range); how the firmware treats it is not known\n"
	ecoLineWide = "  PID 1/Eco        77.0° -> 79.0°\n"
)

func TestApplyOutOfRange(t *testing.T) {
	// The flag goes to medewid; the plan shows the mark and the warning.
	f, srv := newFake(t)
	f.plan = outOfRangePlan()
	code, stdout, stderr := execApply(t, srv, nil, "settings", "apply", "--dry-run", "--allow-out-of-range", "--set", "Profiles/Limit=1.5")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if f.planQ != "allow_out_of_range=1" {
		t.Errorf("query %q", f.planQ)
	}
	inOrder(t, stdout, ecoLineWide, limitLine, rangeWarn, "This resets the controller.")

	// Without the flag, no query.
	f, srv = newFake(t)
	if code, _, stderr := execApply(t, srv, nil, "settings", "apply", "--dry-run", "--set", "PID 1/Eco=79"); code != 0 || f.planQ != "" {
		t.Errorf("exit %d, query %q, stderr %q", code, f.planQ, stderr)
	}

	// --format json: the fields.
	f, srv = newFake(t)
	f.plan = outOfRangePlan()
	code, stdout, _ = execApply(t, srv, nil, "settings", "apply", "--dry-run", "--format", "json", "--allow-out-of-range", "--set", "Profiles/Limit=1.5")
	var doc struct {
		Allow   bool `json:"allow_out_of_range"`
		Changes []struct {
			OutOfRange string `json:"out_of_range"`
		} `json:"changes"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); code != 0 || err != nil {
		t.Fatalf("exit %d, %v: %s", code, err, stdout)
	}
	if !doc.Allow || len(doc.Changes) != 2 || doc.Changes[1].OutOfRange != limitRange || doc.Changes[0].OutOfRange != "" {
		t.Errorf("doc %+v", doc)
	}

	// The question on the terminal shows them, at the plan and at a
	// confirm by id.
	f, srv = newFake(t)
	f.plan = outOfRangePlan()
	tty := newTTY("apply\n")
	if code, _, stderr := execApply(t, srv, tty, "settings", "apply", "--allow-out-of-range", "--set", "Profiles/Limit=1.5"); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if len(tty.writes) != 1 {
		t.Fatalf("tty %q", tty.writes)
	}
	inOrder(t, tty.writes[0], limitLine, rangeWarn, `Type "apply"`)

	f, srv = newFake(t)
	f.polls = append([]any{outOfRangePlan()}, goodPolls()...)
	tty = newTTY("apply\n")
	if code, _, stderr := execApply(t, srv, tty, "settings", "apply", "--confirm", testID); code != 0 {
		t.Fatalf("confirm: exit %d, stderr %q", code, stderr)
	}
	inOrder(t, strings.Join(tty.writes, ""), limitLine, rangeWarn, `Type "apply"`)
}

// The question before --retry repeats the warning: the new image carries
// the out-of-range values. --rollback sends the old image: no warning.
func TestApplyOutOfRangeRetry(t *testing.T) {
	for _, tc := range []struct {
		form string
		warn bool
	}{{"retry", true}, {"rollback", false}} {
		f, srv := newFake(t)
		open := outOfRangePlan()
		open.State = "open"
		f.polls = append([]any{open}, goodPolls()...)
		if !tc.warn { // a rollback reads no plan for its question: this poll is for the follow
			open.State = "running"
			f.polls = append([]any{open}, goodPolls()...)
		}
		tty := newTTY("apply\n")
		if code, _, stderr := execApply(t, srv, tty, "settings", "apply", "--"+tc.form, testID); code != 0 {
			t.Fatalf("%s: exit %d, stderr %q", tc.form, code, stderr)
		}
		if len(tty.writes) != 1 {
			t.Fatalf("%s: tty %q", tc.form, tty.writes)
		}
		if got := strings.Contains(tty.writes[0], rangeWarn); got != tc.warn {
			t.Errorf("%s: warning shown %v, want %v: %q", tc.form, got, tc.warn, tty.writes[0])
		}
		if tc.warn {
			inOrder(t, tty.writes[0], rangeWarn, "This resets the controller.", `Type "apply"`)
		}
	}
}

func TestApplyOutOfRangeUsage(t *testing.T) {
	for _, args := range [][]string{
		{"--confirm", testID, "--allow-out-of-range"},
		{"--retry", testID, "--allow-out-of-range"},
		{"--rollback", testID, "--allow-out-of-range"},
		{"--status", "--allow-out-of-range"},
		{"--close", "--allow-out-of-range"},
	} {
		f, srv := newFake(t)
		code, _, stderr := execApply(t, srv, newTTY("apply\n"), append([]string{"settings", "apply"}, args...)...)
		if code != 2 || !strings.Contains(stderr, "--allow-out-of-range goes with --set or --json") {
			t.Errorf("%v: exit %d, stderr %q", args, code, stderr)
		}
		if c := f.seen(); len(c) != 0 {
			t.Errorf("%v: sent %v", args, c)
		}
	}
}

// A retry whose apply cannot be read says so in the question: no silent
// gap where the warning would be.
func TestApplyRetryUnreadPlanNote(t *testing.T) {
	f, srv := newFake(t)
	other := outOfRangePlan()
	other.ID, other.State = "zzzzzz", "open"
	f.polls = []any{other}
	tty := newTTY("no\n")
	_, _, _ = execApply(t, srv, tty, "settings", "apply", "--retry", testID)
	if len(tty.writes) != 1 {
		t.Fatalf("tty %q", tty.writes)
	}
	inOrder(t, tty.writes[0], "note: the apply could not be read", "This resets the controller.")
	if strings.Contains(tty.writes[0], rangeWarn) {
		t.Errorf("warning for another apply: %q", tty.writes[0])
	}
}
