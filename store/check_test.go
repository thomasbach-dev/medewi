package store

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/brew"
)

// checkNow is "now" for the check tests; the window starts 14 days before.
var checkNow = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

func checkDay(day, hour int) time.Time { return time.Date(2026, 12, day, hour, 0, 0, 0, time.UTC) }

func runCheck(t *testing.T, s *Store) []Problem {
	t.Helper()
	got, err := s.CheckInventory(context.Background(), checkNow.AddDate(0, 0, -14), checkNow)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("CheckInventory returned nil, want an empty list")
	}
	return got
}

func wantKinds(t *testing.T, got []Problem, kinds ...string) {
	t.Helper()
	have := []string{}
	for _, p := range got {
		have = append(have, p.Kind)
	}
	if kinds == nil {
		kinds = []string{}
	}
	if !reflect.DeepEqual(have, kinds) {
		t.Fatalf("kinds = %v, want %v (%+v)", have, kinds, got)
	}
}

func openBatchOn(t *testing.T, s *Store, coffee int64, on Date) int64 {
	t.Helper()
	b, err := s.AddBatch(context.Background(), coffee, on)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func portionAt(t *testing.T, s *Store, batch int64, doses int, at time.Time) {
	t.Helper()
	p := Portion{GramsIn: 18, Basket: "18 g", Doses: doses, FrozenOn: "2026-12-01"}
	if err := s.PortionBatch(context.Background(), batch, p, at); err != nil {
		t.Fatal(err)
	}
}

func TestCheckEmptyStore(t *testing.T) {
	s, _ := openTemp(t)
	wantKinds(t, runCheck(t, s))
}

func TestCheckCoffeeWithoutBatch(t *testing.T) {
	s, _ := openTemp(t)
	cid := addTestCoffee(t, s, "coffee #3")
	got := runCheck(t, s)
	wantKinds(t, got, "coffee-no-batch")
	if p := got[0]; p.CoffeeID == nil || *p.CoffeeID != cid || p.CoffeeName != "coffee #3" || p.Reason == "" {
		t.Errorf("problem = %+v", p)
	}
}

func TestCheckFinishedBatchesAreNotFlagged(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	cid := addTestCoffee(t, s, "used up")
	b := openBatchOn(t, s, cid, "2026-10-01")
	if _, err := s.FinishBatch(ctx, b, checkDay(1, 9)); err != nil {
		t.Fatal(err)
	}
	wantKinds(t, runCheck(t, s))
}

func TestCheckBatchNoDosesLeft(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	cid := addTestCoffee(t, s, "medium roast A")
	b := openBatchOn(t, s, cid, "2026-12-01")
	r := choiceRecipe(t, s, b)
	if err := s.SetDefault(ctx, &r); err != nil {
		t.Fatal(err)
	}
	portionAt(t, s, b, 1, checkDay(10, 9))
	old := shotAt(t, s, checkDay(5, 9)) // before the portioning, no link
	shotAt(t, s, checkDay(1, 9))        // before the window
	used := shotAt(t, s, checkDay(11, 9))
	link(t, s, used, "default") // uses the one dose

	got := runCheck(t, s)
	wantKinds(t, got, "batch-no-doses") // old is named here, not again under rule 5
	p := got[0]
	if p.BatchID == nil || *p.BatchID != b || p.CoffeeID == nil || p.RecipeID == nil || *p.RecipeID != r {
		t.Errorf("problem = %+v", p)
	}
	if !reflect.DeepEqual(p.ShotIDs, []int64{old}) || p.MoreShots != 0 {
		t.Errorf("ShotIDs = %v more %d, want [%d]", p.ShotIDs, p.MoreShots, old)
	}
}

// A shot from before the batch was opened belongs to another coffee's
// time: it is not offered for this batch (it falls to rule 5).
func TestCheckNoDosesLeftBoundedByOpenedOn(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	cid := addTestCoffee(t, s, "medium roast A")
	b := openBatchOn(t, s, cid, "2026-12-05")
	r := choiceRecipe(t, s, b)
	if err := s.SetDefault(ctx, &r); err != nil {
		t.Fatal(err)
	}
	portionAt(t, s, b, 1, checkDay(10, 9))
	before := shotAt(t, s, checkDay(3, 9)) // before OpenedOn
	inside := shotAt(t, s, checkDay(6, 9))
	used := shotAt(t, s, checkDay(11, 9))
	link(t, s, used, "default")

	got := runCheck(t, s)
	wantKinds(t, got, "batch-no-doses", "shots-unlinked")
	if !reflect.DeepEqual(got[0].ShotIDs, []int64{inside}) {
		t.Errorf("ShotIDs = %v, want [%d]", got[0].ShotIDs, inside)
	}
	if !reflect.DeepEqual(got[1].ShotIDs, []int64{before}) {
		t.Errorf("unlinked = %v, want [%d]", got[1].ShotIDs, before)
	}
}

// With two recipes there is no obvious target: no per-shot fix list.
func TestCheckNoDosesLeftTwoRecipesNamesNoShots(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	cid := addTestCoffee(t, s, "medium roast A")
	b := openBatchOn(t, s, cid, "2026-12-01")
	r := choiceRecipe(t, s, b)
	choiceRecipe(t, s, b)
	if err := s.SetDefault(ctx, &r); err != nil {
		t.Fatal(err)
	}
	portionAt(t, s, b, 1, checkDay(10, 9))
	shotAt(t, s, checkDay(5, 9))
	used := shotAt(t, s, checkDay(11, 9))
	link(t, s, used, "default")

	got := runCheck(t, s)
	wantKinds(t, got, "batch-no-doses", "shots-unlinked")
	if got[0].RecipeID != nil || len(got[0].ShotIDs) != 0 {
		t.Errorf("problem = %+v", got[0])
	}
}

func TestCheckBatchUnportioned(t *testing.T) {
	s, _ := openTemp(t)
	cid := addTestCoffee(t, s, "medium roast A")
	b := openBatchOn(t, s, cid, "2026-11-20")
	choiceRecipe(t, s, b)
	got := runCheck(t, s)
	wantKinds(t, got, "batch-unportioned")
	if got[0].BatchID == nil || *got[0].BatchID != b {
		t.Errorf("problem = %+v", got[0])
	}
}

// Trial shots before the portioning must not make the batch a problem
// within 14 days of opening.
func TestCheckTrialShotsWithinFourteenDays(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	cid := addTestCoffee(t, s, "medium roast A")
	b := openBatchOn(t, s, cid, "2026-12-10")
	r := choiceRecipe(t, s, b)
	if err := s.SetDefault(ctx, &r); err != nil {
		t.Fatal(err)
	}
	trial := shotAt(t, s, checkDay(11, 9))
	link(t, s, trial, "default")
	wantKinds(t, runCheck(t, s))
}

func TestCheckBatchWithoutRecipe(t *testing.T) {
	s, _ := openTemp(t)
	cid := addTestCoffee(t, s, "medium roast A")
	b := portioned(t, s, cid)
	got := runCheck(t, s)
	wantKinds(t, got, "batch-no-recipe")
	if got[0].BatchID == nil || *got[0].BatchID != b || got[0].RecipeID != nil {
		t.Errorf("problem = %+v", got[0])
	}
}

func TestCheckUnlinkedShots(t *testing.T) {
	s, _ := openTemp(t)
	cid := addTestCoffee(t, s, "medium roast A")
	b := openBatchOn(t, s, cid, "2026-12-10")
	choiceRecipe(t, s, b)
	portionAt(t, s, b, 16, checkDay(10, 9))
	var ids []int64
	for h := 1; h <= 7; h++ {
		ids = append(ids, shotAt(t, s, checkDay(12, h)))
	}
	shotAt(t, s, checkDay(1, 9))                   // older than since
	closedBrew(t, s, checkDay(12, 20), brew.Flush) // flush
	if _, err := s.BeginBrew(context.Background(), checkDay(13, 9), Reported{}); err != nil {
		t.Fatal(err) // open brew
	}
	got := runCheck(t, s)
	wantKinds(t, got, "shots-unlinked")
	want := []int64{ids[6], ids[5], ids[4], ids[3], ids[2]} // newest first
	if !reflect.DeepEqual(got[0].ShotIDs, want) || got[0].MoreShots != 2 {
		t.Errorf("ShotIDs = %v more %d, want %v more 2", got[0].ShotIDs, got[0].MoreShots, want)
	}
}

func TestCheckOldUnlinkedShotNotListed(t *testing.T) {
	s, _ := openTemp(t)
	shotAt(t, s, checkDay(1, 9))
	wantKinds(t, runCheck(t, s))
}
