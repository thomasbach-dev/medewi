package store

import (
	"context"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/brew"
)

// exportBrews stores three shots linked by default to r1 (10:00, 10:20,
// 10:40), a flush and a shot that closed with no default set.
func exportBrews(t *testing.T) (s *Store, r1, r2 int64, linked [3]int64) {
	t.Helper()
	s, _, _, r1, r2 = linkSetup(t)
	ctx := context.Background()
	unlinked := shotAt(t, s, at10(5, 0))
	link(t, s, unlinked, "")
	if err := s.SetDefault(ctx, &r1); err != nil {
		t.Fatal(err)
	}
	for i, mm := range []int{0, 20, 40} {
		linked[i] = shotAt(t, s, at10(mm, 0))
		link(t, s, linked[i], "default")
	}
	closedBrew(t, s, at10(30, 0), brew.Flush)
	return s, r1, r2, linked
}

func tp(t time.Time) *time.Time { return &t }

func TestLinkedBrews(t *testing.T) {
	s, r1, _, linked := exportBrews(t)
	ctx := context.Background()

	all, err := s.LinkedBrews(ctx, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Fatalf("got %d brews, want the three linked ones: %+v", len(all), all)
	}
	for i, b := range all {
		if b.ID != linked[i] || b.RecipeID == nil || *b.RecipeID != r1 || b.VersionID == nil || b.VersionSeq != 1 {
			t.Errorf("brew %d = %+v, want id %d of recipe %d, version 1", i, b, linked[i], r1)
		}
	}

	one, err := s.LinkedBrews(ctx, tp(at10(20, 0)), tp(at10(20, 1)))
	if err != nil {
		t.Fatal(err)
	}
	if len(one) != 1 || one[0].ID != linked[1] {
		t.Errorf("from 10:20 until 10:20:01 = %+v, want exactly brew %d", one, linked[1])
	}
	if empty, err := s.LinkedBrews(ctx, tp(at10(20, 0)), tp(at10(20, 0))); err != nil || len(empty) != 0 {
		t.Errorf("from 10:20 until 10:20 = %+v, %v, want none (until is exclusive)", empty, err)
	}

	none, err := s.LinkedBrews(ctx, tp(at10(40, 1)), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(none) != 0 {
		t.Errorf("since 10:40:01 = %+v, want none", none)
	}
}

func TestLinkedBrewsMoved(t *testing.T) {
	s, _, r2, linked := exportBrews(t)
	ctx := context.Background()
	if err := s.MoveBrew(ctx, linked[1], &r2); err != nil {
		t.Fatal(err)
	}
	all, err := s.LinkedBrews(ctx, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, b := range all {
		if b.ID == linked[1] {
			n++
			if b.RecipeID == nil || *b.RecipeID != r2 || b.Link != "moved" {
				t.Errorf("moved brew = %+v, want recipe %d", b, r2)
			}
		}
	}
	if n != 1 || len(all) != 3 {
		t.Errorf("moved brew listed %d times among %d, want once among 3", n, len(all))
	}
}

func TestCountUnlinkedShots(t *testing.T) {
	s, _, _, linked := exportBrews(t)
	ctx := context.Background()
	count := func(since, until *time.Time) int {
		t.Helper()
		n, err := s.CountUnlinkedShots(ctx, since, until)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(nil, nil); n != 1 {
		t.Errorf("count = %d, want 1 (the flush does not count)", n)
	}
	if err := s.MoveBrew(ctx, linked[0], nil); err != nil {
		t.Fatal(err)
	}
	if n := count(nil, nil); n != 2 {
		t.Errorf("count after unlinking one = %d, want 2", n)
	}
	// The unlinked shots started at 10:00 and 10:05.
	if n := count(tp(at10(5, 1)), nil); n != 0 {
		t.Errorf("count since 10:05:01 = %d, want 0", n)
	}
	if n := count(tp(at10(5, 0)), tp(at10(5, 1))); n != 1 {
		t.Errorf("count from 10:05 until 10:05:01 = %d, want 1", n)
	}
	if n := count(tp(at10(5, 0)), tp(at10(5, 0))); n != 0 {
		t.Errorf("count from 10:05 until 10:05 = %d, want 0 (until is exclusive)", n)
	}
}
