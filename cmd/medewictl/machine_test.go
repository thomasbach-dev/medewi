package main

import (
	"strings"
	"testing"
)

const readBody = `{"id":3,"read_at":"2026-12-07T21:19:00Z","last_seen_at":"2026-12-07T21:40:00Z","origin":"request",` +
	`"firmware":"3.2","in_use":1,"setpoint_c":93,"slots":[` +
	`{"slot":1,"label":"TEST A","profile_id":1,"profile_name":"TEST A","profile_archived":false},` +
	`{"slot":2,"label":"TEST B","profile_id":2,"profile_name":"soak, 2 s shorter","profile_archived":true},` +
	`{"slot":3,"label":"","profile_id":null,"profile_name":"","profile_archived":false},` +
	`{"slot":4,"label":"","profile_id":null,"profile_name":"","profile_archived":false}],` +
	`"shared":{"execute_pi":true,"execute_shot":true,"drop_ends_pi":false,"limit_g":0.4,"flood_bar":0.5,"flood_pump_deg":0},` +
	`"doses":[{"name":"Ristretto","volume_ml":30,"in_g":0,"out_g":0,"ratio":0},` +
	`{"name":"Espresso","volume_ml":45,"in_g":0,"out_g":0,"ratio":0}]}`

func readLines(t *testing.T) string {
	return "read #3  " + local(t, "2026-12-07T21:19:00Z") + "  (request)  firmware 3.2  last seen " + local(t, "2026-12-07T21:40:00Z") + "\n" +
		"    in use: slot 1   setpoint: 93.0 °C\n" +
		"    slot 1  TEST A     profile #1 \"TEST A\"\n" +
		"    slot 2  TEST B     profile #2 \"soak, 2 s shorter\" (archived)\n" +
		"    slot 3  (empty)\n" +
		"    slot 4  (empty)\n" +
		"    execute PI: on   execute shot: on   drop ends PI: off (limit 0.4 g)\n" +
		"    flood: 0.5 bar, pump power -\n" +
		"    doses: Ristretto 30 ml, Espresso 45 ml\n"
}

func TestMachineRead(t *testing.T) {
	srv := newInvServer(t, nil)
	srv.reply = `{"read":` + readBody + `,"changed":true}`
	code, out, errs := execAt(t, srv, "machine", "read")
	if code != 0 {
		t.Fatalf("exit %d, %s", code, errs)
	}
	r := srv.seen()[0]
	if r.method != "POST" || r.path != "/api/machine/read" || strings.TrimSpace(r.body) != "{}" {
		t.Errorf("sent %+v", r)
	}
	if want := readLines(t) + "changed\n"; out != want {
		t.Errorf("stdout %q, want %q", out, want)
	}

	srv.reply = `{"read":` + readBody + `,"changed":false}`
	_, out, _ = execAt(t, srv, "machine", "read")
	if want := readLines(t) + "unchanged since " + local(t, "2026-12-07T21:19:00Z") + "\n"; out != want {
		t.Errorf("unchanged: stdout %q, want %q", out, want)
	}
}

