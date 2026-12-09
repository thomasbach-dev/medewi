package daemon

import (
	"strings"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/store"
)

func TestRegularTop(t *testing.T) {
	t.Parallel()
	until := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	temp := f64(71)
	base := Status{Connected: true, Power: PowerActive, Temp: temp}
	with := func(fn func(*Status)) Status {
		s := base
		fn(&s)
		return s
	}
	for name, c := range map[string]struct {
		st   Status
		want topLine
	}{
		"heating": {base, topLine{State: "heating", TempC: temp}},
		"ready":   {with(func(s *Status) { s.MachineReady = true }), topLine{State: "ready", TempC: temp}},
		"eco":     {with(func(s *Status) { s.Power = PowerEco }), topLine{State: "asleep", TempC: temp, CanWake: true}},
		"standby": {with(func(s *Status) { s.Power, s.Temp = PowerStandby, nil }), topLine{State: "asleep", CanWake: true}},
		"cold":    {with(func(s *Status) { s.Power = PowerCold }), topLine{State: "asleep", TempC: temp, CanWake: true}},
		"eco with a stale READY": {
			with(func(s *Status) { s.Power, s.MachineReady = PowerEco, true }),
			topLine{State: "asleep", TempC: temp, CanWake: true},
		},
		"not connected": {Status{}, topLine{State: "away", Away: "The machine is not connected."}},
		"released": {
			with(func(s *Status) { s.Connected, s.ReleasedUntil = false, &until }),
			topLine{State: "away", TempC: temp, Away: "The machine is in use by another program."},
		},
		"released and asleep": {
			with(func(s *Status) { s.Power, s.ReleasedUntil = PowerEco, &until }),
			topLine{State: "away", TempC: temp, Away: "The machine is in use by another program."},
		},
		"apply running": {
			with(func(s *Status) { s.Apply = &ApplyStatus{ID: "k3f9x2", State: ApplyRunning} }),
			topLine{State: "away", TempC: temp, Away: "The machine's settings are being changed."},
		},
		"apply open": {
			with(func(s *Status) { s.Connected, s.Apply = false, &ApplyStatus{ID: "k3f9x2", State: ApplyOpen} }),
			topLine{State: "away", TempC: temp, Away: "The machine's settings are being changed."},
		},
		"apply closed": {
			with(func(s *Status) { s.Apply = &ApplyStatus{ID: "k3f9x2", State: ApplyClosed} }),
			topLine{State: "heating", TempC: temp},
		},
	} {
		if got := regularTop(c.st); got != c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}

func TestProfileWarning(t *testing.T) {
	t.Parallel()
	soak := store.RecipeVersion{ProfileID: i64(1), ProfileName: "soak", ProfileLabel: "SOAK 1.0"}
	unnamed := store.RecipeVersion{ProfileID: i64(1), ProfileLabel: "SOAK 1.0"}
	for name, c := range map[string]struct {
		rep            store.Reported
		v              store.RecipeVersion
		machine, wants string
		warn           bool
	}{
		"ids differ":           {store.Reported{Label: "DARK", ProfileID: i64(2)}, soak, "DARK", "soak", true},
		"ids equal":            {store.Reported{Label: "SOAK 1.0", ProfileID: i64(1)}, soak, "", "", false},
		"no id, labels differ": {store.Reported{Label: "DARK"}, soak, "DARK", "soak", true},
		"no id, labels equal":  {store.Reported{Label: "SOAK 1.0"}, soak, "", "", false},
		"no label":             {store.Reported{}, soak, "", "", false},
		"version has none":     {store.Reported{Label: "DARK", ProfileID: i64(2)}, store.RecipeVersion{}, "", "", false},
		"profile without name": {store.Reported{Label: "DARK"}, unnamed, "DARK", "SOAK 1.0", true},
	} {
		machine, wants, warn := profileWarning(c.rep, c.v)
		if machine != c.machine || wants != c.wants || warn != c.warn {
			t.Errorf("%s: %q, %q, %v; want %q, %q, %v", name, machine, wants, warn, c.machine, c.wants, c.warn)
		}
	}
}

func TestSelectedReported(t *testing.T) {
	t.Parallel()
	d := staleDaemon(t)
	if rep := d.SelectedReported(); rep.Label != "" || rep.ProfileID != nil || rep.SetpointC != nil {
		t.Errorf("before a report: %+v", rep)
	}
	reportSelecting(t, d, "TEST A")
	rep := d.SelectedReported()
	if rep.Label != "TEST A" || rep.ProfileID != nil || rep.SetpointC == nil || *rep.SetpointC != 93 {
		t.Errorf("without a read: %+v", rep)
	}
	read, _, err := d.recordRead(profileImage(), "3.2", "request")
	if err != nil {
		t.Fatal(err)
	}
	var want *int64
	for _, sl := range read.Slots {
		if strings.TrimSpace(sl.Label) == "TEST A" {
			want = sl.ProfileID
		}
	}
	rep = d.SelectedReported()
	if want == nil || rep.ProfileID == nil || *rep.ProfileID != *want || rep.Label != "TEST A" {
		t.Errorf("with a read: %+v, want profile %v", rep, want)
	}
}
