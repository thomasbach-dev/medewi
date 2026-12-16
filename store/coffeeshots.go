package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/thomasbach-dev/medewi/brew"
)

// PreviousShot returns the newest shot of a coffee that started before
// the given time: kind "shot", closed, linked to a recipe of a batch of
// coffeeID. nil for none.
func (s *Store) PreviousShot(ctx context.Context, coffeeID int64, before time.Time) (*Brew, error) {
	b, err := scanBrew(s.db.QueryRowContext(ctx, brewSelect+`
	WHERE c.id = ? AND b.kind = ? AND b.ended_at IS NOT NULL AND b.started_at < ?
	ORDER BY b.started_at DESC, b.id DESC LIMIT 1`, coffeeID, string(brew.Shot), ts(before)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// CoffeeShots returns the closed brews linked to a recipe of a batch of
// coffeeID, newest first (by start), skipping offset and returning at most
// limit, and how many there are in all. Interrupted runs are among them;
// flushes are not (they belong to no recipe).
func (s *Store) CoffeeShots(ctx context.Context, coffeeID int64, offset, limit int) (shots []Brew, total int, err error) {
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM brews b
	JOIN recipe_versions v ON v.id = b.recipe_version_id
	JOIN recipes r ON r.id = v.recipe_id
	JOIN batches ba ON ba.id = r.batch_id
	WHERE ba.coffee_id = ? AND b.ended_at IS NOT NULL`, coffeeID).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, brewSelect+`
	WHERE c.id = ? AND b.ended_at IS NOT NULL
	ORDER BY b.started_at DESC, b.id DESC LIMIT ? OFFSET ?`, coffeeID, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		b, err := scanBrew(rows)
		if err != nil {
			return nil, 0, err
		}
		shots = append(shots, b)
	}
	return shots, total, rows.Err()
}

// OlderRecipeShot returns the brew before b in CoffeeShots' order that is
// linked to recipe recipeID: closed, started before b (or at the same time
// with a lower id). nil for none.
func (s *Store) OlderRecipeShot(ctx context.Context, recipeID int64, b Brew) (*Brew, error) {
	o, err := scanBrew(s.db.QueryRowContext(ctx, brewSelect+`
	WHERE r.id = ? AND b.ended_at IS NOT NULL AND (b.started_at < ? OR (b.started_at = ? AND b.id < ?))
	ORDER BY b.started_at DESC, b.id DESC LIMIT 1`, recipeID, ts(b.StartedAt), ts(b.StartedAt), b.ID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &o, nil
}

// Coffee returns the coffee id, or ErrNotFound.
func (s *Store) Coffee(ctx context.Context, id int64) (Coffee, error) {
	all, err := s.Coffees(ctx)
	if err != nil {
		return Coffee{}, err
	}
	for _, c := range all {
		if c.ID == id {
			return c, nil
		}
	}
	return Coffee{}, ErrNotFound
}
