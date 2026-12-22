package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

var profileAt = time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)

const profileFields = `{"pi":[],"shot":[],"end":"stop"}`

// ensure stores one profile through a transaction of its own.
func ensure(t *testing.T, s *Store, fields, label string, at time.Time) (int64, bool) {
	t.Helper()
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	id, created, err := ensureProfile(tx, fields, label, "machine read", at)
	if err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return id, created
}

func TestEnsureProfileOnce(t *testing.T) {
	s, _ := openTemp(t)
	id1, created1 := ensure(t, s, profileFields, "TEST A", profileAt)
	id2, created2 := ensure(t, s, profileFields, "TEST B", profileAt.Add(time.Hour))
	if !created1 || created2 || id1 != id2 {
		t.Fatalf("got (%d, %v), (%d, %v)", id1, created1, id2, created2)
	}
	p, err := s.Profile(id1)
	if err != nil {
		t.Fatal(err)
	}
	if p.Label != "TEST A" || p.Name != "TEST A" || p.Origin != "machine read" || !p.CreatedAt.Equal(profileAt) {
		t.Errorf("profile = %+v", p)
	}
	if p.MadeFromID != nil || p.ArchivedAt != nil {
		t.Errorf("profile = %+v", p)
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM profiles`).Scan(&n); err != nil || n != 1 {
		t.Errorf("rows = %d, %v", n, err)
	}
}

func TestEnsureProfileEmptyLabel(t *testing.T) {
	s, _ := openTemp(t)
	id, _ := ensure(t, s, profileFields, "", profileAt)
	p, err := s.Profile(id)
	if err != nil || p.Name != "unnamed" || p.Label != "" {
		t.Errorf("profile = %+v, %v", p, err)
	}
}

func TestProfileUnknown(t *testing.T) {
	s, _ := openTemp(t)
	if _, err := s.Profile(9); !errors.Is(err, ErrNotFound) {
		t.Errorf("Profile err = %v", err)
	}
	if err := s.UpdateProfile(9, "x", nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("UpdateProfile err = %v", err)
	}
	if err := s.SetProfileArchived(9, &profileAt); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetProfileArchived err = %v", err)
	}
	if _, err := s.ProfileLineage(9); !errors.Is(err, ErrNotFound) {
		t.Errorf("ProfileLineage err = %v", err)
	}
}

func TestProfileFixed(t *testing.T) {
	s, _ := openTemp(t)
	a, _ := ensure(t, s, profileFields, "TEST A", profileAt)
	b, _ := ensure(t, s, `{"pi":[],"shot":[],"end":"time"}`, "TEST B", profileAt.Add(time.Minute))
	for _, col := range []string{"fields", "label", "origin", "created_at"} {
		if _, err := s.db.Exec(`UPDATE profiles SET `+col+` = 'x' WHERE id = ?`, a); err == nil || !strings.Contains(err.Error(), "never changed") {
			t.Errorf("UPDATE %s err = %v", col, err)
		}
	}
	if _, err := s.db.Exec(`DELETE FROM profiles WHERE id = ?`, a); err == nil || !strings.Contains(err.Error(), "never deleted") {
		t.Errorf("DELETE err = %v", err)
	}
	if err := s.UpdateProfile(a, "Morning", &b); err != nil {
		t.Fatal(err)
	}
	p, err := s.Profile(a)
	if err != nil || p.Name != "Morning" || p.MadeFromID == nil || *p.MadeFromID != b || p.Label != "TEST A" {
		t.Fatalf("profile = %+v, %v", p, err)
	}
	if err := s.UpdateProfile(a, "Morning", nil); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Profile(a); p.MadeFromID != nil {
		t.Errorf("made from not cleared: %+v", p)
	}
	at := profileAt.Add(time.Hour)
	if err := s.SetProfileArchived(a, &at); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Profile(a); p.ArchivedAt == nil || !p.ArchivedAt.Equal(at) {
		t.Errorf("not archived: %+v", p)
	}
	if err := s.SetProfileArchived(a, nil); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Profile(a); p.ArchivedAt != nil {
		t.Errorf("archive not cleared: %+v", p)
	}
}

func TestUpdateProfileUnknownMadeFrom(t *testing.T) {
	s, _ := openTemp(t)
	a, _ := ensure(t, s, profileFields, "TEST A", profileAt)
	missing := int64(99)
	err := s.UpdateProfile(a, "x", &missing)
	if !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "made_from_id") {
		t.Errorf("err = %v", err)
	}
	if p, _ := s.Profile(a); p.Name != "TEST A" {
		t.Errorf("name changed: %+v", p)
	}
}

func TestProfilesList(t *testing.T) {
	s, _ := openTemp(t)
	a, _ := ensure(t, s, `{"n":1}`, "TEST A", profileAt)
	b, _ := ensure(t, s, `{"n":2}`, "TEST B", profileAt.Add(time.Minute))
	c, _ := ensure(t, s, `{"n":3}`, "TEST C", profileAt.Add(time.Minute))
	at := profileAt.Add(time.Hour)
	if err := s.SetProfileArchived(c, &at); err != nil {
		t.Fatal(err)
	}
	ids := func(archived bool) []int64 {
		ps, err := s.Profiles(archived)
		if err != nil {
			t.Fatal(err)
		}
		var out []int64
		for _, p := range ps {
			out = append(out, p.ID)
		}
		return out
	}
	if got := ids(false); len(got) != 2 || got[0] != b || got[1] != a {
		t.Errorf("not archived = %v, want [%d %d]", got, b, a)
	}
	if got := ids(true); len(got) != 3 || got[0] != c || got[1] != b || got[2] != a {
		t.Errorf("all = %v, want [%d %d %d]", got, c, b, a)
	}
}

func TestProfileLineage(t *testing.T) {
	s, _ := openTemp(t)
	a, _ := ensure(t, s, `{"n":1}`, "TEST A", profileAt)
	b, _ := ensure(t, s, `{"n":2}`, "TEST B", profileAt)
	c, _ := ensure(t, s, `{"n":3}`, "TEST C", profileAt)
	if err := s.UpdateProfile(c, "C", &b); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateProfile(b, "B", &a); err != nil {
		t.Fatal(err)
	}
	chain, err := s.ProfileLineage(c)
	if err != nil || len(chain) != 3 || chain[0].ID != c || chain[1].ID != b || chain[2].ID != a {
		t.Fatalf("lineage = %+v, %v", chain, err)
	}
	if err := s.UpdateProfile(a, "A", &c); !errors.Is(err, ErrConflict) {
		t.Errorf("cycle err = %v, want ErrConflict", err)
	}
	if err := s.UpdateProfile(a, "A", &a); !errors.Is(err, ErrConflict) {
		t.Errorf("self err = %v, want ErrConflict", err)
	}
	if p, _ := s.Profile(a); p.MadeFromID != nil || p.Name != "TEST A" {
		t.Errorf("refused update changed the profile: %+v", p)
	}
}

func TestProfileInUse(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	a, _ := ensure(t, s, profileFields, "TEST A", profileAt)
	if r, sl, err := s.ProfileInUse(a); err != nil || r != 0 || len(sl) != 0 {
		t.Fatalf("no read: %d, %v, %v", r, sl, err)
	}
	m := testMachine()
	m.Slots[2] = m.Slots[0]
	read, _, newP, err := s.AddMachineRead(m, "3.2", "medewictl", readAt)
	if err != nil || len(newP) != 2 {
		t.Fatalf("read %+v, %v, %v", read, newP, err)
	}
	id := *read.Slots[0].ProfileID
	if r, sl, err := s.ProfileInUse(id); err != nil || r != 0 || len(sl) != 2 || sl[0] != 1 || sl[1] != 3 {
		t.Fatalf("slots: %d, %v, %v", r, sl, err)
	}
	cid, err := s.AddCoffee(ctx, Coffee{Name: "medium roast A"})
	if err != nil {
		t.Fatal(err)
	}
	did, err := s.AddDrink(ctx, "Espresso")
	if err != nil {
		t.Fatal(err)
	}
	bid, err := s.AddBatch(ctx, cid, "2026-12-01")
	if err != nil {
		t.Fatal(err)
	}
	rid, err := s.AddRecipe(ctx, bid, did, RecipeVersion{TemperatureC: 92, Grind: "2", TargetOutG: 40}, readAt)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO recipe_versions (recipe_id, seq, created_at, temperature_c, grind, target_out_g, profile_id)
		VALUES (?, 2, ?, 92, '2', 40, ?)`, rid, ts(readAt), id); err != nil {
		t.Fatal(err)
	}
	if r, _, err := s.ProfileInUse(id); err != nil || r != rid {
		t.Fatalf("recipe = %d, %v, want %d", r, err, rid)
	}
	if _, err := s.FinishBatch(ctx, bid, readAt); err != nil {
		t.Fatal(err)
	}
	if r, _, err := s.ProfileInUse(id); err != nil || r != 0 {
		t.Fatalf("finished batch: recipe = %d, %v", r, err)
	}
}

