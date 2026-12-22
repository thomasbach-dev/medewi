package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Profile is one stored brew profile. Its fields and label are what the
// machine first showed and never change; the name, the "made from" and the
// archive mark belong to the library and can.
type Profile struct {
	ID          int64
	Label, Name string
	Fields      string // canonical JSON, opaque to the store
	MadeFromID  *int64
	Origin      string
	CreatedAt   time.Time
	ArchivedAt  *time.Time
}

const profileSelect = `SELECT id, fields, label, name, made_from_id, origin, created_at, archived_at FROM profiles`

func scanProfile(r rowScanner) (Profile, error) {
	var p Profile
	var made sql.NullInt64
	var created string
	var archived sql.NullString
	if err := r.Scan(&p.ID, &p.Fields, &p.Label, &p.Name, &made, &p.Origin, &created, &archived); err != nil {
		return Profile{}, err
	}
	if made.Valid {
		p.MadeFromID = &made.Int64
	}
	var err error
	if p.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
		return Profile{}, err
	}
	if p.ArchivedAt, err = parseNullTS(archived); err != nil {
		return Profile{}, err
	}
	return p, nil
}

// ensureProfile returns the profile with these fields, storing it when it
// is new (name = label, or "unnamed" for an empty label). created reports
// which. It takes the transaction of the caller.
func ensureProfile(tx *sql.Tx, fields, label, origin string, now time.Time) (id int64, created bool, err error) {
	err = tx.QueryRow(`SELECT id FROM profiles WHERE fields = ?`, fields).Scan(&id)
	if err == nil {
		return id, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
	name := label
	if name == "" {
		name = "unnamed"
	}
	res, err := tx.Exec(`INSERT INTO profiles (fields, label, name, origin, created_at) VALUES (?, ?, ?, ?, ?)`,
		fields, label, name, origin, ts(now))
	if err != nil {
		return 0, false, err
	}
	id, err = res.LastInsertId()
	return id, err == nil, err
}

// importOrigin is the origin of profiles stored by ImportProfile.
const importOrigin = "import"

// ImportProfile stores a profile from outside a machine read: fields as
// backup.Profile.Fields gives them, the slot label it would carry, and its
// library name ("": the label, as a read names it). Fields already in the
// library find that profile, unchanged; created reports which.
func (s *Store) ImportProfile(fields, label, name string, now time.Time) (id int64, created bool, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = tx.Rollback() }()
	if id, created, err = ensureProfile(tx, fields, label, importOrigin, now); err != nil {
		return 0, false, err
	}
	if created && name != "" {
		if _, err := tx.Exec(`UPDATE profiles SET name = ? WHERE id = ?`, name, id); err != nil {
			return 0, false, err
		}
	}
	return id, created, tx.Commit()
}

// Profile returns the profile id, or ErrNotFound.
func (s *Store) Profile(id int64) (Profile, error) {
	p, err := scanProfile(s.db.QueryRow(profileSelect+` WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Profile{}, ErrNotFound
	}
	return p, err
}

// Profiles lists the profiles, newest first. Archived ones are included
// only when archived is true.
func (s *Store) Profiles(archived bool) ([]Profile, error) {
	q := profileSelect
	if !archived {
		q += ` WHERE archived_at IS NULL`
	}
	rows, err := s.db.Query(q + ` ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Profile
	for rows.Next() {
		p, err := scanProfile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// UpdateProfile sets the library name and the "made from" of a profile
// (nil clears it). An unknown id, or an unknown madeFromID (wrapped with
// "made_from_id"), is ErrNotFound. A madeFromID that is the profile itself
// or has the profile in its own lineage is ErrConflict.
func (s *Store) UpdateProfile(id int64, name string, madeFromID *int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := profileExists(tx, id); err != nil {
		return err
	}
	if madeFromID != nil {
		if err := profileExists(tx, *madeFromID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return fmt.Errorf("made_from_id: %w", ErrNotFound)
			}
			return err
		}
		chain, err := lineage(tx, *madeFromID)
		if err != nil {
			return err
		}
		for _, p := range chain {
			if p.ID == id {
				return ErrConflict
			}
		}
	}
	if _, err := tx.Exec(`UPDATE profiles SET name = ?, made_from_id = ? WHERE id = ?`, name, madeFromID, id); err != nil {
		return err
	}
	return tx.Commit()
}

// SetProfileArchived marks the profile archived at the given time; nil
// clears the mark. An unknown id is ErrNotFound.
func (s *Store) SetProfileArchived(id int64, at *time.Time) error {
	var v any
	if at != nil {
		v = ts(*at)
	}
	res, err := s.db.Exec(`UPDATE profiles SET archived_at = ? WHERE id = ?`, v, id)
	if err != nil {
		return err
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

// ProfileLineage returns the profile, then what it was made from, and so
// on. An unknown id is ErrNotFound.
func (s *Store) ProfileLineage(id int64) ([]Profile, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	return lineage(tx, id)
}

type queryRowFunc interface {
	QueryRow(query string, args ...any) *sql.Row
}

func profileExists(q queryRowFunc, id int64) error {
	var one int
	err := q.QueryRow(`SELECT 1 FROM profiles WHERE id = ?`, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// lineage walks made_from_id from id. It stops at a profile it has seen, so
// a loop in the data cannot hold it.
func lineage(tx *sql.Tx, id int64) ([]Profile, error) {
	var out []Profile
	seen := map[int64]bool{}
	for next := &id; next != nil && !seen[*next]; {
		p, err := scanProfile(tx.QueryRow(profileSelect+` WHERE id = ?`, *next))
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, err
		}
		seen[p.ID] = true
		out = append(out, p)
		next = p.MadeFromID
	}
	return out, nil
}

// ProfileInUse says where a profile is in use. recipeID is the lowest id of
// a recipe of an unfinished batch whose current version names the profile,
// or 0. slots are the slots of the last machine read that hold it.
func (s *Store) ProfileInUse(id int64) (recipeID int64, slots []int, err error) {
	err = s.db.QueryRow(`SELECT COALESCE(MIN(r.id), 0) FROM recipes r
		JOIN batches b ON b.id = r.batch_id AND b.finished_at IS NULL
		JOIN recipe_versions v ON v.recipe_id = r.id
			AND v.seq = (SELECT MAX(seq) FROM recipe_versions WHERE recipe_id = r.id)
		WHERE v.profile_id = ?`, id).Scan(&recipeID)
	if err != nil {
		return 0, nil, err
	}
	last, err := s.LastMachineRead()
	if errors.Is(err, ErrNotFound) {
		return recipeID, nil, nil
	}
	if err != nil {
		return 0, nil, err
	}
	for _, sl := range last.Slots {
		if sl.ProfileID != nil && *sl.ProfileID == id {
			slots = append(slots, sl.Slot)
		}
	}
	return recipeID, slots, nil
}
