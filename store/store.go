// Package store persists brews and their sampled curves in SQLite
// (modernc.org/sqlite, pure Go).
package store

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" driver

	"github.com/thomasbach-dev/medewi/brew"
)

// ErrNotFound is returned for an unknown brew id.
var ErrNotFound = errors.New("store: not found")

// Store is the brew database.
type Store struct {
	db *sql.DB
}

// Brew is one row of the brews table.
type Brew struct {
	ID        int64
	StartedAt time.Time
	EndedAt   *time.Time // nil while the brew is open
	Kind      string
	DurationS float64
	PeakBar   float64
	VolumeML  *float64 // nil while open, or when the volume is unknown
	Notes     string

	Reported Reported // what the machine said when the pump started

	Link      string // "default", "next", "moved" or "" (unlinked)
	VersionID *int64 // the linked recipe version; nil when unlinked
	// Of the linked version; zero values when unlinked.
	RecipeID   *int64
	CoffeeID   *int64 // the coffee of the version's batch
	VersionSeq int
	CoffeeName string
	DrinkName  string

	GramsInG, GramsOutG *float64
	SuggestedRecipeID   *int64
	// BatchGramsInG is the grams in of the linked version's batch; nil when
	// unlinked or when the batch has none. Read-only.
	BatchGramsInG *float64
}

// Reported is what the machine said when a brew's pump started.
type Reported struct {
	Label     string   // the selected profile's label, trimmed; "" when none
	SetpointC *float64 // nil when masked
	ProfileID *int64   // the last read's profile under that label; nil when unknown
}

// Point is one sampled curve point; nil means the field was masked.
type Point struct {
	TMs                                  int64 // milliseconds since the brew started
	Temp, Setpoint, Pressure, Flow, Heat *float64
	// PressureSP is the pressure setpoint (bar), Volume the Volume field
	// (ml; nil above 999 ml, where it reads ?), Ticks the flow-meter tick
	// counter. All three are nil for points stored before schema 5.
	PressureSP, Volume *float64
	Ticks              *int64
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// tsLayout is RFC 3339 with all nine fraction digits kept: fixed-width UTC
// text sorts chronologically. time.RFC3339Nano parses it.
const tsLayout = "2006-01-02T15:04:05.000000000Z07:00"

func ts(t time.Time) string { return t.UTC().Format(tsLayout) }

// BeginBrew inserts an open brew with the values the machine reported and
// returns its id.
func (s *Store) BeginBrew(ctx context.Context, startedAt time.Time, rep Reported) (int64, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO brews
		(started_at, reported_label, reported_setpoint_c, reported_profile_id) VALUES (?, ?, ?, ?)`,
		ts(startedAt), rep.Label, rep.SetpointC, rep.ProfileID)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// AddPoints appends pts to a brew in one transaction. t_ms is relative to
// startedAt; seq continues from the brew's existing points.
func (s *Store) AddPoints(ctx context.Context, brewID int64, startedAt time.Time, pts []brew.Sample) error {
	if len(pts) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var seq int64
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(seq), -1) + 1 FROM brew_points WHERE brew_id = ?`, brewID).Scan(&seq); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO brew_points
		(brew_id, seq, t_ms, temp, setpoint, pressure, flow, heat, pressure_setpoint, volume, ticks)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer func() { _ = stmt.Close() }()
	for _, p := range pts {
		if _, err := stmt.ExecContext(ctx, brewID, seq, p.At.Sub(startedAt).Milliseconds(),
			p.Temp, p.Setpoint, p.Pressure, p.Flow, p.Heat, p.PressureSP, readVolume(p), wholeTicks(p.Ticks)); err != nil {
			return err
		}
		seq++
	}
	return tx.Commit()
}

// readVolume is the Volume field as read: nil when the recorder derived
// it from the ticks because the field was masked.
func readVolume(p brew.Sample) *float64 {
	if p.VolumeDerived {
		return nil
	}
	return p.Volume
}

// wholeTicks is the tick counter as an integer; nil when it is masked or,
// which a counter never is, not whole.
func wholeTicks(t *float64) *int64 {
	if t == nil || *t != math.Trunc(*t) {
		return nil
	}
	n := int64(*t)
	return &n
}

