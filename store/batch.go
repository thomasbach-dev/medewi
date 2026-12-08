package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Batch is one row of the batches table: one portioning of a coffee (the coffee
// is the bag), opened on a day and later portioned into frozen doses.
type Batch struct {
	ID          int64
	CoffeeID    int64
	CoffeeName  string // read only
	OpenedOn    Date
	GramsIn     *float64
	Basket      string
	DosesFrozen *int  // nil until portioned
	FrozenOn    *Date // nil until portioned
	// PortionedAt is when the portioning was entered; read only.
	PortionedAt *time.Time
	Correction  int
	FinishedAt  *time.Time // read only
	// ShotsLinked counts the brews linked to a version of a recipe of this
	// batch that started at or after PortionedAt, whatever their kind; 0
	// while not portioned. Read only.
	ShotsLinked int
}

// DosesLeft is DosesFrozen - ShotsLinked + Correction; nil until the batch
// is portioned. It can go below zero.
func (b Batch) DosesLeft() *int {
	if b.DosesFrozen == nil {
		return nil
	}
	n := *b.DosesFrozen - b.ShotsLinked + b.Correction
	return &n
}

// Portion is what the portioning of a batch enters.
type Portion struct {
	GramsIn  float64
	Basket   string
	Doses    int
	FrozenOn Date
}

// AddBatch inserts an open batch of coffeeID and returns its id. An unknown
// coffee gives ErrNotFound.
func (s *Store) AddBatch(ctx context.Context, coffeeID int64, openedOn Date) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO batches (coffee_id, opened_on) VALUES (?, ?)`, coffeeID, string(openedOn))
	if err != nil {
		return 0, constraintErr(err)
	}
	return res.LastInsertId()
}

// batchSelect is the one select of a batch. Both started_at and
// portioned_at are fixed-width ts() text, so they compare as text; a NULL
// portioned_at counts nothing.
const batchSelect = `SELECT b.id, b.coffee_id, c.name, b.opened_on, b.grams_in, b.basket,
	b.doses_frozen, b.frozen_on, b.portioned_at, b.correction, b.finished_at,
	(SELECT COUNT(*) FROM brews w
		JOIN recipe_versions v ON v.id = w.recipe_version_id
		JOIN recipes r ON r.id = v.recipe_id
		WHERE r.batch_id = b.id AND w.started_at >= b.portioned_at)
	FROM batches b JOIN coffees c ON c.id = b.coffee_id`

type rowScanner interface{ Scan(dest ...any) error }

func scanBatch(r rowScanner) (Batch, error) {
	var b Batch
	var opened string
	var grams sql.NullFloat64
	var doses sql.NullInt64
	var frozen, portioned, finished sql.NullString
	if err := r.Scan(&b.ID, &b.CoffeeID, &b.CoffeeName, &opened, &grams, &b.Basket,
		&doses, &frozen, &portioned, &b.Correction, &finished, &b.ShotsLinked); err != nil {
		return Batch{}, err
	}
	b.OpenedOn = Date(opened)
	if grams.Valid {
		b.GramsIn = &grams.Float64
	}
	if doses.Valid {
		n := int(doses.Int64)
		b.DosesFrozen = &n
	}
	if frozen.Valid {
		d := Date(frozen.String)
		b.FrozenOn = &d
	}
	var err error
	if b.PortionedAt, err = parseNullTS(portioned); err != nil {
		return Batch{}, err
	}
	if b.FinishedAt, err = parseNullTS(finished); err != nil {
		return Batch{}, err
	}
	return b, nil
}

func parseNullTS(v sql.NullString) (*time.Time, error) {
	if !v.Valid {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339Nano, v.String)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// Batch returns the batch id, or ErrNotFound.
func (s *Store) Batch(ctx context.Context, id int64) (Batch, error) {
	b, err := scanBatch(s.db.QueryRowContext(ctx, batchSelect+` WHERE b.id = ?`, id))
	if err == sql.ErrNoRows {
		return Batch{}, ErrNotFound
	}
	return b, err
}

// Batches lists batches, newest id first; finished ones only with
// includeFinished.
func (s *Store) Batches(ctx context.Context, includeFinished bool) ([]Batch, error) {
	q := batchSelect
	if !includeFinished {
		q += ` WHERE b.finished_at IS NULL`
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY b.id DESC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Batch{}
	for rows.Next() {
		b, err := scanBatch(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// UpdateBatch writes OpenedOn, GramsIn, Basket and Correction, and for a
// portioned batch also DosesFrozen and FrozenOn. On a batch that is not
// portioned a set DosesFrozen or FrozenOn is ErrConflict; on a portioned
// one a nil DosesFrozen, FrozenOn or GramsIn is. CoffeeID, PortionedAt and
// FinishedAt never change. An unknown batch gives ErrNotFound.
func (s *Store) UpdateBatch(ctx context.Context, b Batch) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var portioned sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT portioned_at FROM batches WHERE id = ?`, b.ID).Scan(&portioned)
	if err == sql.ErrNoRows {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if portioned.Valid {
		if b.DosesFrozen == nil || b.FrozenOn == nil || b.GramsIn == nil {
			return ErrConflict
		}
		_, err = tx.ExecContext(ctx, `UPDATE batches SET opened_on = ?, grams_in = ?, basket = ?,
			correction = ?, doses_frozen = ?, frozen_on = ? WHERE id = ?`,
			string(b.OpenedOn), b.GramsIn, b.Basket, b.Correction, *b.DosesFrozen, string(*b.FrozenOn), b.ID)
	} else {
		if b.DosesFrozen != nil || b.FrozenOn != nil || b.Correction != 0 {
			return ErrConflict
		}
		_, err = tx.ExecContext(ctx, `UPDATE batches SET opened_on = ?, grams_in = ?, basket = ?,
			correction = ? WHERE id = ?`,
			string(b.OpenedOn), b.GramsIn, b.Basket, b.Correction, b.ID)
	}
	if err != nil {
		return constraintErr(err)
	}
	return tx.Commit()
}

