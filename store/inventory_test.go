package store

import (
	"context"
	"errors"
	"testing"
)

func dp(s string) *Date { d := Date(s); return &d }

func TestRoasters(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	got, err := s.Roasters(ctx)
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("empty Roasters = %#v, %v", got, err)
	}
	id, err := s.AddRoaster(ctx, Roaster{Name: "Roaster One", Location: "Sampletown", Website: "https://roaster.example"})
	if err != nil {
		t.Fatal(err)
	}
	got, err = s.Roasters(ctx)
	if err != nil || len(got) != 1 {
		t.Fatalf("Roasters = %#v, %v", got, err)
	}
	want := Roaster{ID: id, Name: "Roaster One", Location: "Sampletown", Website: "https://roaster.example"}
	if got[0] != want {
		t.Errorf("got %+v, want %+v", got[0], want)
	}
	if _, err := s.AddRoaster(ctx, Roaster{Name: "roaster one"}); !errors.Is(err, ErrConflict) {
		t.Errorf("duplicate name: %v, want ErrConflict", err)
	}
	if err := s.UpdateRoaster(ctx, Roaster{ID: 99, Name: "x"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("update unknown: %v, want ErrNotFound", err)
	}
	upd := Roaster{ID: id, Name: "Roaster Two", Location: "Otherton", Website: "https://two.example", Notes: "n"}
	if err := s.UpdateRoaster(ctx, upd); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Roasters(ctx)
	if got[0] != upd {
		t.Errorf("after update %+v, want %+v", got[0], upd)
	}
}

func TestCoffees(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	got, err := s.Coffees(ctx)
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("empty Coffees = %#v, %v", got, err)
	}
	rid, err := s.AddRoaster(ctx, Roaster{Name: "Roaster One"})
	if err != nil {
		t.Fatal(err)
	}
	c := Coffee{Name: "medium roast A", RoasterID: &rid, RoastedOn: dp("2026-11-03"), FirstFrozenOn: dp("2026-11-24")}
	id, err := s.AddCoffee(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	got, err = s.Coffees(ctx)
	if err != nil || len(got) != 1 {
		t.Fatalf("Coffees = %#v, %v", got, err)
	}
	if got[0].ID != id || got[0].RoasterName != "Roaster One" {
		t.Errorf("got %+v", got[0])
	}
	if a := got[0].AgeAtFreezingDays(); a == nil || *a != 21 {
		t.Errorf("AgeAtFreezingDays = %v, want 21", a)
	}

	id2, err := s.AddCoffee(ctx, Coffee{Name: "dark roast B", RoastedOn: dp("2026-11-03")})
	if err != nil {
		t.Fatal(err)
	}
	got, _ = s.Coffees(ctx)
	if len(got) != 2 || got[0].ID != id2 {
		t.Fatalf("not newest first: %+v", got)
	}
	if got[0].AgeAtFreezingDays() != nil || got[0].RoasterName != "" || got[0].RoasterID != nil {
		t.Errorf("coffee without freezing/roaster: %+v", got[0])
	}

	if _, err := s.AddCoffee(ctx, Coffee{Name: "MEDIUM roast a", RoasterID: &rid}); !errors.Is(err, ErrConflict) {
		t.Errorf("same name and roaster: %v, want ErrConflict", err)
	}
	if _, err := s.AddCoffee(ctx, Coffee{Name: "medium roast A"}); err != nil {
		t.Errorf("same name, no roaster: %v", err)
	}
	if _, err := s.AddCoffee(ctx, Coffee{Name: "medium roast A"}); !errors.Is(err, ErrConflict) {
		t.Errorf("same name, no roaster again: %v, want ErrConflict", err)
	}
	bad := int64(99)
	if _, err := s.AddCoffee(ctx, Coffee{Name: "x", RoasterID: &bad}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown roaster: %v, want ErrNotFound", err)
	}
	if err := s.UpdateCoffee(ctx, Coffee{ID: 99, Name: "x"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("update unknown: %v, want ErrNotFound", err)
	}

	if err := s.UpdateCoffee(ctx, Coffee{ID: id, Name: "medium roast A2", Notes: "n"}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Coffees(ctx)
	for _, g := range got {
		if g.ID == id && (g.RoasterName != "" || g.RoasterID != nil || g.Name != "medium roast A2" ||
			g.Notes != "n" || g.RoastedOn != nil || g.FirstFrozenOn != nil) {
			t.Errorf("after update: %+v", g)
		}
	}
}

func TestDrinks(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	got, err := s.Drinks(ctx)
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("empty Drinks = %#v, %v", got, err)
	}
	if _, err := s.AddDrink(ctx, "espresso"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddDrink(ctx, "cappuccino"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddDrink(ctx, "Espresso"); !errors.Is(err, ErrConflict) {
		t.Errorf("duplicate: %v, want ErrConflict", err)
	}
	if err := s.RenameDrink(ctx, 1, "ristretto"); err != nil {
		t.Fatal(err)
	}
	if err := s.RenameDrink(ctx, 1, "cappuccino"); !errors.Is(err, ErrConflict) {
		t.Errorf("rename to existing: %v, want ErrConflict", err)
	}
	if err := s.RenameDrink(ctx, 99, "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("rename unknown: %v, want ErrNotFound", err)
	}
	got, _ = s.Drinks(ctx)
	if len(got) != 2 || got[0] != (Drink{1, "ristretto"}) || got[1] != (Drink{2, "cappuccino"}) {
		t.Errorf("Drinks = %+v", got)
	}
}
