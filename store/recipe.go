package store

import (
	"context"
	"database/sql"
	"time"
)

// RecipeVersion is one fixed version of a recipe; a version is never
// changed or deleted, a change is a new version.
type RecipeVersion struct {
	ID           int64
	Seq          int // 1 for the first version
	CreatedAt    time.Time
	TemperatureC float64
	Grind        string
	TargetOutG   float64
	Dose         string // the machine dose's name; "" when not given
	DoseVolumeML *float64
	Note         string
	ProfileID    *int64 // nil for a version from before profiles
	// ProfileName and ProfileLabel are the profile's, read with the version;
	// "" without a profile. They are ignored when storing.
	ProfileName, ProfileLabel string
}

// Recipe is the recipe of one drink from one batch, with its newest version.
type Recipe struct {
	ID, BatchID, DrinkID  int64
	CoffeeID              int64 // the batch's
	CoffeeName, DrinkName string
	GramsIn               *float64 // the batch's
	DosesLeft             *int     // the batch's
	BatchFinished         bool
	CreatedAt             time.Time
	// Description is one line in the barista's words; "" when not given.
	// It is not part of a version: see SetRecipeDescription.
	Description string
	Current     RecipeVersion
}

// Ratio is Current.TargetOutG / GramsIn; nil without grams in.
func (r Recipe) Ratio() *float64 {
	if r.GramsIn == nil || *r.GramsIn == 0 {
		return nil
	}
	x := r.Current.TargetOutG / *r.GramsIn
	return &x
}

// AddRecipe stores a recipe of drinkID from batchID and its version 1 in one
// transaction and returns the recipe's id. ID, Seq and CreatedAt of v are
// ignored. A second recipe for the pair, or a finished batch, is
// ErrConflict; an unknown batch, drink or profile is ErrNotFound.
func (s *Store) AddRecipe(ctx context.Context, batchID, drinkID int64, v RecipeVersion, at time.Time) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := batchOpen(ctx, tx, batchID); err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO recipes (batch_id, drink_id, created_at) VALUES (?, ?, ?)`,
		batchID, drinkID, ts(at))
	if err != nil {
		return 0, constraintErr(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if _, err := insertVersion(ctx, tx, id, v, at); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// AddRecipeVersion appends v as the recipe's next version and returns it as
// stored. ID, Seq and CreatedAt of v are ignored. A finished batch is
// ErrConflict; an unknown recipe or profile is ErrNotFound.
func (s *Store) AddRecipeVersion(ctx context.Context, recipeID int64, v RecipeVersion, at time.Time) (RecipeVersion, error) {
	return s.addVersion(ctx, recipeID, nil, v, at)
}

// AddRecipeVersionIf is AddRecipeVersion on top of version baseSeq: when
// the recipe's newest version has another number, nothing is stored and
// the error is ErrStale. A finished batch is ErrConflict whatever baseSeq.
func (s *Store) AddRecipeVersionIf(ctx context.Context, recipeID int64, baseSeq int, v RecipeVersion, at time.Time) (RecipeVersion, error) {
	return s.addVersion(ctx, recipeID, &baseSeq, v, at)
}

// SetRecipeDescription replaces the recipe's description; "" clears it. It
// works on a recipe of a finished batch too. An unknown recipe is
// ErrNotFound.
func (s *Store) SetRecipeDescription(ctx context.Context, recipeID int64, text string) error {
	return s.updateOne(ctx, `UPDATE recipes SET description = ? WHERE id = ?`, text, recipeID)
}

func (s *Store) addVersion(ctx context.Context, recipeID int64, baseSeq *int, v RecipeVersion, at time.Time) (RecipeVersion, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return RecipeVersion{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var batchID int64
	err = tx.QueryRowContext(ctx, `SELECT batch_id FROM recipes WHERE id = ?`, recipeID).Scan(&batchID)
	if err == sql.ErrNoRows {
		return RecipeVersion{}, ErrNotFound
	}
	if err != nil {
		return RecipeVersion{}, err
	}
	if err := batchOpen(ctx, tx, batchID); err != nil {
		return RecipeVersion{}, err
	}
	if baseSeq != nil {
		var newest int
		if err := tx.QueryRowContext(ctx,
			`SELECT COALESCE(MAX(seq), 0) FROM recipe_versions WHERE recipe_id = ?`, recipeID).Scan(&newest); err != nil {
			return RecipeVersion{}, err
		}
		if newest != *baseSeq {
			return RecipeVersion{}, ErrStale
		}
	}
	out, err := insertVersion(ctx, tx, recipeID, v, at)
	if err != nil {
		return RecipeVersion{}, err
	}
	return out, tx.Commit()
}

// batchOpen returns ErrNotFound for an unknown batch and ErrConflict for a
// finished one.
func batchOpen(ctx context.Context, q queryRower, id int64) error {
	var finished sql.NullString
	err := q.QueryRowContext(ctx, `SELECT finished_at FROM batches WHERE id = ?`, id).Scan(&finished)
	if err == sql.ErrNoRows {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if finished.Valid {
		return ErrConflict
	}
	return nil
}

// insertVersion stores v as the next version of the recipe; the sequence
// number is taken in the caller's transaction.
func insertVersion(ctx context.Context, tx *sql.Tx, recipeID int64, v RecipeVersion, at time.Time) (RecipeVersion, error) {
	var seq int
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(seq), 0) + 1 FROM recipe_versions WHERE recipe_id = ?`, recipeID).Scan(&seq); err != nil {
		return RecipeVersion{}, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO recipe_versions
		(recipe_id, seq, created_at, temperature_c, grind, target_out_g, dose, dose_volume_ml, note, profile_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		recipeID, seq, ts(at), v.TemperatureC, v.Grind, v.TargetOutG, v.Dose, v.DoseVolumeML, v.Note, v.ProfileID)
	if err != nil {
		return RecipeVersion{}, constraintErr(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return RecipeVersion{}, err
	}
	v.ID, v.Seq, v.CreatedAt = id, seq, at.UTC()
	v.ProfileName, v.ProfileLabel = "", ""
	if v.ProfileID != nil {
		err = tx.QueryRowContext(ctx, `SELECT name, label FROM profiles WHERE id = ?`, *v.ProfileID).
			Scan(&v.ProfileName, &v.ProfileLabel)
		if err != nil {
			return RecipeVersion{}, err
		}
	}
	return v, nil
}

const versionSelect = `SELECT v.id, v.seq, v.created_at, v.temperature_c, v.grind, v.target_out_g, v.dose,
	v.dose_volume_ml, v.note, v.profile_id, COALESCE(p.name, ''), COALESCE(p.label, '')
	FROM recipe_versions v LEFT JOIN profiles p ON p.id = v.profile_id`

func scanVersion(r rowScanner) (RecipeVersion, error) {
	var v RecipeVersion
	var created string
	var vol sql.NullFloat64
	var profile sql.NullInt64
	if err := r.Scan(&v.ID, &v.Seq, &created, &v.TemperatureC, &v.Grind, &v.TargetOutG, &v.Dose, &vol, &v.Note,
		&profile, &v.ProfileName, &v.ProfileLabel); err != nil {
		return RecipeVersion{}, err
	}
	var err error
	if v.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
		return RecipeVersion{}, err
	}
	v.DoseVolumeML = nf(vol)
	if profile.Valid {
		v.ProfileID = &profile.Int64
	}
	return v, nil
}

