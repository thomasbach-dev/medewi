package store

import (
	"context"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/brew"
)

func TestCompare(t *testing.T) {
	id := func(n int64) *int64 { return &n }
	ver := func(profile *int64, label string, temp float64) RecipeVersion {
		return RecipeVersion{ProfileID: profile, ProfileLabel: label, TemperatureC: temp}
	}
	tests := []struct {
		name string
		rep  Reported
		v    RecipeVersion
		want Deviation
	}{
		{"ids equal", Reported{ProfileID: id(1), SetpointC: f64(92)}, ver(id(1), "TEST A", 92), Deviation{Same, Same}},
		{"ids differ", Reported{ProfileID: id(2), SetpointC: f64(92)}, ver(id(1), "TEST A", 92), Deviation{Differs, Same}},
		{"ids win over labels", Reported{Label: "TEST A", ProfileID: id(2)}, ver(id(1), "TEST A", 92), Deviation{Differs, Unknown}},
		{"label equal", Reported{Label: "TEST A"}, ver(id(1), "TEST A", 92), Deviation{Same, Unknown}},
		{"label differs", Reported{Label: "TEST B"}, ver(id(1), "TEST A", 92), Deviation{Differs, Unknown}},
		{"label trimmed", Reported{Label: " TEST A "}, ver(id(1), "TEST A ", 92), Deviation{Same, Unknown}},
		{"label case matters", Reported{Label: "test a"}, ver(id(1), "TEST A", 92), Deviation{Differs, Unknown}},
		{"empty label", Reported{}, ver(id(1), "TEST A", 92), Deviation{Unknown, Unknown}},
		{"blank label", Reported{Label: "  "}, ver(id(1), "TEST A", 92), Deviation{Unknown, Unknown}},
		{"version without profile", Reported{Label: "TEST A", ProfileID: id(1)}, ver(nil, "", 92), Deviation{Unknown, Unknown}},
		{"setpoint nil", Reported{ProfileID: id(1)}, ver(id(1), "TEST A", 92), Deviation{Same, Unknown}},
		{"92.0 against 92.5", Reported{SetpointC: f64(92)}, ver(nil, "", 92.5), Deviation{Unknown, Same}},
		{"92.5 against 92.0", Reported{SetpointC: f64(92.5)}, ver(nil, "", 92), Deviation{Unknown, Same}},
		{"92.6 against 92.0", Reported{SetpointC: f64(92.6)}, ver(nil, "", 92), Deviation{Unknown, Differs}},
		{"92.0 against 92.6", Reported{SetpointC: f64(92)}, ver(nil, "", 92.6), Deviation{Unknown, Differs}},
		{"92.0 against 92.54", Reported{SetpointC: f64(92)}, ver(nil, "", 92.54), Deviation{Unknown, Differs}},
		{"92.55 against 92.05", Reported{SetpointC: f64(92.55)}, ver(nil, "", 92.05), Deviation{Unknown, Same}},
		{"91.4 against 92.0", Reported{SetpointC: f64(91.4)}, ver(nil, "", 92), Deviation{Unknown, Differs}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Compare(tt.rep, tt.v); got != tt.want {
				t.Errorf("Compare = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestDeviationAny(t *testing.T) {
	for d, want := range map[Deviation]bool{
		{Same, Same}:       false,
		{Unknown, Unknown}: false,
		{Differs, Same}:    true,
		{Same, Differs}:    true,
		{Unknown, Differs}: true,
	} {
		if got := d.Any(); got != want {
			t.Errorf("%+v.Any() = %v, want %v", d, got, want)
		}
	}
}

func TestSuggest(t *testing.T) {
	a, b := int64(1), int64(2)
	rec := func(id int64, profile *int64, label string, temp float64) Recipe {
		return Recipe{ID: id, Current: RecipeVersion{ProfileID: profile, ProfileLabel: label, TemperatureC: temp}}
	}
	rep := Reported{Label: "TEST A", ProfileID: &a, SetpointC: f64(92)}
	t.Run("one match", func(t *testing.T) {
		got, ok := Suggest(rep, []Recipe{rec(10, &b, "TEST B", 92), rec(11, &a, "TEST A", 92.3), rec(12, &a, "TEST A", 80)})
		if !ok || got != 11 {
			t.Errorf("Suggest = %d, %v; want 11, true", got, ok)
		}
	})
	t.Run("match by label only", func(t *testing.T) {
		got, ok := Suggest(Reported{Label: "TEST B", SetpointC: f64(92)}, []Recipe{rec(10, &a, "TEST A", 92), rec(11, &b, "TEST B", 92)})
		if !ok || got != 11 {
			t.Errorf("Suggest = %d, %v; want 11, true", got, ok)
		}
	})
	t.Run("two matches", func(t *testing.T) {
		if got, ok := Suggest(rep, []Recipe{rec(10, &a, "TEST A", 92), rec(11, &a, "TEST A", 92.4)}); ok {
			t.Errorf("Suggest = %d, true; want none", got)
		}
	})
	t.Run("temperature matches, profile unknown", func(t *testing.T) {
		if got, ok := Suggest(Reported{SetpointC: f64(92)}, []Recipe{rec(10, &a, "TEST A", 92)}); ok {
			t.Errorf("Suggest = %d, true; want none", got)
		}
	})
	t.Run("candidate without profile", func(t *testing.T) {
		if got, ok := Suggest(rep, []Recipe{rec(10, nil, "", 92)}); ok {
			t.Errorf("Suggest = %d, true; want none", got)
		}
	})
	t.Run("no candidates", func(t *testing.T) {
		if got, ok := Suggest(rep, nil); ok {
			t.Errorf("Suggest = %d, true; want none", got)
		}
	})
}

// suggestionSetup has the default "medium roast A" recipe with TEST A at
// 92.0 and another open recipe "dark roast B" with TEST B at 89.0.
func suggestionSetup(t *testing.T) (s *Store, rA, rB, bB, pA, pB int64) {
	t.Helper()
	ctx := context.Background()
	s, _ = openTemp(t)
	_, _, ids, err := s.AddMachineRead(testMachine(), "3.2", "medewictl", readAt)
	if err != nil || len(ids) != 2 {
		t.Fatalf("machine read: %v, %v", ids, err)
	}
	pA, pB = ids[0], ids[1]
	batch := func(coffee string, profile int64, temp float64) (int64, int64) {
		b := portioned(t, s, addTestCoffee(t, s, coffee))
		d, err := s.AddDrink(ctx, "espresso "+coffee)
		if err != nil {
			t.Fatal(err)
		}
		r, err := s.AddRecipe(ctx, b, d, RecipeVersion{TemperatureC: temp, Grind: "2.4", TargetOutG: 36, ProfileID: &profile},
			time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC))
		if err != nil {
			t.Fatal(err)
		}
		return b, r
	}
	_, rA = batch("medium roast A", pA, 92)
	bB, rB = batch("dark roast B", pB, 89)
	if err := s.SetDefault(ctx, &rA); err != nil {
		t.Fatal(err)
	}
	return s, rA, rB, bB, pA, pB
}

// reportedShot stores a closed shot that reported rep, links it (to the
// default) and returns it.
func reportedShot(t *testing.T, s *Store, rep Reported) Brew {
	t.Helper()
	ctx := context.Background()
	start := at10(5, 0)
	id, err := s.BeginBrew(ctx, start, rep)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishBrew(ctx, id, brew.Summary{
		StartedAt: start, EndedAt: start.Add(25 * time.Second), Kind: brew.Shot,
		Duration: 25 * time.Second, PeakBar: 9, VolumeML: 40,
	}); err != nil {
		t.Fatal(err)
	}
	link(t, s, id, "default")
	return getBrew(t, s, id)
}

func TestLinkBrewSuggestion(t *testing.T) {
	t.Run("fits another recipe", func(t *testing.T) {
		s, rA, rB, _, _, pB := suggestionSetup(t)
		b := reportedShot(t, s, Reported{Label: "TEST B", ProfileID: &pB, SetpointC: f64(89)})
		if b.SuggestedRecipeID == nil || *b.SuggestedRecipeID != rB {
			t.Errorf("suggestion = %v, want %d", b.SuggestedRecipeID, rB)
		}
		wantLinked(t, s, b.ID, "default", rA, 1)
	})
	t.Run("fits its own recipe", func(t *testing.T) {
		s, _, _, _, pA, _ := suggestionSetup(t)
		if b := reportedShot(t, s, Reported{Label: "TEST A", ProfileID: &pA, SetpointC: f64(92)}); b.SuggestedRecipeID != nil {
			t.Errorf("suggestion = %d, want none", *b.SuggestedRecipeID)
		}
	})
	t.Run("deviates from the others too", func(t *testing.T) {
		s, _, _, _, _, pB := suggestionSetup(t)
		if b := reportedShot(t, s, Reported{Label: "TEST B", ProfileID: &pB, SetpointC: f64(95)}); b.SuggestedRecipeID != nil {
			t.Errorf("suggestion = %d, want none", *b.SuggestedRecipeID)
		}
	})
	t.Run("batch finished", func(t *testing.T) {
		s, _, _, bB, _, pB := suggestionSetup(t)
		if _, err := s.FinishBatch(context.Background(), bB, at10(0, 0)); err != nil {
			t.Fatal(err)
		}
		if b := reportedShot(t, s, Reported{Label: "TEST B", ProfileID: &pB, SetpointC: f64(89)}); b.SuggestedRecipeID != nil {
			t.Errorf("suggestion = %d, want none", *b.SuggestedRecipeID)
		}
	})
	t.Run("linked recipe is excluded", func(t *testing.T) {
		s, rA, _, bB, _, pB := suggestionSetup(t)
		ctx := context.Background()
		if _, err := s.FinishBatch(ctx, bB, at10(0, 0)); err != nil {
			t.Fatal(err)
		}
		rep := Reported{Label: "TEST B", ProfileID: &pB, SetpointC: f64(89)}
		start := at10(5, 0)
		id, err := s.BeginBrew(ctx, start, rep)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddRecipeVersion(ctx, rA, RecipeVersion{TemperatureC: 89, Grind: "2.4", TargetOutG: 36, ProfileID: &pB}, at10(6, 0)); err != nil {
			t.Fatal(err)
		}
		if err := s.FinishBrew(ctx, id, brew.Summary{
			StartedAt: start, EndedAt: start.Add(25 * time.Second), Kind: brew.Shot,
			Duration: 25 * time.Second, PeakBar: 9, VolumeML: 40,
		}); err != nil {
			t.Fatal(err)
		}
		link(t, s, id, "default")
		wantLinked(t, s, id, "default", rA, 1)
		if b := getBrew(t, s, id); b.SuggestedRecipeID != nil {
			t.Errorf("suggestion = %d, want none", *b.SuggestedRecipeID)
		}
	})
	t.Run("second link keeps the suggestion", func(t *testing.T) {
		s, _, rB, _, _, pB := suggestionSetup(t)
		b := reportedShot(t, s, Reported{Label: "TEST B", ProfileID: &pB, SetpointC: f64(89)})
		link(t, s, b.ID, "default")
		if got := getBrew(t, s, b.ID); got.SuggestedRecipeID == nil || *got.SuggestedRecipeID != rB {
			t.Errorf("suggestion = %v, want %d", got.SuggestedRecipeID, rB)
		}
	})
	t.Run("unlinked brew", func(t *testing.T) {
		s, _ := openTemp(t)
		id := shotAt(t, s, at10(5, 0))
		link(t, s, id, "")
		if b := getBrew(t, s, id); b.SuggestedRecipeID != nil {
			t.Errorf("suggestion = %d, want none", *b.SuggestedRecipeID)
		}
	})
}
