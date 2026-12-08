package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/thomasbach-dev/medewi/brew"
)

// LinkBrew links a closed brew: to the next recipe if one was set at or
// before the brew's start, no more than NextHolds before it, and its batch
// is open; else to the default if its batch is open; else to nothing. The
// version is the recipe's version that was current at the brew's start. A
// next that was used is cleared. It returns how the brew was linked ("" for
// not at all). Linking a brew that has a link or a version changes nothing.
//
// An unknown brew gives ErrNotFound, an open one ErrConflict. LinkBrew does
// not look at the kind: the caller decides which brews to link.
func (s *Store) LinkBrew(ctx context.Context, brewID int64) (link string, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	var started string
	var ended sql.NullString
	var version sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT started_at, ended_at, link, recipe_version_id FROM brews WHERE id = ?`,
		brewID).Scan(&started, &ended, &link, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if !ended.Valid {
		return "", ErrConflict
	}
	if link != "" || version.Valid {
		return link, nil
	}
	start, err := time.Parse(time.RFC3339Nano, started)
	if err != nil {
		return "", err
	}

	var def, next sql.NullInt64
	var setAt sql.NullString
	if err := tx.QueryRowContext(ctx,
		`SELECT default_recipe_id, next_recipe_id, next_set_at FROM choice WHERE id = 1`,
	).Scan(&def, &next, &setAt); err != nil {
		return "", err
	}
	tapped, err := parseNullTS(setAt)
	if err != nil {
		return "", err
	}
	if next.Valid && tapped != nil && !start.Before(*tapped) && !start.After(tapped.Add(NextHolds)) {
		v, ok, err := openVersionAt(ctx, tx, next.Int64, started)
		if err != nil {
			return "", err
		}
		if ok {
			if _, err := tx.ExecContext(ctx,
				`UPDATE choice SET next_recipe_id = NULL, next_set_at = NULL WHERE id = 1`); err != nil {
				return "", err
			}
			return "next", setLink(ctx, tx, brewID, "next", v)
		}
	}
	if def.Valid {
		v, ok, err := openVersionAt(ctx, tx, def.Int64, started)
		if err != nil {
			return "", err
		}
		if ok {
			return "default", setLink(ctx, tx, brewID, "default", v)
		}
	}
	return "", nil
}

// openVersionAt returns the recipe's version current at started (stored
// ts() text): the highest seq not created after it. ok is false when the
// recipe's batch is finished or the recipe has no such version.
func openVersionAt(ctx context.Context, tx *sql.Tx, recipeID int64, started string) (id int64, ok bool, err error) {
	err = tx.QueryRowContext(ctx, `SELECT v.id FROM recipe_versions v
		JOIN recipes r ON r.id = v.recipe_id
		JOIN batches b ON b.id = r.batch_id
		WHERE v.recipe_id = ? AND b.finished_at IS NULL AND v.created_at <= ?
		ORDER BY v.seq DESC LIMIT 1`, recipeID, started).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return id, err == nil, err
}

// setLink writes the brew's link and version and commits tx.
func setLink(ctx context.Context, tx *sql.Tx, brewID int64, link string, versionID any) error {
	if _, err := tx.ExecContext(ctx, `UPDATE brews SET link = ?, recipe_version_id = ? WHERE id = ?`,
		link, versionID, brewID); err != nil {
		return err
	}
	return tx.Commit()
}

// MoveBrew links the brew to recipeID's version that was current at the
// brew's start (its first version if the recipe is younger), sets link
// "moved" and clears the suggestion. nil unlinks: no version, link "moved".
//
// An unknown brew gives ErrNotFound, an unknown recipe "recipe_id:"
// ErrNotFound; a flush or an open brew gives ErrConflict. A recipe of a
// finished batch is allowed.
func (s *Store) MoveBrew(ctx context.Context, brewID int64, recipeID *int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var started string
	var ended, kind sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT started_at, ended_at, kind FROM brews WHERE id = ?`, brewID).
		Scan(&started, &ended, &kind)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if !ended.Valid || kind.String == string(brew.Flush) {
		return ErrConflict
	}
	var version any // NULL when unlinking
	if recipeID != nil {
		var one int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM recipes WHERE id = ?`, *recipeID).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("recipe_id: %w", ErrNotFound)
		}
		if err != nil {
			return err
		}
		var id int64
		err = tx.QueryRowContext(ctx, `SELECT id FROM recipe_versions WHERE recipe_id = ? AND created_at <= ?
			ORDER BY seq DESC LIMIT 1`, *recipeID, started).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) { // the recipe is younger than the brew
			err = tx.QueryRowContext(ctx, `SELECT id FROM recipe_versions WHERE recipe_id = ?
				ORDER BY seq LIMIT 1`, *recipeID).Scan(&id)
		}
		if err != nil {
			return err
		}
		version = id
	}
	if _, err := tx.ExecContext(ctx, `UPDATE brews SET suggested_recipe_id = NULL WHERE id = ?`, brewID); err != nil {
		return err
	}
	return setLink(ctx, tx, brewID, "moved", version)
}

// SetBrewWeights replaces the brew's grams in and out; nil clears one. An
// unknown brew gives ErrNotFound. Checking the range is the caller's job.
func (s *Store) SetBrewWeights(ctx context.Context, brewID int64, gramsIn, gramsOut *float64) error {
	return s.updateBrew(ctx, brewID, `UPDATE brews SET grams_in_g = ?, grams_out_g = ? WHERE id = ?`,
		gramsIn, gramsOut)
}

// DropSuggestion clears the brew's suggested recipe. An unknown brew gives
// ErrNotFound.
func (s *Store) DropSuggestion(ctx context.Context, brewID int64) error {
	return s.updateBrew(ctx, brewID, `UPDATE brews SET suggested_recipe_id = NULL WHERE id = ?`)
}

// updateBrew runs q with args and then brewID in one transaction; zero
// changed rows is ErrNotFound.
func (s *Store) updateBrew(ctx context.Context, brewID int64, q string, args ...any) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, q, append(args, brewID)...)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}
