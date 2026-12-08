package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/brew"
)

func addTestCoffee(t *testing.T, s *Store, name string) int64 {
	t.Helper()
	id, err := s.AddCoffee(context.Background(), Coffee{Name: name})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestBatchBeforePortioning(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	cid := addTestCoffee(t, s, "medium roast A")
	id, err := s.AddBatch(ctx, cid, "2026-11-20")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Batch(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if b.GramsIn != nil || b.DosesFrozen != nil || b.FrozenOn != nil || b.PortionedAt != nil || b.FinishedAt != nil {
		t.Errorf("fresh batch has set fields: %+v", b)
	}
	if b.DosesLeft() != nil {
		t.Errorf("DosesLeft = %d, want nil", *b.DosesLeft())
	}
	if b.CoffeeName != "medium roast A" || b.CoffeeID != cid || b.OpenedOn != "2026-11-20" {
		t.Errorf("batch = %+v", b)
	}
	if _, err := s.AddBatch(ctx, 99, "2026-11-20"); !errors.Is(err, ErrNotFound) {
		t.Errorf("AddBatch unknown coffee: %v, want ErrNotFound", err)
	}
	if _, err := s.Batch(ctx, 99); !errors.Is(err, ErrNotFound) {
		t.Errorf("Batch unknown: %v, want ErrNotFound", err)
	}
	n := 16
	bad := b
	bad.DosesFrozen = &n
	if err := s.UpdateBatch(ctx, bad); !errors.Is(err, ErrConflict) {
		t.Errorf("DosesFrozen before portioning: %v, want ErrConflict", err)
	}
	bad = b
	bad.FrozenOn = dp("2026-11-24")
	if err := s.UpdateBatch(ctx, bad); !errors.Is(err, ErrConflict) {
		t.Errorf("FrozenOn before portioning: %v, want ErrConflict", err)
	}
	g := 18.5
	b.GramsIn, b.Basket = &g, "18 g VST"
	if err := s.UpdateBatch(ctx, b); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Batch(ctx, id)
	if got.GramsIn == nil || *got.GramsIn != 18.5 || got.Basket != "18 g VST" {
		t.Errorf("after update %+v", got)
	}
	b.ID = 99
	if err := s.UpdateBatch(ctx, b); !errors.Is(err, ErrNotFound) {
		t.Errorf("update unknown: %v, want ErrNotFound", err)
	}
}

func TestPortionBatch(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	cid := addTestCoffee(t, s, "medium roast A")
	id1, _ := s.AddBatch(ctx, cid, "2026-11-20")
	id2, _ := s.AddBatch(ctx, cid, "2026-12-01")
	at := time.Date(2026, 11, 24, 9, 30, 0, 123, time.UTC)
	if err := s.PortionBatch(ctx, id1, Portion{18, "18 g VST", 16, "2026-11-24"}, at); err != nil {
		t.Fatal(err)
	}
	b, _ := s.Batch(ctx, id1)
	if b.GramsIn == nil || *b.GramsIn != 18 || b.Basket != "18 g VST" ||
		b.DosesFrozen == nil || *b.DosesFrozen != 16 || b.FrozenOn == nil || *b.FrozenOn != "2026-11-24" {
		t.Errorf("portioned batch %+v", b)
	}
	if b.PortionedAt == nil || !b.PortionedAt.Equal(at) {
		t.Errorf("PortionedAt = %v, want %v", b.PortionedAt, at)
	}
	if l := b.DosesLeft(); l == nil || *l != 16 {
		t.Errorf("DosesLeft = %v, want 16", l)
	}
	coffeeFrozen := func() *Date {
		cs, err := s.Coffees(ctx)
		if err != nil || len(cs) != 1 {
			t.Fatalf("Coffees = %v, %v", cs, err)
		}
		return cs[0].FirstFrozenOn
	}
	if f := coffeeFrozen(); f == nil || *f != "2026-11-24" {
		t.Errorf("FirstFrozenOn = %v, want 2026-11-24", f)
	}
	if err := s.PortionBatch(ctx, id2, Portion{18, "18 g VST", 10, "2026-12-10"}, at); err != nil {
		t.Fatal(err)
	}
	if f := coffeeFrozen(); f == nil || *f != "2026-11-24" {
		t.Errorf("FirstFrozenOn after second batch = %v, want 2026-11-24", f)
	}
	if err := s.PortionBatch(ctx, id1, Portion{18, "x", 5, "2026-11-25"}, at); !errors.Is(err, ErrConflict) {
		t.Errorf("portion again: %v, want ErrConflict", err)
	}
	if err := s.PortionBatch(ctx, 99, Portion{18, "x", 5, "2026-11-25"}, at); !errors.Is(err, ErrNotFound) {
		t.Errorf("portion unknown: %v, want ErrNotFound", err)
	}
	b.Correction = -2
	if err := s.UpdateBatch(ctx, b); err != nil {
		t.Fatal(err)
	}
	b, _ = s.Batch(ctx, id1)
	if l := b.DosesLeft(); l == nil || *l != 14 {
		t.Errorf("DosesLeft = %v, want 14", l)
	}
	if b.PortionedAt == nil || !b.PortionedAt.Equal(at) {
		t.Errorf("PortionedAt changed: %v", b.PortionedAt)
	}
	for name, mod := range map[string]func(*Batch){
		"DosesFrozen": func(b *Batch) { b.DosesFrozen = nil },
		"FrozenOn":    func(b *Batch) { b.FrozenOn = nil },
		"GramsIn":     func(b *Batch) { b.GramsIn = nil },
	} {
		bad := b
		mod(&bad)
		if err := s.UpdateBatch(ctx, bad); !errors.Is(err, ErrConflict) {
			t.Errorf("nil %s on portioned: %v, want ErrConflict", name, err)
		}
	}
	n := 15
	b.DosesFrozen, b.FrozenOn = &n, dp("2026-11-23")
	if err := s.UpdateBatch(ctx, b); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Batch(ctx, id1)
	if *got.DosesFrozen != 15 || *got.FrozenOn != "2026-11-23" {
		t.Errorf("after correcting doses: %+v", got)
	}
}

func TestDosesLeftCountsLinkedShots(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	cid := addTestCoffee(t, s, "medium roast A")
	portionedAt := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	newBatch := func(doses, correction int) (batchID, recipeID int64) {
		t.Helper()
		id, err := s.AddBatch(ctx, cid, "2026-11-20")
		if err != nil {
			t.Fatal(err)
		}
		r := choiceRecipe(t, s, id) // created at 08:00
		if err := s.PortionBatch(ctx, id, Portion{18, "18 g", doses, "2026-12-01"}, portionedAt); err != nil {
			t.Fatal(err)
		}
		b, err := s.Batch(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		b.Correction = correction
		if err := s.UpdateBatch(ctx, b); err != nil {
			t.Fatal(err)
		}
		return id, r
	}
	a, ra := newBatch(10, -1)
	other, rOther := newBatch(5, 0)
	if err := s.SetDefault(ctx, &ra); err != nil {
		t.Fatal(err)
	}
	// wantLeft checks the batch through every path that returns one.
	wantLeft := func(id int64, linked, left int) {
		t.Helper()
		b, err := s.Batch(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if b.ShotsLinked != linked || b.DosesLeft() == nil || *b.DosesLeft() != left {
			t.Errorf("Batch(%d): ShotsLinked %d, DosesLeft %v; want %d, %d", id, b.ShotsLinked, b.DosesLeft(), linked, left)
		}
		if b.FinishedAt != nil {
			t.Errorf("Batch(%d) finished", id)
		}
		all, err := s.Batches(ctx, true)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range all {
			if x.ID == id && (x.ShotsLinked != linked || *x.DosesLeft() != left) {
				t.Errorf("Batches: batch %d ShotsLinked %d, DosesLeft %d; want %d, %d",
					id, x.ShotsLinked, *x.DosesLeft(), linked, left)
			}
		}
	}

	for _, start := range []time.Time{portionedAt.Add(-30 * time.Minute), portionedAt.Add(-time.Second)} {
		link(t, s, shotAt(t, s, start), "default")
	}
	var after []int64
	for i := range 3 {
		id := shotAt(t, s, portionedAt.Add(time.Duration(i)*time.Minute))
		link(t, s, id, "default")
		after = append(after, id)
	}
	wantLeft(a, 3, 6)
	wantLeft(other, 0, 5)
	if r, err := s.Recipe(ctx, ra); err != nil || r.DosesLeft == nil || *r.DosesLeft != 6 {
		t.Errorf("Recipe DosesLeft = %v, %v; want 6", r.DosesLeft, err)
	}

	if err := s.MoveBrew(ctx, after[0], &rOther); err != nil {
		t.Fatal(err)
	}
	wantLeft(a, 2, 7)
	wantLeft(other, 1, 4)

	// A truncated brew and a brew with an open suggestion take a dose too.
	lost := closedBrew(t, s, portionedAt.Add(10*time.Minute), brew.TruncatedLost)
	link(t, s, lost, "default")
	wantLeft(a, 3, 6)
	suggested := shotAt(t, s, portionedAt.Add(11*time.Minute))
	link(t, s, suggested, "default")
	suggest(t, s, suggested, rOther)
	wantLeft(a, 4, 5)
	wantLeft(other, 1, 4)

	for i := range 12 {
		link(t, s, shotAt(t, s, portionedAt.Add(time.Hour+time.Duration(i)*time.Minute)), "default")
	}
	wantLeft(a, 16, -7)
}

func TestShotsLinkedBeforePortioning(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	id, err := s.AddBatch(ctx, addTestCoffee(t, s, "dark roast B"), "2026-11-20")
	if err != nil {
		t.Fatal(err)
	}
	r := choiceRecipe(t, s, id)
	if err := s.SetDefault(ctx, &r); err != nil {
		t.Fatal(err)
	}
	link(t, s, shotAt(t, s, time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)), "default")
	b, err := s.Batch(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if b.ShotsLinked != 0 || b.DosesLeft() != nil {
		t.Errorf("ShotsLinked %d, DosesLeft %v; want 0, nil", b.ShotsLinked, b.DosesLeft())
	}
}

func TestFinishAndReopen(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	cid := addTestCoffee(t, s, "dark roast B")
	id, _ := s.AddBatch(ctx, cid, "2026-11-20")
	open, err := s.Batches(ctx, false)
	if err != nil || len(open) != 1 || open[0].ID != id {
		t.Fatalf("Batches(false) = %+v, %v", open, err)
	}
	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	if _, err := s.FinishBatch(ctx, id, at); err != nil {
		t.Fatal(err)
	}
	open, err = s.Batches(ctx, false)
	if err != nil || open == nil || len(open) != 0 {
		t.Fatalf("Batches(false) after finish = %#v, %v", open, err)
	}
	all, err := s.Batches(ctx, true)
	if err != nil || len(all) != 1 || all[0].FinishedAt == nil || !all[0].FinishedAt.Equal(at) {
		t.Fatalf("Batches(true) = %+v, %v", all, err)
	}
	if _, err := s.FinishBatch(ctx, id, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	all, _ = s.Batches(ctx, true)
	if !all[0].FinishedAt.Equal(at) {
		t.Errorf("second finish changed FinishedAt to %v", all[0].FinishedAt)
	}
	if err := s.PortionBatch(ctx, id, Portion{18, "x", 5, "2026-11-25"}, at); !errors.Is(err, ErrConflict) {
		t.Errorf("portion finished: %v, want ErrConflict", err)
	}
	if err := s.ReopenBatch(ctx, id); err != nil {
		t.Fatal(err)
	}
	open, _ = s.Batches(ctx, false)
	if len(open) != 1 {
		t.Errorf("Batches(false) after reopen = %+v", open)
	}
	if err := s.ReopenBatch(ctx, id); err != nil {
		t.Errorf("reopen open batch: %v", err)
	}
	if _, err := s.FinishBatch(ctx, 99, at); !errors.Is(err, ErrNotFound) {
		t.Errorf("finish unknown: %v, want ErrNotFound", err)
	}
	if err := s.ReopenBatch(ctx, 99); !errors.Is(err, ErrNotFound) {
		t.Errorf("reopen unknown: %v, want ErrNotFound", err)
	}
}
