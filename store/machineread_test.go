package store

import (
	"errors"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
)

var readAt = time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)

func f64(v float64) *float64 { return &v }

// shotProfile is a profile with one shot point at the given bar.
func shotProfile(bar float64) backup.Profile {
	return backup.Profile{
		Shot: []backup.Point{{TimeS: f64(10), Bar: f64(bar)}},
		End:  "stop",
	}
}

func filled(label string, bar float64) backup.Slot {
	return backup.Slot{Label: label, Profile: shotProfile(bar)}
}

func testMachine() backup.Machine {
	return backup.Machine{
		Slots:     [4]backup.Slot{filled("TEST A", 6), filled("TEST B", 9), {Empty: true}, {Empty: true}},
		Shared:    backup.Shared{ExecuteShot: true, LimitG: 40},
		InUse:     1,
		Doses:     []backup.Dose{{Name: "TEST DOSE", VolumeML: 36}},
		SetpointC: f64(93),
	}
}

func TestAddMachineReadFirst(t *testing.T) {
	s, _ := openTemp(t)
	r, changed, newP, err := s.AddMachineRead(testMachine(), "3.2", "medewictl", readAt)
	if err != nil {
		t.Fatal(err)
	}
	if !changed || len(newP) != 2 || r.ID == 0 {
		t.Fatalf("changed %v, new %v, id %d", changed, newP, r.ID)
	}
	if len(r.Slots) != 4 || r.Slots[0].ProfileID == nil || *r.Slots[0].ProfileID != newP[0] ||
		r.Slots[2].ProfileID != nil || r.Slots[3].Slot != 4 {
		t.Fatalf("slots %+v", r.Slots)
	}
	if r.Firmware != "3.2" || r.Origin != "medewictl" || r.InUse != 1 || r.SetpointC == nil || *r.SetpointC != 93 ||
		!r.Shared.ExecuteShot || len(r.Doses) != 1 || !r.ReadAt.Equal(readAt) {
		t.Fatalf("read %+v", r)
	}
	ps, err := s.Profiles(false)
	if err != nil || len(ps) != 2 {
		t.Fatalf("profiles %v, %v", ps, err)
	}
	last, err := s.LastMachineRead()
	if err != nil || last.ID != r.ID || len(last.Slots) != 4 || last.Slots[1].Label != "TEST B" {
		t.Fatalf("last %+v, %v", last, err)
	}
}

func TestLastMachineReadNone(t *testing.T) {
	s, _ := openTemp(t)
	if _, err := s.LastMachineRead(); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v, want ErrNotFound", err)
	}
}

func TestAddMachineReadEqual(t *testing.T) {
	s, _ := openTemp(t)
	r1, _, _, err := s.AddMachineRead(testMachine(), "3.2", "medewictl", readAt)
	if err != nil {
		t.Fatal(err)
	}
	later := readAt.Add(time.Hour)
	r2, changed, newP, err := s.AddMachineRead(testMachine(), "3.2", "medewictl", later)
	if err != nil {
		t.Fatal(err)
	}
	if changed || len(newP) != 0 || r2.ID != r1.ID {
		t.Fatalf("changed %v, new %v, ids %d %d", changed, newP, r1.ID, r2.ID)
	}
	if !r2.LastSeenAt.Equal(later) || !r2.ReadAt.Equal(readAt) {
		t.Fatalf("read_at %v, last_seen %v", r2.ReadAt, r2.LastSeenAt)
	}
	all, err := s.MachineReads(10)
	if err != nil || len(all) != 1 || !all[0].LastSeenAt.Equal(later) {
		t.Fatalf("reads %+v, %v", all, err)
	}
}

func TestAddMachineReadSameContentTwoLabels(t *testing.T) {
	s, _ := openTemp(t)
	m := testMachine()
	m.Slots[0] = filled("TEST A", 6)
	m.Slots[1] = filled("TEST B", 6)
	r, _, newP, err := s.AddMachineRead(m, "3.2", "medewictl", readAt)
	if err != nil {
		t.Fatal(err)
	}
	if len(newP) != 1 {
		t.Fatalf("new profiles %v", newP)
	}
	a, b := r.Slots[0], r.Slots[1]
	if *a.ProfileID != *b.ProfileID || a.Label != "TEST A" || b.Label != "TEST B" {
		t.Fatalf("slots %+v %+v", a, b)
	}
}

