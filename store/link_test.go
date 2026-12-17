package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/brew"
)

// at10 is 2026-12-01 at 10:mm:ss UTC.
func at10(mm, ss int) time.Time { return time.Date(2026, 12, 1, 10, mm, ss, 0, time.UTC) }

// linkSetup builds two open batches with one recipe each (created at 08:00).
func linkSetup(t *testing.T) (s *Store, b1, b2, r1, r2 int64) {
	t.Helper()
	s, _ = openTemp(t)
	cid := addTestCoffee(t, s, "medium roast A")
	b1, b2 = portioned(t, s, cid), portioned(t, s, cid)
	return s, b1, b2, choiceRecipe(t, s, b1), choiceRecipe(t, s, b2)
}

// closedBrew stores a closed brew of kind that started at start.
func closedBrew(t *testing.T, s *Store, start time.Time, kind brew.Kind) int64 {
	t.Helper()
	ctx := context.Background()
	id, err := s.BeginBrew(ctx, start, Reported{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishBrew(ctx, id, brew.Summary{
		StartedAt: start, EndedAt: start.Add(25 * time.Second), Kind: kind,
		Duration: 25 * time.Second, PeakBar: 9, VolumeML: 40,
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func shotAt(t *testing.T, s *Store, start time.Time) int64 {
	t.Helper()
	return closedBrew(t, s, start, brew.Shot)
}

// linkedAt is when the tests decide links; it plays no part in the rule.
var linkedAt = time.Date(2026, 12, 1, 23, 0, 0, 0, time.UTC)

// link links brew id at linkedAt and checks the returned link.
func link(t *testing.T, s *Store, id int64, want string) {
	t.Helper()
	linkAt(t, s, id, linkedAt, want)
}

func linkAt(t *testing.T, s *Store, id int64, at time.Time, want string) {
	t.Helper()
	got, err := s.LinkBrew(context.Background(), id, at)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("LinkBrew(%d) = %q, want %q", id, got, want)
	}
}

// checkedAt returns the brew's link_checked_at; nil when not set.
func checkedAt(t *testing.T, s *Store, id int64) *time.Time {
	t.Helper()
	var v sql.NullString
	if err := s.db.QueryRow(`SELECT link_checked_at FROM brews WHERE id = ?`, id).Scan(&v); err != nil {
		t.Fatal(err)
	}
	at, err := parseNullTS(v)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

func wantCheckedAt(t *testing.T, s *Store, id int64, want time.Time) {
	t.Helper()
	if got := checkedAt(t, s, id); got == nil || !got.Equal(want) {
		t.Errorf("brew %d link_checked_at = %v, want %v", id, got, want)
	}
}

func getBrew(t *testing.T, s *Store, id int64) Brew {
	t.Helper()
	b, err := s.Brew(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// wantLinked checks a brew's link, recipe and version sequence number.
func wantLinked(t *testing.T, s *Store, id int64, link string, recipeID int64, seq int) {
	t.Helper()
	b := getBrew(t, s, id)
	if b.Link != link || b.VersionID == nil || b.RecipeID == nil || *b.RecipeID != recipeID || b.VersionSeq != seq {
		t.Errorf("brew %d = link %q, recipe %v, version %v seq %d; want %q, recipe %d seq %d",
			id, b.Link, b.RecipeID, b.VersionID, b.VersionSeq, link, recipeID, seq)
	}
}

func wantUnlinked(t *testing.T, s *Store, id int64, link string) {
	t.Helper()
	b := getBrew(t, s, id)
	if b.Link != link || b.VersionID != nil || b.RecipeID != nil {
		t.Errorf("brew %d = link %q, version %v; want %q and no version", id, b.Link, b.VersionID, link)
	}
}

func TestLinkBrewDefault(t *testing.T) {
	s, _, _, r1, _ := linkSetup(t)
	if err := s.SetDefault(context.Background(), &r1); err != nil {
		t.Fatal(err)
	}
	id := shotAt(t, s, at10(5, 0))
	if got := checkedAt(t, s, id); got != nil {
		t.Errorf("link_checked_at before linking = %v", got)
	}
	link(t, s, id, "default")
	wantLinked(t, s, id, "default", r1, 1)
	wantCheckedAt(t, s, id, linkedAt)
}

func TestLinkBrewNothing(t *testing.T) {
	s, _, _, _, _ := linkSetup(t)
	id := shotAt(t, s, at10(5, 0))
	link(t, s, id, "")
	wantUnlinked(t, s, id, "")
	wantCheckedAt(t, s, id, linkedAt)
}

// A brew left unlinked stays unlinked when a default is set later.
func TestLinkBrewUnlinkedOnce(t *testing.T) {
	ctx := context.Background()
	s, _, _, r1, _ := linkSetup(t)
	id := shotAt(t, s, at10(5, 0))
	first := at10(6, 0)
	linkAt(t, s, id, first, "")
	if err := s.SetDefault(ctx, &r1); err != nil {
		t.Fatal(err)
	}
	if err := s.SetNext(ctx, &r1, at10(0, 0)); err != nil {
		t.Fatal(err)
	}
	linkAt(t, s, id, at10(7, 0), "")
	wantUnlinked(t, s, id, "")
	wantCheckedAt(t, s, id, first)
	if c, _ := s.Choice(ctx, at10(7, 0)); c.NextRecipeID == nil {
		t.Error("a link that changed nothing cleared the next")
	}
}

// Next and default on the same recipe: the link is next.
func TestLinkBrewNextIsDefault(t *testing.T) {
	ctx := context.Background()
	s, _, _, r1, _ := linkSetup(t)
	if err := s.SetDefault(ctx, &r1); err != nil {
		t.Fatal(err)
	}
	if err := s.SetNext(ctx, &r1, at10(0, 0)); err != nil {
		t.Fatal(err)
	}
	id := shotAt(t, s, at10(5, 0))
	link(t, s, id, "next")
	wantLinked(t, s, id, "next", r1, 1)
	c, err := s.Choice(ctx, at10(5, 0))
	if err != nil {
		t.Fatal(err)
	}
	if c.NextRecipeID != nil || c.DefaultRecipeID == nil || *c.DefaultRecipeID != r1 {
		t.Errorf("choice = %+v, want the default only", c)
	}
}

func TestLinkBrewDefaultBatchFinished(t *testing.T) {
	ctx := context.Background()
	s, b1, _, r1, _ := linkSetup(t)
	if err := s.SetDefault(ctx, &r1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishBatch(ctx, b1, at10(0, 0)); err != nil {
		t.Fatal(err)
	}
	id := shotAt(t, s, at10(5, 0))
	link(t, s, id, "")
	wantUnlinked(t, s, id, "")

	// A choice that still points into the finished batch counts neither.
	if _, err := s.db.Exec(`UPDATE choice SET default_recipe_id = ?, next_recipe_id = ?, next_set_at = ?`,
		r1, r1, ts(at10(0, 0))); err != nil {
		t.Fatal(err)
	}
	id = shotAt(t, s, at10(6, 0))
	link(t, s, id, "")
	wantUnlinked(t, s, id, "")
}

func TestLinkBrewNext(t *testing.T) {
	ctx := context.Background()
	s, _, _, r1, r2 := linkSetup(t)
	if err := s.SetDefault(ctx, &r1); err != nil {
		t.Fatal(err)
	}
	tap := func(at time.Time) {
		t.Helper()
		if err := s.SetNext(ctx, &r2, at); err != nil {
			t.Fatal(err)
		}
	}
	nextStored := func() bool {
		t.Helper()
		c, err := s.Choice(ctx, at10(0, 0))
		if err != nil {
			t.Fatal(err)
		}
		return c.NextRecipeID != nil
	}

	tap(at10(0, 0))
	id := shotAt(t, s, at10(5, 0))
	link(t, s, id, "next")
	wantLinked(t, s, id, "next", r2, 1)
	if nextStored() {
		t.Error("the used next is still stored")
	}
	id = shotAt(t, s, at10(6, 0))
	link(t, s, id, "default")
	wantLinked(t, s, id, "default", r1, 1)

	// Both ends of the window count.
	tap(at10(0, 0))
	id = shotAt(t, s, at10(0, 0))
	link(t, s, id, "next")
	tap(at10(0, 0))
	id = shotAt(t, s, at10(30, 0))
	link(t, s, id, "next")
	tap(at10(0, 0))
	id = shotAt(t, s, at10(30, 1))
	link(t, s, id, "default")
	if !nextStored() {
		t.Error("a next too old for the shot was cleared")
	}

	// A tap after the shot started is not for that shot.
	tap(at10(6, 0))
	id = shotAt(t, s, at10(5, 0))
	link(t, s, id, "default")
	if !nextStored() {
		t.Error("a next tapped after the shot was cleared")
	}
}

func TestLinkBrewVersionAtStart(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	b := portioned(t, s, addTestCoffee(t, s, "medium roast A"))
	d, err := s.AddDrink(ctx, "espresso")
	if err != nil {
		t.Fatal(err)
	}
	v := RecipeVersion{TemperatureC: 92, Grind: "2.4", TargetOutG: 40}
	r, err := s.AddRecipe(ctx, b, d, v, time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetDefault(ctx, &r); err != nil {
		t.Fatal(err)
	}
	id := shotAt(t, s, at10(5, 0))
	v.Grind = "2.2"
	if _, err := s.AddRecipeVersion(ctx, r, v, at10(10, 0)); err != nil {
		t.Fatal(err)
	}
	link(t, s, id, "default") // linked at 10:11, after version 2
	wantLinked(t, s, id, "default", r, 1)
}

func TestLinkBrewRecipeYounger(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	cid := addTestCoffee(t, s, "medium roast A")
	b := portioned(t, s, cid)
	d, err := s.AddDrink(ctx, "espresso")
	if err != nil {
		t.Fatal(err)
	}
	v := RecipeVersion{TemperatureC: 92, Grind: "2.4", TargetOutG: 40}
	young, err := s.AddRecipe(ctx, b, d, v, at10(10, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetDefault(ctx, &young); err != nil {
		t.Fatal(err)
	}
	id := shotAt(t, s, at10(5, 0))
	link(t, s, id, "")
	wantUnlinked(t, s, id, "")

	// A younger next falls through to the default, and stays stored.
	old := choiceRecipe(t, s, portioned(t, s, cid))
	if err := s.SetDefault(ctx, &old); err != nil {
		t.Fatal(err)
	}
	if err := s.SetNext(ctx, &young, at10(0, 0)); err != nil {
		t.Fatal(err)
	}
	id = shotAt(t, s, at10(5, 0))
	link(t, s, id, "default")
	wantLinked(t, s, id, "default", old, 1)
	if c, _ := s.Choice(ctx, at10(5, 0)); c.NextRecipeID == nil {
		t.Error("the skipped next was cleared")
	}
}

func TestLinkBrewOnce(t *testing.T) {
	ctx := context.Background()
	s, _, _, r1, r2 := linkSetup(t)
	if err := s.SetDefault(ctx, &r1); err != nil {
		t.Fatal(err)
	}
	id := shotAt(t, s, at10(5, 0))
	link(t, s, id, "default")
	link(t, s, id, "default")
	if err := s.SetDefault(ctx, &r2); err != nil {
		t.Fatal(err)
	}
	if err := s.SetNext(ctx, &r2, at10(0, 0)); err != nil {
		t.Fatal(err)
	}
	link(t, s, id, "default")
	wantLinked(t, s, id, "default", r1, 1)
	if c, _ := s.Choice(ctx, at10(5, 0)); c.NextRecipeID == nil {
		t.Error("a link that changed nothing cleared the next")
	}

	// A brew moved to nothing keeps its link "moved".
	moved := shotAt(t, s, at10(6, 0))
	if err := s.MoveBrew(ctx, moved, nil); err != nil {
		t.Fatal(err)
	}
	link(t, s, moved, "moved")
	wantUnlinked(t, s, moved, "moved")
	if got := checkedAt(t, s, moved); got != nil {
		t.Errorf("a brew moved before linking got link_checked_at %v", got)
	}

	// A version without a link is kept as well.
	bare := shotAt(t, s, at10(6, 30))
	if _, err := s.db.Exec(`UPDATE brews SET recipe_version_id = ? WHERE id = ?`, *getBrew(t, s, id).VersionID, bare); err != nil {
		t.Fatal(err)
	}
	link(t, s, bare, "")
	wantLinked(t, s, bare, "", r1, 1)

	if _, err := s.LinkBrew(ctx, 999, linkedAt); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown brew: %v, want ErrNotFound", err)
	}
	open, err := s.BeginBrew(ctx, at10(7, 0), Reported{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.LinkBrew(ctx, open, linkedAt); !errors.Is(err, ErrConflict) {
		t.Errorf("open brew: %v, want ErrConflict", err)
	}
	wantUnlinked(t, s, open, "")
	if got := checkedAt(t, s, open); got != nil {
		t.Errorf("an open brew got link_checked_at %v", got)
	}
}

// suggest sets a brew's suggested recipe; the store has no writer for it yet.
func suggest(t *testing.T, s *Store, id, recipeID int64) {
	t.Helper()
	if _, err := s.db.Exec(`UPDATE brews SET suggested_recipe_id = ? WHERE id = ?`, recipeID, id); err != nil {
		t.Fatal(err)
	}
}

func TestMoveBrew(t *testing.T) {
	ctx := context.Background()
	s, b1, b2, r1, r2 := linkSetup(t)
	if err := s.SetDefault(ctx, &r1); err != nil {
		t.Fatal(err)
	}
	id := shotAt(t, s, at10(5, 0))
	link(t, s, id, "default")
	suggest(t, s, id, r2)
	v := RecipeVersion{TemperatureC: 93, Grind: "2.0", TargetOutG: 40}
	if _, err := s.AddRecipeVersion(ctx, r2, v, at10(10, 0)); err != nil {
		t.Fatal(err)
	}

	if err := s.MoveBrew(ctx, id, &r2); err != nil {
		t.Fatal(err)
	}
	wantLinked(t, s, id, "moved", r2, 1)
	if b := getBrew(t, s, id); b.SuggestedRecipeID != nil {
		t.Errorf("suggestion = %v, want cleared", *b.SuggestedRecipeID)
	}
	later := shotAt(t, s, at10(15, 0))
	if err := s.MoveBrew(ctx, later, &r2); err != nil {
		t.Fatal(err)
	}
	wantLinked(t, s, later, "moved", r2, 2)

	// A recipe younger than the shot: its first version.
	d, err := s.AddDrink(ctx, "lungo")
	if err != nil {
		t.Fatal(err)
	}
	young, err := s.AddRecipe(ctx, b1, d, v, at10(20, 0))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddRecipeVersion(ctx, young, v, at10(25, 0)); err != nil {
		t.Fatal(err)
	}
	if err := s.MoveBrew(ctx, id, &young); err != nil {
		t.Fatal(err)
	}
	wantLinked(t, s, id, "moved", young, 1)

	// A finished batch's recipe is allowed.
	if _, err := s.FinishBatch(ctx, b2, at10(30, 0)); err != nil {
		t.Fatal(err)
	}
	if err := s.MoveBrew(ctx, id, &r2); err != nil {
		t.Fatal(err)
	}
	wantLinked(t, s, id, "moved", r2, 1)

	if err := s.MoveBrew(ctx, id, nil); err != nil {
		t.Fatal(err)
	}
	wantUnlinked(t, s, id, "moved")

	lost := closedBrew(t, s, at10(35, 0), brew.TruncatedLost)
	if err := s.MoveBrew(ctx, lost, &r1); err != nil {
		t.Errorf("truncated-lost: %v, want no error", err)
	}
	wantLinked(t, s, lost, "moved", r1, 1)

	flush := closedBrew(t, s, at10(40, 0), brew.Flush)
	if err := s.MoveBrew(ctx, flush, &r1); !errors.Is(err, ErrConflict) {
		t.Errorf("flush: %v, want ErrConflict", err)
	}
	wantUnlinked(t, s, flush, "")
	open, err := s.BeginBrew(ctx, at10(41, 0), Reported{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MoveBrew(ctx, open, &r1); !errors.Is(err, ErrConflict) {
		t.Errorf("open brew: %v, want ErrConflict", err)
	}
	if err := s.MoveBrew(ctx, 999, &r1); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown brew: %v, want ErrNotFound", err)
	}
	err = s.MoveBrew(ctx, id, i64(999))
	if !errors.Is(err, ErrNotFound) || !strings.HasPrefix(err.Error(), "recipe_id: ") {
		t.Errorf("unknown recipe: %v, want recipe_id: ErrNotFound", err)
	}
	wantUnlinked(t, s, id, "moved")
}

func TestSetBrewWeights(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	id := shotAt(t, s, at10(5, 0))
	if err := s.SetBrewWeights(ctx, id, fp(18), fp(40.5)); err != nil {
		t.Fatal(err)
	}
	b := getBrew(t, s, id)
	if b.GramsInG == nil || *b.GramsInG != 18 || b.GramsOutG == nil || *b.GramsOutG != 40.5 {
		t.Errorf("weights = %v, %v; want 18, 40.5", b.GramsInG, b.GramsOutG)
	}
	if err := s.SetBrewWeights(ctx, id, nil, fp(41)); err != nil {
		t.Fatal(err)
	}
	b = getBrew(t, s, id)
	if b.GramsInG != nil || b.GramsOutG == nil || *b.GramsOutG != 41 {
		t.Errorf("weights = %v, %v; want nil, 41", b.GramsInG, b.GramsOutG)
	}
	if err := s.SetBrewWeights(ctx, 999, nil, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown brew: %v, want ErrNotFound", err)
	}

	// A truncated brew takes weights; a flush and an open brew do not.
	lost := closedBrew(t, s, at10(10, 0), brew.TruncatedLost)
	if err := s.SetBrewWeights(ctx, lost, fp(18), nil); err != nil {
		t.Errorf("truncated-lost: %v", err)
	}
	flush := closedBrew(t, s, at10(15, 0), brew.Flush)
	open, err := s.BeginBrew(ctx, at10(20, 0), Reported{})
	if err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]int64{"flush": flush, "open brew": open} {
		if err := s.SetBrewWeights(ctx, id, fp(18), fp(40)); !errors.Is(err, ErrConflict) {
			t.Errorf("%s: %v, want ErrConflict", name, err)
		}
		if b := getBrew(t, s, id); b.GramsInG != nil || b.GramsOutG != nil {
			t.Errorf("%s: weights %v, %v; want none", name, b.GramsInG, b.GramsOutG)
		}
	}
}

func TestDropSuggestion(t *testing.T) {
	ctx := context.Background()
	s, _, _, r1, _ := linkSetup(t)
	id := shotAt(t, s, at10(5, 0))
	suggest(t, s, id, r1)
	if b := getBrew(t, s, id); b.SuggestedRecipeID == nil || *b.SuggestedRecipeID != r1 {
		t.Fatalf("suggestion = %v, want %d", b.SuggestedRecipeID, r1)
	}
	if err := s.DropSuggestion(ctx, id); err != nil {
		t.Fatal(err)
	}
	if b := getBrew(t, s, id); b.SuggestedRecipeID != nil {
		t.Errorf("suggestion = %v, want nil", *b.SuggestedRecipeID)
	}
	if err := s.DropSuggestion(ctx, id); err != nil {
		t.Errorf("drop again: %v", err)
	}
	if err := s.DropSuggestion(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown brew: %v, want ErrNotFound", err)
	}
}

// Dialing in is a normal recipe on a batch that is not portioned yet: its
// trial shots link like any shot, but only shots started at or after
// PortionedAt use up doses.
func TestTrialShotsBeforePortioningDoNotUseDoses(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	cid := addTestCoffee(t, s, "medium roast A")
	b, err := s.AddBatch(ctx, cid, "2026-12-01")
	if err != nil {
		t.Fatal(err)
	}
	r := choiceRecipe(t, s, b) // on the batch before its portioning
	if err := s.SetDefault(ctx, &r); err != nil {
		t.Fatal(err)
	}
	trial := shotAt(t, s, at10(5, 0))
	link(t, s, trial, "default")

	p := Portion{GramsIn: 18, Basket: "18 g", Doses: 16, FrozenOn: "2026-12-01"}
	if err := s.PortionBatch(ctx, b, p, at10(30, 0)); err != nil {
		t.Fatal(err)
	}
	left := func(want int) {
		t.Helper()
		got, err := s.Batch(ctx, b)
		if err != nil {
			t.Fatal(err)
		}
		if d := got.DosesLeft(); d == nil || *d != want {
			t.Errorf("DosesLeft = %v, want %d", d, want)
		}
	}
	left(16)
	wantLinked(t, s, trial, "default", r, 1)

	later := shotAt(t, s, at10(45, 0))
	link(t, s, later, "default")
	wantLinked(t, s, later, "default", r, 1)
	left(15)
	wantLinked(t, s, trial, "default", r, 1)
}
