package store

import (
	"context"
	"database/sql"
)

// Roaster is one row of the roasters table.
type Roaster struct {
	ID                             int64
	Name, Location, Website, Notes string
}

// Coffee is one row of the coffees table.
type Coffee struct {
	ID            int64
	Name          string
	RoasterID     *int64
	RoasterName   string // read only; "" without a roaster
	RoastedOn     *Date
	FirstFrozenOn *Date
	Notes         string
}

// AgeAtFreezingDays is the days from the roast to the first freezing; nil
// unless both dates are set.
func (c Coffee) AgeAtFreezingDays() *int {
	if c.RoastedOn == nil || c.FirstFrozenOn == nil {
		return nil
	}
	n := c.RoastedOn.DaysUntil(*c.FirstFrozenOn)
	return &n
}

// Drink is one row of the drinks table.
type Drink struct {
	ID   int64
	Name string
}

// AddRoaster inserts r (its ID is ignored) and returns the new id.
func (s *Store) AddRoaster(ctx context.Context, r Roaster) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO roasters (name, location, website, notes) VALUES (?, ?, ?, ?)`,
		r.Name, r.Location, r.Website, r.Notes)
	if err != nil {
		return 0, constraintErr(err)
	}
	return res.LastInsertId()
}

// UpdateRoaster replaces all fields of the roaster r.ID; ErrNotFound if
// there is none.
func (s *Store) UpdateRoaster(ctx context.Context, r Roaster) error {
	return s.updateOne(ctx,
		`UPDATE roasters SET name = ?, location = ?, website = ?, notes = ? WHERE id = ?`,
		r.Name, r.Location, r.Website, r.Notes, r.ID)
}

// Roasters lists all roasters by name, without case.
func (s *Store) Roasters(ctx context.Context) ([]Roaster, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, location, website, notes FROM roasters ORDER BY name COLLATE NOCASE, id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Roaster{}
	for rows.Next() {
		var r Roaster
		if err := rows.Scan(&r.ID, &r.Name, &r.Location, &r.Website, &r.Notes); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func nullDate(d *Date) any {
	if d == nil {
		return nil
	}
	return string(*d)
}

// AddCoffee inserts c (its ID and RoasterName are ignored) and returns the
// new id. An unknown RoasterID gives ErrNotFound.
func (s *Store) AddCoffee(ctx context.Context, c Coffee) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO coffees (name, roaster_id, roasted_on, first_frozen_on, notes) VALUES (?, ?, ?, ?, ?)`,
		c.Name, c.RoasterID, nullDate(c.RoastedOn), nullDate(c.FirstFrozenOn), c.Notes)
	if err != nil {
		return 0, constraintErr(err)
	}
	return res.LastInsertId()
}

// UpdateCoffee replaces all fields of the coffee c.ID; ErrNotFound if there
// is none, or if RoasterID is unknown.
func (s *Store) UpdateCoffee(ctx context.Context, c Coffee) error {
	return s.updateOne(ctx,
		`UPDATE coffees SET name = ?, roaster_id = ?, roasted_on = ?, first_frozen_on = ?, notes = ? WHERE id = ?`,
		c.Name, c.RoasterID, nullDate(c.RoastedOn), nullDate(c.FirstFrozenOn), c.Notes, c.ID)
}

// Coffees lists all coffees, newest id first.
func (s *Store) Coffees(ctx context.Context) ([]Coffee, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.id, c.name, c.roaster_id, COALESCE(r.name, ''),
		c.roasted_on, c.first_frozen_on, c.notes
		FROM coffees c LEFT JOIN roasters r ON r.id = c.roaster_id ORDER BY c.id DESC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Coffee{}
	for rows.Next() {
		var c Coffee
		var rid sql.NullInt64
		var roasted, frozen sql.NullString
		if err := rows.Scan(&c.ID, &c.Name, &rid, &c.RoasterName, &roasted, &frozen, &c.Notes); err != nil {
			return nil, err
		}
		if rid.Valid {
			c.RoasterID = &rid.Int64
		}
		if roasted.Valid {
			d := Date(roasted.String)
			c.RoastedOn = &d
		}
		if frozen.Valid {
			d := Date(frozen.String)
			c.FirstFrozenOn = &d
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// AddDrink inserts a drink and returns its id.
func (s *Store) AddDrink(ctx context.Context, name string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO drinks (name) VALUES (?)`, name)
	if err != nil {
		return 0, constraintErr(err)
	}
	return res.LastInsertId()
}

// RenameDrink renames the drink id; ErrNotFound if there is none.
func (s *Store) RenameDrink(ctx context.Context, id int64, name string) error {
	return s.updateOne(ctx, `UPDATE drinks SET name = ? WHERE id = ?`, name, id)
}

// Drinks lists all drinks by id.
func (s *Store) Drinks(ctx context.Context) ([]Drink, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name FROM drinks ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Drink{}
	for rows.Next() {
		var d Drink
		if err := rows.Scan(&d.ID, &d.Name); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// updateOne runs an UPDATE of one row by id: constraint errors are mapped,
// and no matching row gives ErrNotFound.
func (s *Store) updateOne(ctx context.Context, query string, args ...any) error {
	res, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return constraintErr(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
