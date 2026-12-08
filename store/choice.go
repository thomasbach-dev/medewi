package store

import (
	"context"
	"database/sql"
	"time"
)

// NextHolds is how long a tapped next recipe stays chosen.
const NextHolds = 30 * time.Minute

// Choice is the default recipe and the next recipe: the one row of the
// choice table.
type Choice struct {
	DefaultRecipeID *int64
	NextRecipeID    *int64
	NextSetAt       *time.Time
}

// NextUntil is NextSetAt + NextHolds; nil without a next.
func (c Choice) NextUntil() *time.Time {
	if c.NextSetAt == nil {
		return nil
	}
	t := c.NextSetAt.Add(NextHolds)
	return &t
}

// Choice returns the default and the next recipe. A next that ran out
// before now is left out; reading never writes.
func (s *Store) Choice(ctx context.Context, now time.Time) (Choice, error) {
	var def, next sql.NullInt64
	var setAt sql.NullString
	if err := s.db.QueryRowContext(ctx,
		`SELECT default_recipe_id, next_recipe_id, next_set_at FROM choice WHERE id = 1`,
	).Scan(&def, &next, &setAt); err != nil {
		return Choice{}, err
	}
	var c Choice
	if def.Valid {
		c.DefaultRecipeID = &def.Int64
	}
	at, err := parseNullTS(setAt)
	if err != nil {
		return Choice{}, err
	}
	if next.Valid && at != nil {
		c.NextRecipeID = &next.Int64
		c.NextSetAt = at
		if c.NextUntil().Before(now) {
			c.NextRecipeID, c.NextSetAt = nil, nil
		}
	}
	return c, nil
}

// SetDefault makes recipeID the default recipe; nil clears it. An unknown
// recipe gives ErrNotFound, a recipe of a finished batch ErrConflict.
func (s *Store) SetDefault(ctx context.Context, recipeID *int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if recipeID != nil {
		if err := recipeOpen(ctx, tx, *recipeID); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE choice SET default_recipe_id = ? WHERE id = 1`, recipeID); err != nil {
		return err
	}
	return tx.Commit()
}

// SetNext makes recipeID the next recipe, tapped at at; nil clears it. An
// unknown recipe gives ErrNotFound, a recipe of a finished batch
// ErrConflict.
func (s *Store) SetNext(ctx context.Context, recipeID *int64, at time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var setAt any // NULL when clearing
	if recipeID != nil {
		if err := recipeOpen(ctx, tx, *recipeID); err != nil {
			return err
		}
		setAt = ts(at)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE choice SET next_recipe_id = ?, next_set_at = ? WHERE id = 1`,
		recipeID, setAt); err != nil {
		return err
	}
	return tx.Commit()
}

// recipeOpen returns ErrNotFound for an unknown recipe and ErrConflict when
// its batch is finished.
func recipeOpen(ctx context.Context, q queryRower, recipeID int64) error {
	var batchID int64
	err := q.QueryRowContext(ctx, `SELECT batch_id FROM recipes WHERE id = ?`, recipeID).Scan(&batchID)
	if err == sql.ErrNoRows {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	return batchOpen(ctx, q, batchID)
}

// Cleared says what finishing a batch took away.
type Cleared struct{ Default, Next bool }
