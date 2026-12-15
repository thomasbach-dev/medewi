package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func fp(f float64) *float64 { return &f }

func portioned(t *testing.T, s *Store, coffeeID int64) int64 {
	t.Helper()
	ctx := context.Background()
	b, err := s.AddBatch(ctx, coffeeID, "2026-11-20")
	if err != nil {
		t.Fatal(err)
	}
	p := Portion{GramsIn: 18, Basket: "18 g", Doses: 16, FrozenOn: "2026-11-24"}
	if err := s.PortionBatch(ctx, b, p, time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestAddRecipe(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	cid := addTestCoffee(t, s, "medium roast A")
	b := portioned(t, s, cid)
	d, err := s.AddDrink(ctx, "cappuccino")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	v := RecipeVersion{TemperatureC: 92, Grind: "2.4", TargetOutG: 45, Dose: "Dbl Espresso", DoseVolumeML: fp(62)}
	id, err := s.AddRecipe(ctx, b, d, v, at)
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.Recipe(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if r.Current.Seq != 1 || !r.Current.CreatedAt.Equal(at) || !r.CreatedAt.Equal(at) {
		t.Errorf("current = %+v, created %v", r.Current, r.CreatedAt)
	}
	if r.CoffeeName != "medium roast A" || r.DrinkName != "cappuccino" || r.BatchID != b || r.DrinkID != d {
		t.Errorf("recipe = %+v", r)
	}
	if r.GramsIn == nil || *r.GramsIn != 18 {
		t.Errorf("GramsIn = %v, want 18", r.GramsIn)
	}
	if r.CoffeeID != cid {
		t.Errorf("Recipe CoffeeID = %d, want %d", r.CoffeeID, cid)
	}
	all, err := s.Recipes(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].CoffeeID != cid {
		t.Errorf("Recipes = %+v, want one with CoffeeID %d", all, cid)
	}
	if rt := r.Ratio(); rt == nil || *rt != 2.5 {
		t.Errorf("Ratio = %v, want 2.5", rt)
	}
	if r.DosesLeft == nil || *r.DosesLeft != 16 {
		t.Errorf("DosesLeft = %v, want 16", r.DosesLeft)
	}
	if r.Current.Dose != "Dbl Espresso" || r.Current.DoseVolumeML == nil || *r.Current.DoseVolumeML != 62 {
		t.Errorf("dose = %q %v", r.Current.Dose, r.Current.DoseVolumeML)
	}
	if _, err := s.AddRecipe(ctx, b, d, v, at); !errors.Is(err, ErrConflict) {
		t.Errorf("same pair: %v, want ErrConflict", err)
	}
	if _, err := s.AddRecipe(ctx, b, 99, v, at); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown drink: %v, want ErrNotFound", err)
	}
	if _, err := s.AddRecipe(ctx, 99, d, v, at); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown batch: %v, want ErrNotFound", err)
	}
	if _, err := s.Recipe(ctx, 99); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown recipe: %v, want ErrNotFound", err)
	}
	open, err := s.AddBatch(ctx, cid, "2026-12-01")
	if err != nil {
		t.Fatal(err)
	}
	id2, err := s.AddRecipe(ctx, open, d, v, at)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := s.Recipe(ctx, id2)
	if err != nil {
		t.Fatal(err)
	}
	if r2.Ratio() != nil || r2.DosesLeft != nil {
		t.Errorf("batch without grams in: ratio %v, doses left %v", r2.Ratio(), r2.DosesLeft)
	}
}