// PortionBatch enters the portioning of batch id at time at, and sets the
// coffee's first_frozen_on to p.FrozenOn when it has none, in one
// transaction. A batch that is already portioned or finished is ErrConflict;
// an unknown one ErrNotFound.
func (s *Store) PortionBatch(ctx context.Context, id int64, p Portion, at time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE batches SET grams_in = ?, basket = ?, doses_frozen = ?,
		frozen_on = ?, portioned_at = ?
		WHERE id = ? AND portioned_at IS NULL AND finished_at IS NULL`,
		p.GramsIn, p.Basket, p.Doses, string(p.FrozenOn), ts(at), id)
	if err != nil {
		return constraintErr(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		if err := batchExists(ctx, tx, id); err != nil {
			return err
		}
		return ErrConflict
	}
	if _, err := tx.ExecContext(ctx, `UPDATE coffees SET first_frozen_on = ?
		WHERE id = (SELECT coffee_id FROM batches WHERE id = ?) AND first_frozen_on IS NULL`,
		string(p.FrozenOn), id); err != nil {
		return err
	}
	return tx.Commit()
}

// FinishBatch marks the batch finished at at, and clears the default and
// the next recipe where they belong to this batch, in one transaction.
// Cleared.Next says so only for a next that still held at at. A finished
// batch stays as it is and clears nothing. An unknown batch gives
// ErrNotFound.
func (s *Store) FinishBatch(ctx context.Context, id int64, at time.Time) (Cleared, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Cleared{}, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE batches SET finished_at = ? WHERE id = ? AND finished_at IS NULL`, ts(at), id)
	if err != nil {
		return Cleared{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Cleared{}, err
	}
	if n == 0 {
		if err := batchExists(ctx, tx, id); err != nil {
			return Cleared{}, err
		}
		return Cleared{}, tx.Commit()
	}
	const mine = `(SELECT id FROM recipes WHERE batch_id = ?)`
	var cleared Cleared
	res, err = tx.ExecContext(ctx, `UPDATE choice SET default_recipe_id = NULL
		WHERE default_recipe_id IN `+mine, id)
	if err != nil {
		return Cleared{}, err
	}
	if n, err = res.RowsAffected(); err != nil {
		return Cleared{}, err
	}
	cleared.Default = n > 0
	// A next that ran out before at is cleared too, but not reported.
	var setAt sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT next_set_at FROM choice WHERE next_recipe_id IN `+mine, id).Scan(&setAt)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Cleared{}, err
	}
	tapped, err := parseNullTS(setAt)
	if err != nil {
		return Cleared{}, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE choice SET next_recipe_id = NULL, next_set_at = NULL
		WHERE next_recipe_id IN `+mine, id); err != nil {
		return Cleared{}, err
	}
	cleared.Next = tapped != nil && !at.After(tapped.Add(NextHolds))
	return cleared, tx.Commit()
}

// ReopenBatch clears the finished mark; an open batch stays as it is. An
// unknown batch gives ErrNotFound.
func (s *Store) ReopenBatch(ctx context.Context, id int64) error {
	return s.setFinished(ctx, id, `UPDATE batches SET finished_at = NULL WHERE id = ? AND finished_at IS NOT NULL`)
}

// setFinished runs q with args and then id; zero changed rows is fine when
// the batch exists.
func (s *Store) setFinished(ctx context.Context, id int64, q string, args ...any) error {
	res, err := s.db.ExecContext(ctx, q, append(args, id)...)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return batchExists(ctx, s.db, id)
	}
	return nil
}

type queryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// batchExists returns ErrNotFound when there is no batch id.
func batchExists(ctx context.Context, q queryRower, id int64) error {
	var one int
	err := q.QueryRowContext(ctx, `SELECT 1 FROM batches WHERE id = ?`, id).Scan(&one)
	if err == sql.ErrNoRows {
		return ErrNotFound
	}
	return err
}
