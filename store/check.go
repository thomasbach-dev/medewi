package store

import (
	"context"
	"fmt"
	"time"
)

// Problem is one thing CheckInventory finds not in order. Its fields are
// those of apijson.Problem (the daemon converts).
type Problem struct {
	Kind       string
	CoffeeID   *int64
	CoffeeName string
	BatchID    *int64
	RecipeID   *int64 // the batch's only recipe, if exactly one
	ShotIDs    []int64
	MoreShots  int
	Reason     string
}

const (
	checkMaxShots   = 5
	checkOpenedDays = 14 // a batch may stay unportioned this long
)

// CheckInventory lists what is not in order in the inventory: coffees with
// no batch ever, open batches (no doses left, unportioned for over 14
// days, no recipe; a batch gets the first rule that applies, in that
// order) and closed non-flush shots that started at or after
// since and carry no recipe. Finished batches and older shots never
// count; there is one Problem per batch or coffee, and no shot is named
// twice. The list is never nil.
func (s *Store) CheckInventory(ctx context.Context, since, now time.Time) ([]Problem, error) {
	out := []Problem{}

	rows, err := s.db.QueryContext(ctx, `SELECT id, name FROM coffees
		WHERE NOT EXISTS (SELECT 1 FROM batches WHERE coffee_id = coffees.id) ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			_ = rows.Close()
			return nil, err
		}
		out = append(out, Problem{
			Kind: "coffee-no-batch", CoffeeID: &id, CoffeeName: name,
			Reason: "no batch yet: you cannot brew it before a batch is opened",
		})
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	unlinked, err := s.unlinkedShots(ctx, since)
	if err != nil {
		return nil, err
	}
	named := map[int64]bool{}

	batches, err := s.Batches(ctx, false)
	if err != nil {
		return nil, err
	}
	// Batches lists newest id first; report oldest first.
	for i := len(batches) - 1; i >= 0; i-- {
		b := batches[i]
		p := Problem{CoffeeID: &b.CoffeeID, CoffeeName: b.CoffeeName, BatchID: &b.ID}
		var recipes []int64
		rrows, err := s.db.QueryContext(ctx, `SELECT id FROM recipes WHERE batch_id = ? ORDER BY id`, b.ID)
		if err != nil {
			return nil, err
		}
		for rrows.Next() {
			var id int64
			if err := rrows.Scan(&id); err != nil {
				_ = rrows.Close()
				return nil, err
			}
			recipes = append(recipes, id)
		}
		if err := rrows.Close(); err != nil {
			return nil, err
		}
		if err := rrows.Err(); err != nil {
			return nil, err
		}
		if len(recipes) == 1 {
			p.RecipeID = &recipes[0]
		}

		switch left := b.DosesLeft(); {
		case left != nil && *left <= 0:
			p.Kind = "batch-no-doses"
			p.Reason = fmt.Sprintf("%d doses left", *left)
			// Linking a shot from before the portioning leaves the dose
			// count as it is (only shots from the portioning on count).
			// The shots are offered only when one recipe is the obvious
			// target, and only those from the batch's own time (from
			// the day it was opened).
			var ids []int64
			// UTC midnight: a shot just after local midnight may fall to rule 5, harmless.
			opened, perr := time.Parse(dateLayout, string(b.OpenedOn))
			for _, u := range unlinked {
				if len(recipes) == 1 && perr == nil && !named[u.id] && b.PortionedAt != nil &&
					!u.at.Before(opened) && u.at.Before(*b.PortionedAt) {
					ids = append(ids, u.id)
					named[u.id] = true
				}
			}
			p.ShotIDs, p.MoreShots = capShots(ids)
		case b.PortionedAt == nil && b.OpenedOn < Date(now.UTC().AddDate(0, 0, -checkOpenedDays).Format(dateLayout)):
			p.Kind = "batch-unportioned"
			p.Reason = fmt.Sprintf("opened on %s and still not portioned", b.OpenedOn)
		case len(recipes) == 0:
			p.Kind = "batch-no-recipe"
			p.Reason = "open batch without a recipe"
		default:
			continue
		}
		out = append(out, p)
	}

	var rest []int64
	for _, u := range unlinked {
		if !named[u.id] {
			rest = append(rest, u.id)
		}
	}
	if len(rest) > 0 {
		p := Problem{Kind: "shots-unlinked", Reason: fmt.Sprintf("%d shots without a recipe", len(rest))}
		p.ShotIDs, p.MoreShots = capShots(rest)
		out = append(out, p)
	}
	return out, nil
}

// capShots keeps the first five ids (they come newest first) and counts
// the rest.
func capShots(ids []int64) (kept []int64, more int) {
	if len(ids) <= checkMaxShots {
		return ids, 0
	}
	return ids[:checkMaxShots], len(ids) - checkMaxShots
}

type unlinkedShot struct {
	id int64
	at time.Time
}

// unlinkedShots are the closed shots that started at or after since and
// are linked to no recipe, newest first. Flushes, truncated and open
// brews are not shots.
func (s *Store) unlinkedShots(ctx context.Context, since time.Time) ([]unlinkedShot, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, started_at FROM brews
		WHERE kind = 'shot' AND ended_at IS NOT NULL AND recipe_version_id IS NULL AND started_at >= ?
		ORDER BY started_at DESC, id DESC`, ts(since))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []unlinkedShot
	for rows.Next() {
		var u unlinkedShot
		var at string
		if err := rows.Scan(&u.id, &at); err != nil {
			return nil, err
		}
		if u.at, err = time.Parse(time.RFC3339Nano, at); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}