// TestImportProfile: an import stores new fields with origin "import"
// and the name given (else the label); fields already stored find that
// profile, unchanged.
func TestImportProfile(t *testing.T) {
	s, _ := openTemp(t)
	read, _ := ensure(t, s, profileFields, "TEST A", profileAt)
	other := `{"pi":[],"shot":[{"time_s":1,"bar":9}],"end":"stop"}`
	id, created, err := s.ImportProfile(other, "LEVER", "Lever 9 bar", profileAt.Add(time.Hour))
	if err != nil || !created || id == read {
		t.Fatalf("new: id %d, created %v, %v", id, created, err)
	}
	p, err := s.Profile(id)
	if err != nil || p.Label != "LEVER" || p.Name != "Lever 9 bar" || p.Origin != "import" || !p.CreatedAt.Equal(profileAt.Add(time.Hour)) {
		t.Errorf("new: %+v, %v", p, err)
	}
	id2, created, err := s.ImportProfile(profileFields, "OTHER", "Other", profileAt.Add(2*time.Hour))
	if err != nil || created || id2 != read {
		t.Fatalf("known: id %d, created %v, %v; want %d", id2, created, err, read)
	}
	if p, _ := s.Profile(read); p.Name != "TEST A" || p.Label != "TEST A" || p.Origin != "machine read" {
		t.Errorf("known profile changed: %+v", p)
	}
	id3, _, err := s.ImportProfile(`{"pi":[],"shot":[{"time_s":2,"bar":9}],"end":"stop"}`, "", "", profileAt)
	if p, _ := s.Profile(id3); err != nil || p.Name != "unnamed" {
		t.Errorf("no name, no label: %+v, %v", p, err)
	}
}