func TestRecipeVersions(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	b := portioned(t, s, addTestCoffee(t, s, "medium roast A"))
	d, _ := s.AddDrink(ctx, "cappuccino")
	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	id, err := s.AddRecipe(ctx, b, d, RecipeVersion{TemperatureC: 92, Grind: "2.4", TargetOutG: 45}, at)
	if err != nil {
		t.Fatal(err)
	}
	at2 := at.Add(24 * time.Hour)
	v2, err := s.AddRecipeVersion(ctx, id, RecipeVersion{Seq: 7, TemperatureC: 93, Grind: "2.2", TargetOutG: 45, Note: "a bit sour"}, at2)
	if err != nil {
		t.Fatal(err)
	}
	if v2.Seq != 2 || !v2.CreatedAt.Equal(at2) || v2.ID == 0 {
		t.Errorf("v2 = %+v", v2)
	}
	r, err := s.Recipe(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if r.Current.Seq != 2 || r.Current.Grind != "2.2" || r.Current.Note != "a bit sour" {
		t.Errorf("current = %+v", r.Current)
	}
	vs, err := s.RecipeVersions(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 2 || vs[0].Seq != 2 || vs[1].Seq != 1 {
		t.Fatalf("versions = %+v", vs)
	}
	if vs[1].TemperatureC != 92 || vs[1].Grind != "2.4" {
		t.Errorf("version 1 changed: %+v", vs[1])
	}
	if _, err := s.RecipeVersions(ctx, 99); !errors.Is(err, ErrNotFound) {
		t.Errorf("RecipeVersions(99): %v, want ErrNotFound", err)
	}
	if _, err := s.AddRecipeVersion(ctx, 99, v2, at2); !errors.Is(err, ErrNotFound) {
		t.Errorf("AddRecipeVersion(99): %v, want ErrNotFound", err)
	}
}

func TestRecipesOfFinishedBatches(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	cid := addTestCoffee(t, s, "medium roast A")
	b1 := portioned(t, s, cid)
	b2 := portioned(t, s, cid)
	d, _ := s.AddDrink(ctx, "cappuccino")
	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	v := RecipeVersion{TemperatureC: 92, Grind: "2.4", TargetOutG: 45}
	r1, err := s.AddRecipe(ctx, b1, d, v, at)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddRecipe(ctx, b2, d, v, at); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishBatch(ctx, b1, at); err != nil {
		t.Fatal(err)
	}
	open, err := s.Recipes(ctx, false)
	if err != nil || len(open) != 1 || open[0].BatchID != b2 {
		t.Fatalf("Recipes(false) = %+v, %v", open, err)
	}
	all, err := s.Recipes(ctx, true)
	if err != nil || len(all) != 2 {
		t.Fatalf("Recipes(true) = %+v, %v", all, err)
	}
	for _, r := range all {
		if r.BatchFinished != (r.BatchID == b1) {
			t.Errorf("recipe of batch %d: BatchFinished = %v", r.BatchID, r.BatchFinished)
		}
	}
	if _, err := s.AddRecipeVersion(ctx, r1, v, at); !errors.Is(err, ErrConflict) {
		t.Errorf("version on finished batch: %v, want ErrConflict", err)
	}
	d2, _ := s.AddDrink(ctx, "americano")
	if _, err := s.AddRecipe(ctx, b1, d2, v, at); !errors.Is(err, ErrConflict) {
		t.Errorf("recipe on finished batch: %v, want ErrConflict", err)
	}
	if _, err := s.AddBatch(ctx, cid, "2026-12-02"); err != nil {
		t.Fatal(err)
	}
	if open, _ = s.Recipes(ctx, false); len(open) != 1 {
		t.Errorf("a new batch changed Recipes(false): %d", len(open))
	}
}

func TestRecipeVersionProfile(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	if _, _, _, err := s.AddMachineRead(testMachine(), "3.2", "medewictl", readAt); err != nil {
		t.Fatal(err)
	}
	b := portioned(t, s, addTestCoffee(t, s, "medium roast A"))
	d, _ := s.AddDrink(ctx, "cappuccino")
	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	one, two := int64(1), int64(2)
	id, err := s.AddRecipe(ctx, b, d, RecipeVersion{TemperatureC: 92, Grind: "2.4", TargetOutG: 45, ProfileID: &one}, at)
	if err != nil {
		t.Fatal(err)
	}
	v2, err := s.AddRecipeVersion(ctx, id, RecipeVersion{TemperatureC: 92, Grind: "2.4", TargetOutG: 45, ProfileID: &two}, at)
	if err != nil {
		t.Fatal(err)
	}
	if v2.ProfileID == nil || *v2.ProfileID != 2 {
		t.Errorf("stored version = %+v", v2)
	}
	r, err := s.Recipe(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if c := r.Current; c.ProfileID == nil || *c.ProfileID != 2 || c.ProfileName != "TEST B" || c.ProfileLabel != "TEST B" {
		t.Errorf("current = %+v", c)
	}
	vs, err := s.RecipeVersions(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if vs[1].ProfileID == nil || *vs[1].ProfileID != 1 || vs[1].ProfileName != "TEST A" {
		t.Errorf("version 1 = %+v", vs[1])
	}
	unknown := int64(99)
	if _, err := s.AddRecipeVersion(ctx, id, RecipeVersion{TemperatureC: 92, Grind: "2", TargetOutG: 40, ProfileID: &unknown}, at); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown profile: %v, want ErrNotFound", err)
	}
	// An old version has no profile and still lists.
	id2, err := s.AddRecipe(ctx, portioned(t, s, addTestCoffee(t, s, "medium roast B")), d, RecipeVersion{TemperatureC: 92, Grind: "2", TargetOutG: 40}, at)
	if err != nil {
		t.Fatal(err)
	}
	old, err := s.RecipeVersions(ctx, id2)
	if err != nil || len(old) != 1 || old[0].ProfileID != nil || old[0].ProfileName != "" || old[0].ProfileLabel != "" {
		t.Errorf("old version = %+v, %v", old, err)
	}
}