func TestMachineShow(t *testing.T) {
	srv := newInvServer(t, map[string]string{"/api/machine": `{"read":` + readBody + `,"stale":false,"stale_label":"","last_refusal":null}`})
	code, out, errs := execAt(t, srv, "machine", "show")
	if code != 0 || out != readLines(t) {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out, errs)
	}

	srv = newInvServer(t, map[string]string{"/api/machine": `{"read":` + readBody + `,"stale":true,"stale_label":"TEST C",` +
		`"last_refusal":{"at":"2026-12-07T21:10:00Z","message":"the machine is released"}}`})
	_, out, _ = execAt(t, srv, "machine", "show")
	want := readLines(t) +
		"    STALE: the machine names profile \"TEST C\", which is in no slot of this read\n" +
		"    last refusal " + local(t, "2026-12-07T21:10:00Z") + ": the machine is released\n"
	if out != want {
		t.Errorf("stale: stdout %q, want %q", out, want)
	}

	unknown := strings.Replace(readBody, `"setpoint_c":93`, `"setpoint_c":null`, 1)
	srv = newInvServer(t, map[string]string{"/api/machine": `{"read":` + unknown + `,"stale":false,"stale_label":"","last_refusal":null}`})
	_, out, _ = execAt(t, srv, "machine", "show")
	if !strings.Contains(out, "in use: slot 1   setpoint: unknown\n") {
		t.Errorf("unknown setpoint: %q", out)
	}

	srv = newInvServer(t, map[string]string{"/api/machine": `{"error":"no machine read yet"}`})
	srv.getCodes = map[string]int{"/api/machine": 404}
	code, out, errs = execAt(t, srv, "machine", "show")
	if code != 1 || out != "" || errs != "medewictl: no machine read yet; run \"medewictl machine read\"\n" {
		t.Errorf("404: exit %d, stdout %q, stderr %q", code, out, errs)
	}
	srv.lists["/api/machine"] = `{"error":"no machine read yet; the last one was refused: the machine is released"}`
	_, _, errs = execAt(t, srv, "machine", "show")
	if want := "medewictl: no machine read yet; run \"medewictl machine read\"\nthe last one was refused: the machine is released\n"; errs != want {
		t.Errorf("404 with refusal: stderr %q, want %q", errs, want)
	}
}

func TestMachineProfilesOffAndNoDoses(t *testing.T) {
	off := strings.Replace(readBody, `"in_use":1`, `"in_use":0`, 1)
	off = strings.Replace(off, `"doses":[{"name":"Ristretto","volume_ml":30,"in_g":0,"out_g":0,"ratio":0},`+
		`{"name":"Espresso","volume_ml":45,"in_g":0,"out_g":0,"ratio":0}]`, `"doses":[]`, 1)
	srv := newInvServer(t, map[string]string{
		"/api/machine":       `{"read":` + off + `,"stale":false,"stale_label":"","last_refusal":null}`,
		"/api/machine/reads": `{"reads":[` + off + `]}`,
	})
	_, out, _ := execAt(t, srv, "machine", "show")
	if !strings.Contains(out, "    in use: none (profiles off)   setpoint: 93.0 °C\n") || !strings.HasSuffix(out, "    doses: -\n") {
		t.Errorf("show: %q", out)
	}
	_, out, _ = execAt(t, srv, "machine", "history")
	if !strings.Contains(out, "  in use: none (profiles off)  setpoint 93.0 °C  last seen ") {
		t.Errorf("history: %q", out)
	}
}

func TestMachineHistory(t *testing.T) {
	srv := newInvServer(t, map[string]string{"/api/machine/reads": `{"reads":[` + readBody + `]}`})
	code, out, errs := execAt(t, srv, "machine", "history", "--limit", "5")
	if code != 0 {
		t.Fatalf("exit %d, %s", code, errs)
	}
	if got := srv.seen()[0].path; got != "/api/machine/reads?limit=5" {
		t.Errorf("requested %q", got)
	}
	want := "#3  " + local(t, "2026-12-07T21:19:00Z") + "  (request)  in use: slot 1  setpoint 93.0 °C  last seen " +
		local(t, "2026-12-07T21:40:00Z") + "\n"
	if out != want {
		t.Errorf("stdout %q, want %q", out, want)
	}
	execAt(t, srv, "machine", "history")
	if got := srv.seen()[1].path; got != "/api/machine/reads" {
		t.Errorf("default requested %q", got)
	}
	n := len(srv.seen())
	if code, _, _ := execAt(t, srv, "machine", "history", "--limit", "0"); code != 2 || len(srv.seen()) != n {
		t.Errorf("--limit 0: exit %d", code)
	}
	empty := newInvServer(t, map[string]string{"/api/machine/reads": `{"reads":[]}`})
	if _, out, _ := execAt(t, empty, "machine", "history"); out != "no machine reads\n" {
		t.Errorf("empty: %q", out)
	}
}
