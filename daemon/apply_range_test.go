package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/sim"
	"github.com/thomasbach-dev/medewi/store"
)

// applyLayout's Alpha/Level takes 1-9 (rangeLevel).
const rangeLevel = "1–9 (menu, 2026-12-07)"

// level12 returns the fixture's image with Level 12, outside its range,
// and the checksum fixed.
func level12() []byte {
	img := applyImage()
	img[0x0F] ^= img[0x10] ^ 12
	img[0x10] = 12
	return img
}

func TestPlanRange(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	d, _ := applyDaemon(t, s)

	_, err := d.PlanApply(reqCtx(t), []ApplySet{{Path: "Alpha/Level", Value: "12"}}, false)
	if !errors.Is(err, ErrApplyInvalid) || !strings.Contains(err.Error(), "Alpha/Level: 12 is outside "+rangeLevel) {
		t.Errorf("out of range: %v", err)
	}
	for _, v := range []string{"1", "9"} {
		a, err := d.PlanApply(reqCtx(t), []ApplySet{{Path: "Alpha/Level", Value: v}}, false)
		if err != nil || a.AllowOutOfRange || a.Changes[0].OutOfRange != "" {
			t.Errorf("%s: %+v, %v", v, a, err)
		}
	}

	// The override: the change is marked, the plan carries it.
	a, err := d.PlanApply(reqCtx(t), []ApplySet{{Path: "Alpha/Level", Value: "12"}, {Path: "Alpha/Gain", Value: "30"}}, true)
	if err != nil {
		t.Fatalf("PlanApply with the override: %v", err)
	}
	if !a.AllowOutOfRange || len(a.Changes) != 2 || a.Changes[0].OutOfRange != rangeLevel || a.Changes[1].OutOfRange != "" {
		t.Errorf("plan %+v", a)
	}
	// The override lifts the range check only.
	for _, set := range []ApplySet{{Path: "Alpha/Level", Value: "x"}, {Path: "Alpha/Level", Value: "300"}, {Path: "Alpha/Guess", Value: "1"}} {
		if _, err := d.PlanApply(reqCtx(t), []ApplySet{set}, true); !errors.Is(err, ErrApplyInvalid) {
			t.Errorf("%v with the override: %v", set, err)
		}
	}
}

