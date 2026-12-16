package store

import (
	"context"
	"database/sql"
	"time"
)

// Counts is what the overview counts: the closed shots (flushes, open and
// truncated brews are not shots), all coffees, the batches not finished,
// and the start of the newest shot (nil without a shot).
func (s *Store) Counts(ctx context.Context) (shots, coffees, openBatches int, last *time.Time, err error) {
	var lastText sql.NullString
	if err = s.db.QueryRowContext(ctx,
		`SELECT count(*), max(started_at) FROM brews WHERE kind = 'shot' AND ended_at IS NOT NULL`,
	).Scan(&shots, &lastText); err != nil {
		return 0, 0, 0, nil, err
	}
	if last, err = parseNullTS(lastText); err != nil {
		return 0, 0, 0, nil, err
	}
	if err = s.db.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM coffees),
		(SELECT count(*) FROM batches WHERE finished_at IS NULL)`).Scan(&coffees, &openBatches); err != nil {
		return 0, 0, 0, nil, err
	}
	return shots, coffees, openBatches, last, nil
}
