package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ApplyRecord is the single apply the daemon keeps. Doc is the daemon's
// JSON of everything else (id, changes, steps, result, dumps).
type ApplyRecord struct {
	ID       string
	State    string // "running", "open", "closed"
	OldImage []byte // 4096 bytes
	NewImage []byte
	Doc      []byte // JSON, opaque to the store
	Updated  time.Time
}

// Apply returns the stored apply record; ok is false if there is none.
func (s *Store) Apply(ctx context.Context) (rec ApplyRecord, ok bool, err error) {
	var updated string
	err = s.db.QueryRowContext(ctx,
		`SELECT apply_id, state, old_image, new_image, doc, updated FROM apply WHERE id = 1`).
		Scan(&rec.ID, &rec.State, &rec.OldImage, &rec.NewImage, &rec.Doc, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return ApplyRecord{}, false, nil
	}
	if err != nil {
		return ApplyRecord{}, false, err
	}
	t, err := time.Parse(time.RFC3339Nano, updated)
	if err != nil {
		return ApplyRecord{}, false, err
	}
	rec.Updated = t.UTC()
	return rec, true, nil
}

// SaveApply stores rec, replacing any earlier record. Updated is stored as given.
func (s *Store) SaveApply(ctx context.Context, rec ApplyRecord) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO apply (id, apply_id, state, old_image, new_image, doc, updated)
		VALUES (1, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET apply_id = excluded.apply_id, state = excluded.state,
			old_image = excluded.old_image, new_image = excluded.new_image,
			doc = excluded.doc, updated = excluded.updated`,
		rec.ID, rec.State, nonNil(rec.OldImage), nonNil(rec.NewImage), nonNil(rec.Doc), ts(rec.Updated))
	return err
}

// nonNil turns nil into an empty slice: a nil []byte is stored as NULL.
func nonNil(b []byte) []byte {
	if b == nil {
		return []byte{}
	}
	return b
}
