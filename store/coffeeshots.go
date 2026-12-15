package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/thomasbach-dev/medewi/brew"
)

// PreviousShot returns the newest shot of a coffee that started before
// the given time: kind "shot", closed, linked to a recipe of a batch of
// coffeeID. nil for none.
func (s *Store) PreviousShot(ctx context.Context, coffeeID int64, before time.Time) (*Brew, error) {
	b, err := scanBrew(s.db.QueryRowContext(ctx, brewSelect+`
	WHERE c.id = ? AND b.kind = ? AND b.ended_at IS NOT NULL AND b.started_at < ?
	ORDER BY b.started_at DESC, b.id DESC LIMIT 1`, coffeeID, string(brew.Shot), ts(before)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}