// FinishBrew records the summary of a closed brew. An unknown volume
// (Summary.VolumeUnknown) is stored as NULL.
func (s *Store) FinishBrew(ctx context.Context, id int64, sum brew.Summary) error {
	var vol any = sum.VolumeML
	if sum.VolumeUnknown {
		vol = nil
	}
	res, err := s.db.ExecContext(ctx, `UPDATE brews
		SET ended_at = ?, kind = ?, duration_s = ?, peak_bar = ?, volume_ml = ? WHERE id = ?`,
		ts(sum.EndedAt), string(sum.Kind), sum.Duration.Seconds(), sum.PeakBar, vol, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetNotes replaces a brew's notes; "" clears them. It returns ErrNotFound
// for an unknown id. Checking the text is the caller's job.
func (s *Store) SetNotes(ctx context.Context, id int64, notes string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE brews SET notes = ? WHERE id = ?`, notes, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}
	return nil
}

// CloseDangling marks brews left open by a crash as truncated-crash and returns
// how many it changed.
func (s *Store) CloseDangling(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE brews SET kind = ?, ended_at = started_at WHERE ended_at IS NULL`, string(brew.TruncatedCrash))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Release returns the persisted end of a machine release; ok is false if
// there is none. An expired end time is returned as stored.
func (s *Store) Release(ctx context.Context) (until time.Time, ok bool, err error) {
	var text string
	err = s.db.QueryRowContext(ctx, `SELECT until FROM machine_release WHERE id = 1`).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	until, err = time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return time.Time{}, false, err
	}
	return until.UTC(), true, nil
}

// SetRelease persists the end of a machine release, replacing any earlier one.
func (s *Store) SetRelease(ctx context.Context, until time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO machine_release (id, until) VALUES (1, ?)
		ON CONFLICT(id) DO UPDATE SET until = excluded.until`, ts(until))
	return err
}

// ClearRelease removes the persisted release; it is not an error if none exists.
func (s *Store) ClearRelease(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM machine_release WHERE id = 1`)
	return err
}

// brewSelect reads a brew with the names of its linked version. The joins
// are left joins: an unlinked brew has no version.
const brewSelect = `SELECT b.id, b.started_at, b.ended_at, b.kind,
	b.duration_s, b.peak_bar, b.volume_ml, b.notes,
	b.reported_label, b.reported_setpoint_c, b.reported_profile_id,
	b.link, b.recipe_version_id, r.id, v.seq, c.id, c.name, d.name,
	b.grams_in_g, b.grams_out_g, b.suggested_recipe_id, ba.grams_in
	FROM brews b
	LEFT JOIN recipe_versions v ON v.id = b.recipe_version_id
	LEFT JOIN recipes r ON r.id = v.recipe_id
	LEFT JOIN batches ba ON ba.id = r.batch_id
	LEFT JOIN coffees c ON c.id = ba.coffee_id
	LEFT JOIN drinks d ON d.id = r.drink_id`

func scanBrew(row rowScanner) (Brew, error) {
	var (
		b                                 Brew
		started                           string
		ended, kind, coffee, drink        sql.NullString
		dur, peak, volume, setpoint       sql.NullFloat64
		gin, gout, bgin                   sql.NullFloat64
		profile, version, recipe, suggest sql.NullInt64
		seq, coffeeID                     sql.NullInt64
	)
	if err := row.Scan(&b.ID, &started, &ended, &kind, &dur, &peak, &volume, &b.Notes,
		&b.Reported.Label, &setpoint, &profile,
		&b.Link, &version, &recipe, &seq, &coffeeID, &coffee, &drink,
		&gin, &gout, &suggest, &bgin); err != nil {
		return Brew{}, err
	}
	var err error
	if b.StartedAt, err = time.Parse(time.RFC3339Nano, started); err != nil {
		return Brew{}, err
	}
	if ended.Valid {
		t, err := time.Parse(time.RFC3339Nano, ended.String)
		if err != nil {
			return Brew{}, err
		}
		b.EndedAt = &t
	}
	b.Kind, b.DurationS, b.PeakBar = kind.String, dur.Float64, peak.Float64
	b.VolumeML = nf(volume)
	b.Reported.SetpointC = nf(setpoint)
	b.Reported.ProfileID = ni(profile)
	b.VersionID, b.RecipeID, b.CoffeeID = ni(version), ni(recipe), ni(coffeeID)
	b.VersionSeq, b.CoffeeName, b.DrinkName = int(seq.Int64), coffee.String, drink.String
	b.GramsInG, b.GramsOutG = nf(gin), nf(gout)
	b.SuggestedRecipeID = ni(suggest)
	b.BatchGramsInG = nf(bgin)
	return b, nil
}

