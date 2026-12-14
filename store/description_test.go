package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// v3File builds a database as version 3 of the schema wrote it, with a
// recipe.
func v3File(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "v3.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	const at = `'2026-01-01T08:00:00.000000000Z'`
	for _, q := range []string{
		schema,
		schemaV2,
		schemaV3,
		`PRAGMA user_version = 3`,
		`INSERT INTO coffees (id, name) VALUES (1, 'medium roast A')`,
		`INSERT INTO batches (id, coffee_id, opened_on) VALUES (1, 1, '2026-01-01')`,
		`INSERT INTO drinks (id, name) VALUES (1, 'cappuccino')`,
		`INSERT INTO recipes (id, batch_id, drink_id, created_at) VALUES (1, 1, 1, ` + at + `)`,
		`INSERT INTO recipe_versions (recipe_id, seq, created_at, temperature_c, grind, target_out_g)
			VALUES (1, 1, ` + at + `, 92, '2.4', 45)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOpenUpgradesV3(t *testing.T) {
	s, err := Open(v3File(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if v := userVersion(t, s.db); v != schemaUserVersion {
		t.Fatalf("user_version = %d, want %d", v, schemaUserVersion)
	}
	r, err := s.Recipe(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if r.Description != "" || r.Current.Grind != "2.4" {
		t.Errorf("recipe = %+v", r)
	}
}

// describedRecipe returns a store with one recipe at version 1 and its ids.
func describedRecipe(t *testing.T) (s *Store, recipeID, batchID int64) {
	t.Helper()
	ctx := context.Background()
	s, _ = openTemp(t)
	batchID = portioned(t, s, addTestCoffee(t, s, "medium roast A"))
	d, err := s.AddDrink(ctx, "cappuccino")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	recipeID, err = s.AddRecipe(ctx, batchID, d, RecipeVersion{TemperatureC: 92, Grind: "2.4", TargetOutG: 45}, at)
	if err != nil {
		t.Fatal(err)
	}
	return s, recipeID, batchID
}

func TestRecipeDescription(t *testing.T) {
	ctx := context.Background()
	s, id, batch := describedRecipe(t)
	if err := s.SetRecipeDescription(ctx, id, "spicy, dark chocolate"); err != nil {
		t.Fatal(err)
	}
	r, err := s.Recipe(ctx, id)
	if err != nil || r.Description != "spicy, dark chocolate" {
		t.Fatalf("Recipe = %q, %v", r.Description, err)
	}
	all, err := s.Recipes(ctx, false)
	if err != nil || len(all) != 1 || all[0].Description != "spicy, dark chocolate" {
		t.Fatalf("Recipes = %+v, %v", all, err)
	}
	if err := s.SetRecipeDescription(ctx, id+99, "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown recipe: %v, want ErrNotFound", err)
	}
	if _, err := s.FinishBatch(ctx, batch, time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRecipeDescription(ctx, id, ""); err != nil {
		t.Fatalf("on a finished batch: %v", err)
	}
	if r, err := s.Recipe(ctx, id); err != nil || r.Description != "" {
		t.Errorf("cleared = %q, %v", r.Description, err)
	}
}

func TestAddRecipeVersionIf(t *testing.T) {
	ctx := context.Background()
	s, id, batch := describedRecipe(t)
	at := time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)
	v := RecipeVersion{TemperatureC: 92, Grind: "2.3", TargetOutG: 45}
	got, err := s.AddRecipeVersionIf(ctx, id, 1, v, at)
	if err != nil || got.Seq != 2 || got.Grind != "2.3" {
		t.Fatalf("on seq 1 = %+v, %v", got, err)
	}
	if _, err := s.AddRecipeVersionIf(ctx, id, 1, v, at); !errors.Is(err, ErrStale) {
		t.Errorf("again on seq 1: %v, want ErrStale", err)
	}
	if vs, err := s.RecipeVersions(ctx, id); err != nil || len(vs) != 2 {
		t.Errorf("versions = %d, %v; want 2", len(vs), err)
	}
	if _, err := s.AddRecipeVersionIf(ctx, id+99, 1, v, at); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown recipe: %v, want ErrNotFound", err)
	}
	if _, err := s.FinishBatch(ctx, batch, at); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddRecipeVersionIf(ctx, id, 2, v, at); !errors.Is(err, ErrConflict) {
		t.Errorf("finished batch: %v, want ErrConflict", err)
	}
}
