package store

import (
	"context"
	"testing"
)

func TestPreviousShot(t *testing.T) {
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