// Brew returns one brew, or ErrNotFound.
func (s *Store) Brew(ctx context.Context, id int64) (Brew, error) {
	b, err := scanBrew(s.db.QueryRowContext(ctx, brewSelect+` WHERE b.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Brew{}, ErrNotFound
	}
	return b, err
}

// Brews returns up to limit brews, newest first.
func (s *Store) Brews(ctx context.Context, limit int) ([]Brew, error) {
	return s.BrewsBetween(ctx, nil, nil, limit)
}

// LastClosedBrew returns the newest closed brew; nil without one.
func (s *Store) LastClosedBrew(ctx context.Context) (*Brew, error) {
	b, err := scanBrew(s.db.QueryRowContext(ctx, brewSelect+` WHERE b.ended_at IS NOT NULL ORDER BY b.id DESC LIMIT 1`))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// BrewsBetween returns up to limit brews, newest first, that started at or
// after since and before until. A nil bound is open.
func (s *Store) BrewsBetween(ctx context.Context, since, until *time.Time, limit int) ([]Brew, error) {
	return s.BrewsListed(ctx, since, until, limit, false)
}

// BrewsListed is BrewsBetween that can leave out flushes; the limit counts
// the brews that remain. An open brew has no kind yet and stays.
func (s *Store) BrewsListed(ctx context.Context, since, until *time.Time, limit int, noFlush bool) ([]Brew, error) {
	q, args := brewSelect+` WHERE 1 = 1`, []any{}
	if noFlush {
		q, args = q+` AND (b.kind IS NULL OR b.kind <> ?)`, append(args, string(brew.Flush))
	}
	if since != nil {
		q, args = q+` AND b.started_at >= ?`, append(args, ts(*since))
	}
	if until != nil {
		q, args = q+` AND b.started_at < ?`, append(args, ts(*until))
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY b.id DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Brew
	for rows.Next() {
		b, err := scanBrew(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// BrewsPage returns up to limit closed brews, newest first, after skipping
// offset of them.
func (s *Store) BrewsPage(ctx context.Context, offset, limit int) ([]Brew, error) {
	rows, err := s.db.QueryContext(ctx, brewSelect+` WHERE b.ended_at IS NOT NULL ORDER BY b.id DESC LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Brew
	for rows.Next() {
		b, err := scanBrew(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// Points returns a brew's curve in recorded order, or ErrNotFound.
func (s *Store) Points(ctx context.Context, brewID int64) ([]Point, error) {
	return s.PointsFrom(ctx, brewID, 0)
}

// HasPoints reports whether any point is stored for the brew.
func (s *Store) HasPoints(ctx context.Context, brewID int64) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM brew_points WHERE brew_id = ? LIMIT 1`, brewID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// PointsFrom returns a brew's curve in recorded order without the first
// from points, or ErrNotFound. A from at or past the count gives none.
func (s *Store) PointsFrom(ctx context.Context, brewID int64, from int) ([]Point, error) {
	var one int
	if err := s.db.QueryRowContext(ctx, `SELECT 1 FROM brews WHERE id = ?`, brewID).Scan(&one); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT t_ms, temp, setpoint, pressure, flow, heat,
		pressure_setpoint, volume, ticks FROM brew_points WHERE brew_id = ? ORDER BY seq
		LIMIT -1 OFFSET ?`, brewID, from)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Point
	for rows.Next() {
		var p Point
		var temp, sp, pr, fl, heat, psp, vol sql.NullFloat64
		var ticks sql.NullInt64
		if err := rows.Scan(&p.TMs, &temp, &sp, &pr, &fl, &heat, &psp, &vol, &ticks); err != nil {
			return nil, err
		}
		p.Temp, p.Setpoint, p.Pressure, p.Flow, p.Heat = nf(temp), nf(sp), nf(pr), nf(fl), nf(heat)
		p.PressureSP, p.Volume, p.Ticks = nf(psp), nf(vol), ni(ticks)
		out = append(out, p)
	}
	return out, rows.Err()
}

func nf(n sql.NullFloat64) *float64 {
	if !n.Valid {
		return nil
	}
	return &n.Float64
}

func ni(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	return &n.Int64
}