// Recipe returns the recipe id with its newest version, or ErrNotFound.
func (s *Store) Recipe(ctx context.Context, id int64) (Recipe, error) {
	var r Recipe
	var created string
	err := s.db.QueryRowContext(ctx, `SELECT r.id, r.batch_id, r.drink_id, d.name, r.created_at, r.description
		FROM recipes r JOIN drinks d ON d.id = r.drink_id WHERE r.id = ?`, id).
		Scan(&r.ID, &r.BatchID, &r.DrinkID, &r.DrinkName, &created, &r.Description)
	if err == sql.ErrNoRows {
		return Recipe{}, ErrNotFound
	}
	if err != nil {
		return Recipe{}, err
	}
	if r.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
		return Recipe{}, err
	}
	b, err := s.Batch(ctx, r.BatchID)
	if err != nil {
		return Recipe{}, err
	}
	r.CoffeeID, r.CoffeeName, r.GramsIn, r.DosesLeft, r.BatchFinished = b.CoffeeID, b.CoffeeName, b.GramsIn, b.DosesLeft(), b.FinishedAt != nil
	r.Current, err = scanVersion(s.db.QueryRowContext(ctx,
		versionSelect+` WHERE v.recipe_id = ? ORDER BY v.seq DESC LIMIT 1`, id))
	if err != nil {
		return Recipe{}, err
	}
	return r, nil
}

// Recipes lists recipes by coffee name, then drink name; those of finished
// batches only with includeFinished.
func (s *Store) Recipes(ctx context.Context, includeFinished bool) ([]Recipe, error) {
	q := `SELECT r.id FROM recipes r
		JOIN batches b ON b.id = r.batch_id
		JOIN coffees c ON c.id = b.coffee_id
		JOIN drinks d ON d.id = r.drink_id`
	if !includeFinished {
		q += ` WHERE b.finished_at IS NULL`
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY c.name, d.name, r.id`)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]Recipe, 0, len(ids))
	for _, id := range ids {
		r, err := s.Recipe(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// RecipeVersions lists the recipe's versions, newest first, or ErrNotFound.
func (s *Store) RecipeVersions(ctx context.Context, recipeID int64) ([]RecipeVersion, error) {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM recipes WHERE id = ?`, recipeID).Scan(&one)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, versionSelect+` WHERE v.recipe_id = ? ORDER BY v.seq DESC`, recipeID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []RecipeVersion{}
	for rows.Next() {
		v, err := scanVersion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
