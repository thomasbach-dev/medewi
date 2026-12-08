package store

import (
	"context"
	"time"
)

// startedBetween is the clause and its arguments for brews b that started
// at or after since and at or before until. A nil bound is open.
func startedBetween(since, until *time.Time) (string, []any) {
	q, args := "", []any{}
	if since != nil {
		q, args = q+` AND b.started_at >= ?`, append(args, ts(*since))
	}
	if until != nil {
		q, args = q+` AND b.started_at <= ?`, append(args, ts(*until))
	}
	return q, args
}

// LinkedBrews returns every brew linked to a recipe version that started
// at or after since and at or before until, oldest first. A nil bound is
// open. There is no limit: it serves the export.
func (s *Store) LinkedBrews(ctx context.Context, since, until *time.Time) ([]Brew, error) {
	clause, args := startedBetween(since, until)
	rows, err := s.db.QueryContext(ctx,
		brewSelect+` WHERE b.recipe_version_id IS NOT NULL`+clause+` ORDER BY b.started_at, b.id`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Brew{}
	for rows.Next() {
		b, err := scanBrew(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// CountUnlinkedShots counts the brews of the same range that were examined
// for a link (they looked like a shot when they closed) and are linked to
// no recipe version: never linked, or unlinked by hand.
func (s *Store) CountUnlinkedShots(ctx context.Context, since, until *time.Time) (int, error) {
	clause, args := startedBetween(since, until)
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM brews b
		WHERE b.link_checked_at IS NOT NULL AND b.recipe_version_id IS NULL`+clause, args...).Scan(&n)
	return n, err
}
