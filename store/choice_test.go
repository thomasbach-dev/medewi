package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"
)

func choiceRecipe(t *testing.T, s *Store, batchID int64) int64 {
	t.Helper()
	ctx := context.Background()
	d, err := s.AddDrink(ctx, fmt.Sprintf("drink %d", nextDrink()))
	if err != nil {
		t.Fatal(err)
	}
	v := RecipeVersion{TemperatureC: 92, Grind: "2.4", TargetOutG: 45}
	id, err := s.AddRecipe(ctx, batchID, d, v, time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func i64(n int64) *int64 { return &n }

func TestChoiceEmpty(t *testing.T) {
	s, _ := openTemp(t)
	c, err := s.Choice(context.Background(), time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if c.DefaultRecipeID != nil || c.NextRecipeID != nil || c.NextSetAt != nil || c.NextUntil() != nil {
		t.Errorf("Choice = %+v, want empty", c)
	}
}

func TestSetDefault(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	cid := addTestCoffee(t, s, "medium roast A")
	b := portioned(t, s, cid)
	r1 := choiceRecipe(t, s, b)
	r2 := choiceRecipe(t, s, b)
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for _, want := range []*int64{&r1, &r2, nil} {
		if err := s.SetDefault(ctx, want); err != nil {
			t.Fatal(err)
		}
		c, err := s.Choice(ctx, now)
		if err != nil {
			t.Fatal(err)
		}
		if (c.DefaultRecipeID == nil) != (want == nil) || (want != nil && *c.DefaultRecipeID != *want) {
			t.Errorf("default = %v, want %v", c.DefaultRecipeID, want)
		}
	}
	if err := s.SetDefault(ctx, i64(999)); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown recipe: %v, want ErrNotFound", err)
	}
	if _, err := s.FinishBatch(ctx, b, now); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDefault(ctx, &r1); !errors.Is(err, ErrConflict) {
		t.Errorf("finished batch: %v, want ErrConflict", err)
	}
}

func TestSetNextRunsOut(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	cid := addTestCoffee(t, s, "medium roast A")
	b := portioned(t, s, cid)
	r := choiceRecipe(t, s, b)
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	if err := s.SetNext(ctx, &r, at); err != nil {
		t.Fatal(err)
	}
	c, err := s.Choice(ctx, at.Add(NextHolds))
	if err != nil {
		t.Fatal(err)
	}
	if c.NextRecipeID == nil || *c.NextRecipeID != r || c.NextSetAt == nil || !c.NextSetAt.Equal(at) {
		t.Fatalf("at the limit: %+v", c)
	}
	if u := c.NextUntil(); u == nil || !u.Equal(at.Add(NextHolds)) {
		t.Errorf("NextUntil = %v", u)
	}
	c, err = s.Choice(ctx, at.Add(NextHolds+time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if c.NextRecipeID != nil || c.NextSetAt != nil {
		t.Errorf("after the limit: %+v", c)
	}
	// Reading did not rewrite the row.
	c, err = s.Choice(ctx, at)
	if err != nil || c.NextRecipeID == nil {
		t.Errorf("earlier read after the expired read: %+v, %v", c, err)
	}
	if err := s.SetNext(ctx, nil, at); err != nil {
		t.Fatal(err)
	}
	c, _ = s.Choice(ctx, at)
	if c.NextRecipeID != nil || c.NextSetAt != nil {
		t.Errorf("after clear: %+v", c)
	}
	if err := s.SetNext(ctx, i64(999), at); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown recipe: %v, want ErrNotFound", err)
	}
	if _, err := s.FinishBatch(ctx, b, at); err != nil {
		t.Fatal(err)
	}
	if err := s.SetNext(ctx, &r, at); !errors.Is(err, ErrConflict) {
		t.Errorf("finished batch: %v, want ErrConflict", err)
	}
}

func TestFinishBatchClears(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	cid := addTestCoffee(t, s, "medium roast A")
	b1 := portioned(t, s, cid)
	b2 := portioned(t, s, cid)
	r1 := choiceRecipe(t, s, b1)
	r2 := choiceRecipe(t, s, b2)
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	if err := s.SetDefault(ctx, &r1); err != nil {
		t.Fatal(err)
	}
	if err := s.SetNext(ctx, &r2, at); err != nil {
		t.Fatal(err)
	}
	got, err := s.FinishBatch(ctx, b1, at)
	if err != nil || got != (Cleared{Default: true}) {
		t.Fatalf("FinishBatch = %+v, %v", got, err)
	}
	c, _ := s.Choice(ctx, at)
	if c.DefaultRecipeID != nil || c.NextRecipeID == nil || *c.NextRecipeID != r2 || c.NextSetAt == nil {
		t.Errorf("choice = %+v", c)
	}

	// Finishing a finished batch clears nothing; reopening restores nothing.
	got, err = s.FinishBatch(ctx, b1, at)
	if err != nil || got != (Cleared{}) {
		t.Errorf("again = %+v, %v", got, err)
	}
	if err := s.ReopenBatch(ctx, b1); err != nil {
		t.Fatal(err)
	}
	if c, _ = s.Choice(ctx, at); c.DefaultRecipeID != nil {
		t.Errorf("reopen restored the default: %+v", c)
	}

	// Both in one batch.
	if err := s.SetDefault(ctx, &r2); err != nil {
		t.Fatal(err)
	}
	got, err = s.FinishBatch(ctx, b2, at)
	if err != nil || got != (Cleared{Default: true, Next: true}) {
		t.Fatalf("both = %+v, %v", got, err)
	}
	c, _ = s.Choice(ctx, at)
	if c.DefaultRecipeID != nil || c.NextRecipeID != nil || c.NextSetAt != nil {
		t.Errorf("choice = %+v", c)
	}

	// Neither.
	got, err = s.FinishBatch(ctx, b1, at)
	if err != nil || got != (Cleared{}) {
		t.Errorf("neither = %+v, %v", got, err)
	}
}

// A next that ran out before the finish is cleared, but not reported.
func TestFinishBatchStaleNext(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	cid := addTestCoffee(t, s, "medium roast A")
	b1, b2 := portioned(t, s, cid), portioned(t, s, cid)
	r1, r2 := choiceRecipe(t, s, b1), choiceRecipe(t, s, b2)
	tap := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	rawNext := func() (sql.NullInt64, sql.NullString) {
		t.Helper()
		var id sql.NullInt64
		var at sql.NullString
		if err := s.db.QueryRow(`SELECT next_recipe_id, next_set_at FROM choice`).Scan(&id, &at); err != nil {
			t.Fatal(err)
		}
		return id, at
	}

	// Still holding at its last instant.
	if err := s.SetNext(ctx, &r1, tap); err != nil {
		t.Fatal(err)
	}
	got, err := s.FinishBatch(ctx, b1, tap.Add(NextHolds))
	if err != nil || got != (Cleared{Next: true}) {
		t.Errorf("holding = %+v, %v; want Next", got, err)
	}

	// Ran out a second before.
	if err := s.SetNext(ctx, &r2, tap); err != nil {
		t.Fatal(err)
	}
	got, err = s.FinishBatch(ctx, b2, tap.Add(NextHolds+time.Second))
	if err != nil || got != (Cleared{}) {
		t.Errorf("ran out = %+v, %v; want nothing", got, err)
	}
	if id, at := rawNext(); id.Valid || at.Valid {
		t.Errorf("stale next left in the row: %v, %v", id, at)
	}
}

var drinkCount int

func nextDrink() int {
	drinkCount++
	return drinkCount
}