func TestAddMachineReadProposesMadeFrom(t *testing.T) {
	s, _ := openTemp(t)
	r1, _, _, err := s.AddMachineRead(testMachine(), "3.2", "medewictl", readAt)
	if err != nil {
		t.Fatal(err)
	}
	oldB := *r1.Slots[1].ProfileID
	// Slot 2 changes a point, the label stays.
	m2 := testMachine()
	m2.Slots[1] = filled("TEST B", 8)
	r2, changed, newP, err := s.AddMachineRead(m2, "3.2", "medewictl", readAt.Add(time.Hour))
	if err != nil || !changed || len(newP) != 1 {
		t.Fatalf("changed %v, new %v, %v", changed, newP, err)
	}
	p, err := s.Profile(newP[0])
	if err != nil || p.MadeFromID == nil || *p.MadeFromID != oldB {
		t.Fatalf("made from %+v, %v", p.MadeFromID, err)
	}
	// Slot 2 changes again, and the label too: no made-from.
	m3 := testMachine()
	m3.Slots[1] = filled("TEST C", 7)
	_, _, newP3, err := s.AddMachineRead(m3, "3.2", "medewictl", readAt.Add(2*time.Hour))
	if err != nil || len(newP3) != 1 {
		t.Fatalf("new %v, %v", newP3, err)
	}
	p3, err := s.Profile(newP3[0])
	if err != nil || p3.MadeFromID != nil {
		t.Fatalf("made from %v, %v", p3.MadeFromID, err)
	}
	// The second profile comes back: nothing new, its made-from untouched.
	_, changed4, newP4, err := s.AddMachineRead(m2, "3.2", "medewictl", readAt.Add(3*time.Hour))
	if err != nil || !changed4 || len(newP4) != 0 {
		t.Fatalf("changed %v, new %v, %v", changed4, newP4, err)
	}
	p, err = s.Profile(*r2.Slots[1].ProfileID)
	if err != nil || p.MadeFromID == nil || *p.MadeFromID != oldB {
		t.Fatalf("made from %v, %v", p.MadeFromID, err)
	}
}

func TestAddMachineReadSharedChanged(t *testing.T) {
	s, _ := openTemp(t)
	if _, _, _, err := s.AddMachineRead(testMachine(), "3.2", "medewictl", readAt); err != nil {
		t.Fatal(err)
	}
	m := testMachine()
	m.Shared.ExecutePI = true
	_, changed, newP, err := s.AddMachineRead(m, "3.2", "medewictl", readAt.Add(time.Hour))
	if err != nil || !changed || len(newP) != 0 {
		t.Fatalf("changed %v, new %v, %v", changed, newP, err)
	}
	all, err := s.MachineReads(10)
	if err != nil || len(all) != 2 {
		t.Fatalf("reads %d, %v", len(all), err)
	}
}

func TestAddMachineReadSetpointGone(t *testing.T) {
	s, _ := openTemp(t)
	if _, _, _, err := s.AddMachineRead(testMachine(), "3.2", "medewictl", readAt); err != nil {
		t.Fatal(err)
	}
	m := testMachine()
	m.SetpointC = nil
	r, changed, _, err := s.AddMachineRead(m, "3.2", "medewictl", readAt.Add(time.Hour))
	if err != nil || !changed || r.SetpointC != nil {
		t.Fatalf("changed %v, %+v, %v", changed, r, err)
	}
	// The same again, with the setpoint still nil, is equal.
	_, changed, _, err = s.AddMachineRead(m, "3.2", "medewictl", readAt.Add(2*time.Hour))
	if err != nil || changed {
		t.Fatalf("changed %v, %v", changed, err)
	}
}

// TestMachineReadClockStepBack: after a clock step back the read stored
// last is still the newest, and last seen does not move backwards.
func TestMachineReadClockStepBack(t *testing.T) {
	s, _ := openTemp(t)
	m1, m2 := testMachine(), testMachine()
	m2.InUse = 2
	if _, _, _, err := s.AddMachineRead(m1, "3.2", "medewictl", readAt); err != nil {
		t.Fatal(err)
	}
	earlier := readAt.Add(-time.Hour)
	r2, _, _, err := s.AddMachineRead(m2, "3.2", "medewictl", earlier)
	if err != nil {
		t.Fatal(err)
	}
	if last, err := s.LastMachineRead(); err != nil || last.ID != r2.ID {
		t.Fatalf("last %+v, %v; want #%d", last, err, r2.ID)
	}
	if all, err := s.MachineReads(10); err != nil || len(all) != 2 || all[0].ID != r2.ID {
		t.Fatalf("reads %+v, %v", all, err)
	}
	r3, changed, _, err := s.AddMachineRead(m2, "3.2", "medewictl", earlier.Add(-time.Hour))
	if err != nil || changed || r3.ID != r2.ID || !r3.LastSeenAt.Equal(earlier) {
		t.Fatalf("equal read: %+v, changed %v, %v", r3, changed, err)
	}
	if last, err := s.LastMachineRead(); err != nil || !last.LastSeenAt.Equal(earlier) {
		t.Fatalf("last seen %v, %v; want %v", last.LastSeenAt, err, earlier)
	}
}

func TestMachineReadsOrder(t *testing.T) {
	s, _ := openTemp(t)
	for i := 0; i < 3; i++ {
		m := testMachine()
		m.InUse = i + 1
		if _, _, _, err := s.AddMachineRead(m, "3.2", "medewictl", readAt.Add(time.Duration(i)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	all, err := s.MachineReads(2)
	if err != nil || len(all) != 2 || all[0].InUse != 3 || all[1].InUse != 2 {
		t.Fatalf("reads %+v, %v", all, err)
	}
}
