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
// next that was used is cleared. When the brew's reported profile or setpoint
// differ from the linked version and exactly one other open recipe fits them
// (Suggest), that recipe is stored as the brew's suggestion; the brew is not
// moved. It returns how the brew was linked ("" for
// not at all).
//
// A brew is linked once: LinkBrew stores at, when the link is decided, in
// the brew's link_checked_at, linked or not. A brew that has that mark, a
// link or a version returns its stored link and changes nothing (a brew
// moved by hand before it was examined gets no mark). at plays no part in
// the rule: the next's window is measured from the brew's start.
//
// An unknown brew gives ErrNotFound, an open one ErrConflict. LinkBrew does
// not look at the kind: the caller decides which brews to link.
func (s *Store) LinkBrew(ctx context.Context, brewID int64, at time.Time) (link string, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	var started string
	var ended, checked sql.NullString
	var version, repProfile sql.NullInt64
	var repSetpoint sql.NullFloat64
	var rep Reported
	err = tx.QueryRowContext(ctx, `SELECT started_at, ended_at, link, recipe_version_id, link_checked_at,
		reported_label, reported_setpoint_c, reported_profile_id
		FROM brews WHERE id = ?`, brewID).Scan(&started, &ended, &link, &version, &checked,
		&rep.Label, &repSetpoint, &repProfile)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if !ended.Valid {
		return "", ErrConflict
	}
	if checked.Valid || link != "" || version.Valid {
		return link, nil
	}
	link, chosen, err := chooseLink(ctx, tx, started)
	if err != nil {
		return "", err
	}
	rep.SetpointC, rep.ProfileID = nf(repSetpoint), ni(repProfile)
	var suggested *int64
	if chosen != nil {
		if suggested, err = suggestFor(ctx, tx, rep, *chosen); err != nil {
			return "", err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE brews SET link = ?, recipe_version_id = ?, link_checked_at = ?,
		suggested_recipe_id = ? WHERE id = ?`, link, chosen, ts(at), suggested, brewID); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return link, nil
}

// chooseLink applies LinkBrew's rule to a brew that started at started
// (stored ts() text). It clears a next that it uses and returns the link
// and the version (nil for none).
func chooseLink(ctx context.Context, tx *sql.Tx, started string) (link string, version *int64, err error) {
	start, err := time.Parse(time.RFC3339Nano, started)
	if err != nil {
		return "", nil, err
	}
	var def, next sql.NullInt64
	var setAt sql.NullString
	if err := tx.QueryRowContext(ctx,
		`SELECT default_recipe_id, next_recipe_id, next_set_at FROM choice WHERE id = 1`,
	).Scan(&def, &next, &setAt); err != nil {
		return "", nil, err
	}
	tapped, err := parseNullTS(setAt)
	if err != nil {
		return "", nil, err
	}
	if next.Valid && tapped != nil && !start.Before(*tapped) && !start.After(tapped.Add(NextHolds)) {
		v, err := openVersionAt(ctx, tx, next.Int64, started)
		if err != nil {
			return "", nil, err
		}
		if v != nil {
			if _, err := tx.ExecContext(ctx,
				`UPDATE choice SET next_recipe_id = NULL, next_set_at = NULL WHERE id = 1`); err != nil {
				return "", nil, err
			}
			return "next", v, nil
		}
	}
	if def.Valid {
		v, err := openVersionAt(ctx, tx, def.Int64, started)
		if err != nil {
			return "", nil, err
		}
		if v != nil {
			return "default", v, nil
		}
	}
	return "", nil, nil
}

// suggestFor compares rep with the linked version. When it deviates, it
// returns the one other recipe of an open batch whose current version fits
// rep (see Suggest); else nil.
func suggestFor(ctx context.Context, tx *sql.Tx, rep Reported, versionID int64) (*int64, error) {
	linked, err := scanVersion(tx.QueryRowContext(ctx, versionSelect+` WHERE v.id = ?`, versionID))
	if err != nil {
		return nil, err
	}
	if !Compare(rep, linked).Any() {
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT r.id, v.id FROM recipe_versions v
		JOIN recipes r ON r.id = v.recipe_id
		JOIN batches b ON b.id = r.batch_id
		WHERE b.finished_at IS NULL
		AND r.id <> (SELECT recipe_id FROM recipe_versions WHERE id = ?)
		AND v.seq = (SELECT MAX(seq) FROM recipe_versions WHERE recipe_id = r.id)`, versionID)
	if err != nil {
		return nil, err
	}
	var candidates []Recipe
	var current []int64
	for rows.Next() {
		var c Recipe
		var v int64
		if err := rows.Scan(&c.ID, &v); err != nil {
			_ = rows.Close()
			return nil, err
		}
		candidates, current = append(candidates, c), append(current, v)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, v := range current {
		if candidates[i].Current, err = scanVersion(tx.QueryRowContext(ctx, versionSelect+` WHERE v.id = ?`, v)); err != nil {
			return nil, err
		}
	}
	id, ok := Suggest(rep, candidates)
	if !ok {
		return nil, nil
	}
	return &id, nil
}

// openVersionAt returns the recipe's version current at started (stored
// ts() text): the highest seq not created after it. It is nil when the
// recipe's batch is finished or the recipe has no such version.
func openVersionAt(ctx context.Context, tx *sql.Tx, recipeID int64, started string) (*int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT v.id FROM recipe_versions v
		JOIN recipes r ON r.id = v.recipe_id
		JOIN batches b ON b.id = r.batch_id
		WHERE v.recipe_id = ? AND b.finished_at IS NULL AND v.created_at <= ?
		ORDER BY v.seq DESC LIMIT 1`, recipeID, started).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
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
	if _, err := tx.ExecContext(ctx, `UPDATE brews SET link = 'moved', recipe_version_id = ?,
		suggested_recipe_id = NULL WHERE id = ?`, version, brewID); err != nil {
		return err
	}
	return tx.Commit()
}

// SetBrewWeights replaces the brew's grams in and out; nil clears one. An
// unknown brew gives ErrNotFound; a flush or an open brew gives
// ErrConflict, as in MoveBrew. Checking the range is the caller's job.
func (s *Store) SetBrewWeights(ctx context.Context, brewID int64, gramsIn, gramsOut *float64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var ended, kind sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT ended_at, kind FROM brews WHERE id = ?`, brewID).Scan(&ended, &kind)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if !ended.Valid || kind.String == string(brew.Flush) {
		return ErrConflict
	}
	if _, err := tx.ExecContext(ctx, `UPDATE brews SET grams_in_g = ?, grams_out_g = ? WHERE id = ?`,
		gramsIn, gramsOut, brewID); err != nil {
		return err
	}
	return tx.Commit()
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
