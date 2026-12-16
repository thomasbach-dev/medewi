package store

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/thomasbach-dev/medewi/brew"
)

// shotSet is the data of TestPreviousShot and TestCoffeeShots: coffee c1
// with two batches and two drinks, coffee c2; the shots A and D (c1, drink
// 1), C (c1, drink 2, interrupted) and B (c2), and one open brew.
type shotSet struct {
	s          *Store
	c1, c2     int64
	a, b, c, d int64
}

func newShotSet(t *testing.T) shotSet {
	t.Helper()
	ctx := context.Background()
	s, _ := openTemp(t)
	c1, c2 := addTestCoffee(t, s, "medium roast A"), addTestCoffee(t, s, "dark roast B")
	b1, b2, b3 := portioned(t, s, c1), portioned(t, s, c1), portioned(t, s, c2)
	r11 := choiceRecipe(t, s, b1) // batch 1, drink 1
	r22 := choiceRecipe(t, s, b2) // batch 2, drink 2
	r21 := choiceRecipe(t, s, b2) // batch 2, drink 1 (another drink row, same coffee)
	r3 := choiceRecipe(t, s, b3)

	move := func(id, recipe int64) {
		t.Helper()
		if err := s.MoveBrew(ctx, id, &recipe); err != nil {
			t.Fatal(err)
		}
	}
	a := shotAt(t, s, at10(1, 0))
	move(a, r11)
	b := shotAt(t, s, at10(2, 0))
	move(b, r3)
	c := closedBrew(t, s, at10(3, 0), "truncated-lost")
	move(c, r22)
	d := shotAt(t, s, at10(4, 0))
	move(d, r21)
	if _, err := s.BeginBrew(ctx, at10(5, 0), Reported{}); err != nil {
		t.Fatal(err)
	}

	return shotSet{s: s, c1: c1, c2: c2, a: a, b: b, c: c, d: d}
}

func TestPreviousShot(t *testing.T) {
	x := newShotSet(t)
	s, c1, c2, a, b, d := x.s, x.c1, x.c2, x.a, x.b, x.d
	ctx := context.Background()
	got := func(coffee int64, before int) *Brew {
		t.Helper()
		p, err := s.PreviousShot(ctx, coffee, at10(before, 0))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := got(c1, 4); p == nil || p.ID != a {
		t.Errorf("before D: %v, want A (%d)", p, a)
	}
	if p := got(c1, 1); p != nil {
		t.Errorf("before A: %v, want nil", p)
	}
	if p := got(c2, 9); p == nil || p.ID != b {
		t.Errorf("coffee 2: %v, want B (%d)", p, b)
	}
	if p := got(c1, 59); p == nil || p.ID != d {
		t.Errorf("late: %v, want D (%d); the open brew is never returned", p, d)
	}
}

func TestCoffeeShots(t *testing.T) {
	ctx := context.Background()
	x := newShotSet(t)
	closedBrew(t, x.s, at10(6, 0), brew.Flush)
	ids := func(coffee int64, offset, limit int) ([]int64, int) {
		t.Helper()
		got, total, err := x.s.CoffeeShots(ctx, coffee, offset, limit)
		if err != nil {
			t.Fatal(err)
		}
		var out []int64
		for _, b := range got {
			out = append(out, b.ID)
		}
		return out, total
	}
	if got, total := ids(x.c1, 0, 50); total != 3 || !slices.Equal(got, []int64{x.d, x.c, x.a}) {
		t.Errorf("coffee 1: %v of %d, want D, C, A of 3", got, total)
	}
	if got, total := ids(x.c1, 1, 1); total != 3 || !slices.Equal(got, []int64{x.c}) {
		t.Errorf("offset 1, limit 1: %v of %d, want C of 3", got, total)
	}
	if got, total := ids(x.c2, 0, 50); total != 1 || !slices.Equal(got, []int64{x.b}) {
		t.Errorf("coffee 2: %v of %d, want B of 1", got, total)
	}
	if got, total := ids(999, 0, 50); total != 0 || len(got) != 0 {
		t.Errorf("unknown coffee: %v of %d", got, total)
	}
}

func TestCoffee(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	id := addTestCoffee(t, s, "medium roast A")
	if c, err := s.Coffee(ctx, id); err != nil || c.Name != "medium roast A" {
		t.Errorf("Coffee = %+v, %v", c, err)
	}
	if _, err := s.Coffee(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown: %v, want ErrNotFound", err)
	}
}

func TestOlderRecipeShot(t *testing.T) {
	ctx := context.Background()
	x := newShotSet(t)
	recipeOf := func(id int64) int64 {
		t.Helper()
		b, err := x.s.Brew(ctx, id)
		if err != nil || b.RecipeID == nil {
			t.Fatalf("brew %d: %+v, %v", id, b, err)
		}
		return *b.RecipeID
	}
	r11, r22 := recipeOf(x.a), recipeOf(x.c)
	e := shotAt(t, x.s, at10(6, 0))
	f := closedBrew(t, x.s, at10(7, 0), "truncated-lost")
	for id, r := range map[int64]int64{e: r11, f: r22} {
		if err := x.s.MoveBrew(ctx, id, &r); err != nil {
			t.Fatal(err)
		}
	}
	closedBrew(t, x.s, at10(5, 30), brew.Flush)
	got := func(recipe, of int64) int64 {
		t.Helper()
		b, err := x.s.Brew(ctx, of)
		if err != nil {
			t.Fatal(err)
		}
		o, err := x.s.OlderRecipeShot(ctx, recipe, b)
		if err != nil {
			t.Fatal(err)
		}
		if o == nil {
			return 0
		}
		return o.ID
	}
	if g := got(r11, e); g != x.a {
		t.Errorf("before E: %d, want A (%d); D is another recipe", g, x.a)
	}
	if g := got(r11, x.a); g != 0 {
		t.Errorf("before A: %d, want none", g)
	}
	if g := got(r22, f); g != x.c {
		t.Errorf("before F: %d, want C (%d), interrupted runs count", g, x.c)
	}
}
