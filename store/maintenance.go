package store

import (
	"context"
	"database/sql"
	"time"

	"github.com/thomasbach-dev/medewi/maintenance"
)

// MaintenanceEntry is one row of the maintenance table: a kind of
// maintenance done at DoneAt, with an optional note. CreatedAt is when the
// entry was made; it is read only.
type MaintenanceEntry struct {
	ID        int64
	Kind      maintenance.Kind
	DoneAt    time.Time
	Note      string
	CreatedAt time.Time
}

// MaintenanceFilter selects entries. Since is inclusive, Until exclusive,
// on DoneAt; a zero Kind or nil bound is open and a Limit of 0 is none.
type MaintenanceFilter struct {
	Kind         maintenance.Kind
	Since, Until *time.Time
	Limit        int
}

const maintenanceSelect = `SELECT id, kind, done_at, note, created_at FROM maintenance`

func scanMaintenance(r rowScanner) (MaintenanceEntry, error) {
	var e MaintenanceEntry
	var kind, done, created string
	if err := r.Scan(&e.ID, &kind, &done, &e.Note, &created); err != nil {
		return MaintenanceEntry{}, err
	}
	e.Kind = maintenance.Kind(kind)
	var err error
	if e.DoneAt, err = time.Parse(time.RFC3339Nano, done); err != nil {
		return MaintenanceEntry{}, err
	}
	if e.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
		return MaintenanceEntry{}, err
	}
	return e, nil
}

// AddMaintenance inserts an entry of kind, done at doneAt and entered at
// madeAt, and returns its id. An unknown kind is an error from
// maintenance.Parse.
func (s *Store) AddMaintenance(ctx context.Context, kind maintenance.Kind, doneAt time.Time, note string, madeAt time.Time) (int64, error) {
	if _, err := maintenance.Parse(string(kind)); err != nil {
		return 0, err
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO maintenance (kind, done_at, note, created_at) VALUES (?, ?, ?, ?)`,
		string(kind), ts(doneAt), note, ts(madeAt))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// MaintenanceEntry returns the entry id, or ErrNotFound.
func (s *Store) MaintenanceEntry(ctx context.Context, id int64) (MaintenanceEntry, error) {
	e, err := scanMaintenance(s.db.QueryRowContext(ctx, maintenanceSelect+` WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return MaintenanceEntry{}, ErrNotFound
	}
	return e, err
}

// UpdateMaintenance writes Kind, DoneAt and Note of the entry e.ID; the
// entry's CreatedAt never changes. An unknown entry gives ErrNotFound.
func (s *Store) UpdateMaintenance(ctx context.Context, e MaintenanceEntry) error {
	if _, err := maintenance.Parse(string(e.Kind)); err != nil {
		return err
	}
	return s.updateOne(ctx, `UPDATE maintenance SET kind = ?, done_at = ?, note = ? WHERE id = ?`,
		string(e.Kind), ts(e.DoneAt), e.Note, e.ID)
}

// DeleteMaintenance removes the entry id, or gives ErrNotFound. It is the
// one record the store deletes: a log line has nothing that refers to it.
func (s *Store) DeleteMaintenance(ctx context.Context, id int64) error {
	return s.updateOne(ctx, `DELETE FROM maintenance WHERE id = ?`, id)
}

// Maintenance lists the entries of f, the one done last first.
func (s *Store) Maintenance(ctx context.Context, f MaintenanceFilter) ([]MaintenanceEntry, error) {
	q, args := maintenanceSelect+` WHERE 1 = 1`, []any{}
	if f.Kind != "" {
		if _, err := maintenance.Parse(string(f.Kind)); err != nil {
			return nil, err
		}
		q, args = q+` AND kind = ?`, append(args, string(f.Kind))
	}
	if f.Since != nil {
		q, args = q+` AND done_at >= ?`, append(args, ts(*f.Since))
	}
	if f.Until != nil {
		q, args = q+` AND done_at < ?`, append(args, ts(*f.Until))
	}
	q += ` ORDER BY done_at DESC, id DESC`
	if f.Limit > 0 {
		q, args = q+` LIMIT ?`, append(args, f.Limit)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []MaintenanceEntry{}
	for rows.Next() {
		e, err := scanMaintenance(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// MaintenanceLast maps each kind that has an entry to its newest one (the
// one done last). A kind without an entry is not in the map.
func (s *Store) MaintenanceLast(ctx context.Context) (map[maintenance.Kind]MaintenanceEntry, error) {
	es, err := s.Maintenance(ctx, MaintenanceFilter{})
	if err != nil {
		return nil, err
	}
	out := map[maintenance.Kind]MaintenanceEntry{}
	for _, e := range es {
		if _, ok := out[e.Kind]; !ok {
			out[e.Kind] = e
		}
	}
	return out, nil
}