// TestConfirmOutOfRange: the confirm edits the fresh image with the
// plan's override, and sends the value.
func TestConfirmOutOfRange(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	e := startApply(t, s, nil)
	p, err := e.d.PlanApply(reqCtx(t), []ApplySet{{Path: "Alpha/Level", Value: "12"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.d.ConfirmApply(reqCtx(t), p.ID); err != nil {
		t.Fatalf("ConfirmApply: %v", err)
	}
	got := waitApplyEnd(t, e.d)
	if got.Result != ResultApplied || !got.AllowOutOfRange || got.Changes[0].OutOfRange != rangeLevel {
		t.Errorf("result %q, %+v", got.Result, got)
	}
	if !bytes.Equal(s.Image(), level12()) {
		t.Error("the sim does not hold Level 12")
	}
	if stored, _ := storedApply(t, e.st); !stored.AllowOutOfRange || stored.Changes[0].OutOfRange != rangeLevel {
		t.Errorf("stored %+v", stored)
	}
}

// TestPlanRangeUntouched: a value outside its range in the machine's
// image is no refusal of a plan that does not set it.
func TestPlanRangeUntouched(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	s.SetImage(level12())
	d, _ := applyDaemon(t, s)
	a, err := d.PlanApply(reqCtx(t), []ApplySet{{Path: "Alpha/Gain", Value: "30"}}, false)
	if err != nil || len(a.Changes) != 1 || a.Changes[0].OutOfRange != "" {
		t.Errorf("plan %+v, %v", a, err)
	}
}

// TestRollbackOutOfRange: a rollback sends the old image as it is, a
// value outside its range included.
func TestRollbackOutOfRange(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	st := openStore(t)
	f := applyFixture(t)
	a := Apply{
		ID: "abc234", State: ApplyOpen, Action: "apply", Firmware: "3.2",
		Changes: []ApplyChange{{Path: "Alpha/Gain", Old: "12.5%", New: "30.0%"}},
		Power:   PowerActive,
		Result:  "partly written: the transfer was cut after block 4 of 91",
	}
	a.Message = a.Result
	doc, err := json.Marshal(applyDoc{Apply: a, Sets: []ApplySet{setGain}, MCu: f.MCu, MCm: f.MCm})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveApply(context.Background(), store.ApplyRecord{
		ID: a.ID, State: string(ApplyOpen), OldImage: level12(), NewImage: gain30(), Doc: doc, Updated: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	gate := make(chan struct{})
	close(gate)
	e := startWith(t, s, st, nil, gate)
	waitFor(t, "reports", func() bool { st := e.d.Status(); return st.Reporting && st.SpecOK })
	if err := e.d.RollbackApply(reqCtx(t), a.ID); err != nil {
		t.Fatalf("RollbackApply: %v", err)
	}
	if got := waitApplyEnd(t, e.d); got.Result != ResultRolledBack {
		t.Errorf("result %q, message %q", got.Result, got.Message)
	}
	if !bytes.Equal(s.Image(), level12()) {
		t.Error("the sim does not hold the old image")
	}
}

func TestAPIApplyPlanRange(t *testing.T) {
	t.Parallel()
	_, h, _ := applyAPI(t)
	rec := apiDo(t, h, "POST", "/api/apply/plan", `{"Alpha/Level": "12"}`)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "Alpha/Level: 12 is outside "+rangeLevel) {
		t.Errorf("code %d, body %s", rec.Code, rec.Body)
	}
	rec = apiDo(t, h, "POST", "/api/apply/plan?allow_out_of_range=1", `{"Alpha/Level": "12", "Alpha/Gain": "30"}`)
	if rec.Code != 200 {
		t.Fatalf("code %d, body %s", rec.Code, rec.Body)
	}
	p := decode[planWire](t, rec)
	if !p.AllowOutOfRange || len(p.Changes) != 2 || p.Changes[0].OutOfRange != rangeLevel || p.Changes[1].OutOfRange != "" {
		t.Errorf("plan %+v", p)
	}
	for _, want := range []string{`"out_of_range":"` + rangeLevel + `"`, `"out_of_range":""`, `"allow_out_of_range":true`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("body lacks %s: %s", want, rec.Body)
		}
	}
}

// TestPlanRangeAlreadySet: setting the value the machine already holds
// is no refusal, also outside the range: already set, no mark, and a
// confirm without the override goes through.
func TestPlanRangeAlreadySet(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	s.SetImage(level12())
	e := startApply(t, s, nil)
	p, err := e.d.PlanApply(reqCtx(t), []ApplySet{{Path: "Alpha/Level", Value: "12"}}, false)
	if err != nil {
		t.Fatalf("PlanApply: %v", err)
	}
	if len(p.Changes) != 1 || !p.Changes[0].AlreadySet || p.Changes[0].OutOfRange != "" || p.AllowOutOfRange {
		t.Errorf("plan %+v", p)
	}
	if _, err := e.d.PlanApply(reqCtx(t), []ApplySet{{Path: "Alpha/Level", Value: "11"}}, false); !errors.Is(err, ErrApplyInvalid) {
		t.Errorf("another value outside: %v", err)
	}
	p, err = e.d.PlanApply(reqCtx(t), []ApplySet{{Path: "Alpha/Level", Value: "12"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.d.ConfirmApply(reqCtx(t), p.ID); err != nil {
		t.Fatalf("ConfirmApply: %v", err)
	}
	if got := waitApplyEnd(t, e.d); got.Result != ResultApplied {
		t.Errorf("result %q, message %q", got.Result, got.Message)
	}
	if !bytes.Equal(s.Image(), level12()) {
		t.Error("the sim's image changed")
	}
}
