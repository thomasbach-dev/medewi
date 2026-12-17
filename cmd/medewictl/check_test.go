package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func checkDoc(problems string) map[string]string {
	return map[string]string{"/api/check": `{"since":"2026-11-23T10:00:00Z","problems":[` + problems + `]}`}
}

func runCheck(t *testing.T, problems string, args ...string) (int, string, string, *invServer) {
	t.Helper()
	srv := newInvServer(t, checkDoc(problems))
	code, out, errs := execAt(t, srv, append([]string{"check"}, args...)...)
	return code, out, errs, srv
}

func TestCheckKinds(t *testing.T) {
	tests := []struct {
		name, problem, want string
	}{
		{
			"coffee-no-batch", `{"kind":"coffee-no-batch","coffee_id":3,"coffee_name":"Avenir","reason":"x"}`,
			"coffee #3 (Avenir): no batch\n" +
				"  - you opened a package?  batch open 3\n",
		},
		{
			"batch-no-doses with recipe", `{"kind":"batch-no-doses","coffee_id":1,"coffee_name":"Avenir","batch_id":2,"recipe_id":7,"shot_ids":[212],"reason":"0 doses left"}`,
			"batch #2 (Avenir): 0 doses left\n" +
				"  - shots from before the portioning have no recipe; linking\n" +
				"    them does not change the doses:\n" +
				"      brew move 212 --to 7\n" +
				"  - dose count off? batch correct 2 --by=N\n" +
				"  - bag is empty?   batch finish 2\n",
		},
		{
			"batch-no-doses, more shots", `{"kind":"batch-no-doses","coffee_name":"Avenir","batch_id":2,"recipe_id":7,"shot_ids":[5,4],"more_shots":3,"reason":"-2 doses left"}`,
			"batch #2 (Avenir): -2 doses left\n" +
				"  - shots from before the portioning have no recipe; linking\n" +
				"    them does not change the doses:\n" +
				"      brew move 5 --to 7\n" +
				"      brew move 4 --to 7\n" +
				"      ... and 3 more\n" +
				"  - dose count off? batch correct 2 --by=N\n" +
				"  - bag is empty?   batch finish 2\n",
		},
		{
			"batch-no-doses without recipe: no shot list", `{"kind":"batch-no-doses","coffee_name":"Avenir","batch_id":2,"reason":"0 doses left"}`,
			"batch #2 (Avenir): 0 doses left\n" +
				"  - dose count off? batch correct 2 --by=N\n" +
				"  - bag is empty?   batch finish 2\n",
		},
		{
			"batch-unportioned", `{"kind":"batch-unportioned","coffee_name":"Avenir","batch_id":5,"reason":"x"}`,
			"batch #5 (Avenir): opened but not portioned\n" +
				"  - counted the doses?  batch portion 5 --grams-in G --basket TEXT --doses N\n",
		},
		{
			"batch-no-recipe", `{"kind":"batch-no-recipe","coffee_name":"Avenir","batch_id":5,"reason":"x"}`,
			"batch #5 (Avenir): no recipe\n" +
				"  - recipe add --batch 5 --drink ID --temp C --grind TEXT --out G --profile ID\n",
		},
		{
			"shots-unlinked", `{"kind":"shots-unlinked","shot_ids":[9,8],"more_shots":2,"reason":"x"}`,
			"4 shots linked to no recipe\n" +
				"  - brew move 9 --to RECIPE   (recipe list shows the ids)\n" +
				"  - brew move 8 --to RECIPE   (recipe list shows the ids)\n" +
				"  ... and 2 more\n",
		},
		{
			"spec-not-ok", `{"kind":"spec-not-ok","reason":"the machine spec does not match"}`,
			"the machine spec does not match\n  - machine status\n",
		},
		{
			"apply-open", `{"kind":"apply-open","reason":"an apply is still open"}`,
			"an apply is still open\n  - settings apply --status\n",
		},
		{
			"read-stale", `{"kind":"read-stale","reason":"the machine read is old"}`,
			"the machine read is old\n  - machine read\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, out, errs, _ := runCheck(t, tt.problem)
			if code != 1 || out != tt.want || errs != "" {
				t.Errorf("exit %d, stderr %q, stdout:\n%s\nwant:\n%s", code, errs, out, tt.want)
			}
		})
	}
}

func TestCheckOneShotUnlinked(t *testing.T) {
	_, out, _, _ := runCheck(t, `{"kind":"shots-unlinked","shot_ids":[9],"reason":"x"}`)
	if !strings.HasPrefix(out, "1 shot linked to no recipe\n") {
		t.Errorf("stdout %q", out)
	}
}

func TestCheckEmptyReasonFallsBackToKind(t *testing.T) {
	code, out, _, _ := runCheck(t, `{"kind":"read-stale"}`)
	if code != 1 || out != "read-stale\n  - machine read\n" {
		t.Errorf("exit %d, stdout %q", code, out)
	}
}

func TestCheckClean(t *testing.T) {
	code, out, errs, _ := runCheck(t, "")
	if code != 0 || out != "nothing to check: all in order\n" || errs != "" {
		t.Errorf("exit %d, stderr %q, stdout %q", code, errs, out)
	}
}

func TestCheckSeveralProblems(t *testing.T) {
	code, out, _, _ := runCheck(t, `{"kind":"read-stale","reason":"a"},{"kind":"apply-open","reason":"b"}`)
	if code != 1 || out != "a\n  - machine read\nb\n  - settings apply --status\n" {
		t.Errorf("exit %d, stdout %q", code, out)
	}
}

func TestCheckDaemonError(t *testing.T) {
	srv := newInvServer(t, checkDoc(""))
	srv.getCodes = map[string]int{"/api/check": 500}
	code, out, errs := execAt(t, srv, "check")
	if code != 1 || out != "" || !strings.HasPrefix(errs, "medewictl: ") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out, errs)
	}
}

func TestCheckSince(t *testing.T) {
	_, _, _, srv := runCheck(t, "", "--since", "2026-12-01 00:00 UTC")
	if got := srv.seen()[0].path; got != "/api/check?since=2026-12-01T00:00:00Z" {
		t.Errorf("request %q", got)
	}
}

func TestCheckNoSince(t *testing.T) {
	_, _, _, srv := runCheck(t, "")
	if got := srv.seen()[0].path; got != "/api/check" {
		t.Errorf("request %q: the daemon's 14 days apply", got)
	}
}

func TestCheckBadSince(t *testing.T) {
	srv := newInvServer(t, checkDoc(""))
	code, out, errs := execAt(t, srv, "check", "--since", "nonsense")
	if code != 2 || out != "" || !strings.Contains(errs, "--since") || len(srv.seen()) != 0 {
		t.Errorf("exit %d, stdout %q, stderr %q, requests %v", code, out, errs, srv.seen())
	}
}

func TestCheckJSON(t *testing.T) {
	p := `{"kind":"read-stale","reason":"the machine read is old"}`
	code, out, errs, _ := runCheck(t, p, "--format", "json")
	if code != 1 || errs != "" {
		t.Errorf("exit %d, stderr %q", code, errs)
	}
	var got struct {
		Since    string `json:"since"`
		Problems []struct{ Kind, Reason string }
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if got.Since != "2026-11-23T10:00:00Z" || len(got.Problems) != 1 || got.Problems[0].Kind != "read-stale" {
		t.Errorf("document %s", out)
	}
	code, out, _, _ = runCheck(t, "", "--format", "json")
	if code != 0 || !strings.Contains(out, `"problems": []`) {
		t.Errorf("clean json: exit %d, %s", code, out)
	}
}
