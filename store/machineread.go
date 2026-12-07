package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
)

// machineReadOrigin is the origin of profiles stored from a machine read.
const machineReadOrigin = "machine read"

// ReadSlot is one profile slot of a machine read. ProfileID is nil when
// the slot is empty. The label is the one the slot had.
type ReadSlot struct {
	Slot      int    `json:"slot"`
	Label     string `json:"label"`
	ProfileID *int64 `json:"profile_id"`
}

// MachineRead is what the machine held at one time: profile slots,
// profile settings, doses, the PID 1 setpoint. Of an image, only the
// decoded fields are kept.
type MachineRead struct {
	ID                 int64
	ReadAt, LastSeenAt time.Time
	Origin, Firmware   string
	InUse              int
	SetpointC          *float64
	Slots              []ReadSlot
	Shared             backup.Shared
	Doses              []backup.Dose
}

type readContent struct {
	Slots  []ReadSlot
	Shared backup.Shared
	Doses  []backup.Dose
}

const machineReadSelect = `SELECT id, read_at, last_seen_at, origin, firmware, in_use, setpoint_c, content FROM machine_reads`

func scanMachineRead(r rowScanner) (MachineRead, error) {
	var m MachineRead
	var readAt, seenAt, content string
	var sp sql.NullFloat64
	if err := r.Scan(&m.ID, &readAt, &seenAt, &m.Origin, &m.Firmware, &m.InUse, &sp, &content); err != nil {
		return MachineRead{}, err
	}
	var err error
	if m.ReadAt, err = time.Parse(time.RFC3339Nano, readAt); err != nil {
		return MachineRead{}, err
	}
	if m.LastSeenAt, err = time.Parse(time.RFC3339Nano, seenAt); err != nil {
		return MachineRead{}, err
	}
	if sp.Valid {
		m.SetpointC = &sp.Float64
	}
	var c readContent
	if err := json.Unmarshal([]byte(content), &c); err != nil {
		return MachineRead{}, err
	}
	m.Slots, m.Shared, m.Doses = c.Slots, c.Shared, c.Doses
	return m, nil
}

// sameSetpoint compares as SQL values do: nil equals nil, else the floats.
func sameSetpoint(a, b *float64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// AddMachineRead stores what m holds. New slot contents become library
// profiles. When the result equals the newest read (firmware, in use,
// setpoint, slots, doses), only that read's LastSeenAt moves (never
// backwards) and changed is false. newProfiles lists the ids stored by
// this call. The newest read is the one stored last, whatever the clock
// said.
//
// A profile stored by this call gets "made from" set when the same slot of
// the newest read held another profile under the same, non-empty label.
func (s *Store) AddMachineRead(m backup.Machine, firmware, origin string, now time.Time) (r MachineRead, changed bool, newProfiles []int64, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return MachineRead{}, false, nil, err
	}
	defer func() { _ = tx.Rollback() }()

	prev, err := scanMachineRead(tx.QueryRow(machineReadSelect + ` ORDER BY id DESC LIMIT 1`))
	havePrev := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return MachineRead{}, false, nil, err
	}

	slots := make([]ReadSlot, len(m.Slots))
	created := map[int64]bool{}
	for i, sl := range m.Slots {
		slots[i] = ReadSlot{Slot: i + 1, Label: sl.Label}
		if sl.Empty {
			continue
		}
		id, isNew, err := ensureProfile(tx, sl.Profile.Fields(), sl.Label, machineReadOrigin, now)
		if err != nil {
			return MachineRead{}, false, nil, err
		}
		slots[i].ProfileID = &id
		if isNew {
			created[id] = true
			newProfiles = append(newProfiles, id)
		}
	}
	for i, sl := range slots {
		if sl.ProfileID == nil || !created[*sl.ProfileID] || sl.Label == "" || !havePrev || i >= len(prev.Slots) {
			continue
		}
		old := prev.Slots[i]
		if old.ProfileID == nil || old.Label != sl.Label {
			continue
		}
		if _, err := tx.Exec(`UPDATE profiles SET made_from_id = ? WHERE id = ? AND made_from_id IS NULL`, *old.ProfileID, *sl.ProfileID); err != nil {
			return MachineRead{}, false, nil, err
		}
	}

	content, err := json.Marshal(readContent{Slots: slots, Shared: m.Shared, Doses: m.Doses})
	if err != nil {
		return MachineRead{}, false, nil, err
	}
	if havePrev {
		prevContent, err := json.Marshal(readContent{Slots: prev.Slots, Shared: prev.Shared, Doses: prev.Doses})
		if err != nil {
			return MachineRead{}, false, nil, err
		}
		if prev.Firmware == firmware && prev.InUse == m.InUse && sameSetpoint(prev.SetpointC, m.SetpointC) &&
			string(prevContent) == string(content) {
			if now.After(prev.LastSeenAt) { // a clock step back does not move it backwards
				if _, err := tx.Exec(`UPDATE machine_reads SET last_seen_at = ? WHERE id = ?`, ts(now), prev.ID); err != nil {
					return MachineRead{}, false, nil, err
				}
				prev.LastSeenAt = now.UTC()
			}
			if err := tx.Commit(); err != nil {
				return MachineRead{}, false, nil, err
			}
			return prev, false, nil, nil
		}
	}

	res, err := tx.Exec(`INSERT INTO machine_reads (read_at, last_seen_at, origin, firmware, in_use, setpoint_c, content)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, ts(now), ts(now), origin, firmware, m.InUse, m.SetpointC, string(content))
	if err != nil {
		return MachineRead{}, false, nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return MachineRead{}, false, nil, err
	}
	if err := tx.Commit(); err != nil {
		return MachineRead{}, false, nil, err
	}
	r = MachineRead{
		ID: id, ReadAt: now.UTC(), LastSeenAt: now.UTC(), Origin: origin, Firmware: firmware,
		InUse: m.InUse, SetpointC: m.SetpointC, Slots: slots, Shared: m.Shared, Doses: m.Doses,
	}
	return r, true, newProfiles, nil
}

// LastMachineRead returns the newest read, or ErrNotFound.
func (s *Store) LastMachineRead() (MachineRead, error) {
	r, err := scanMachineRead(s.db.QueryRow(machineReadSelect + ` ORDER BY id DESC LIMIT 1`))
	if errors.Is(err, sql.ErrNoRows) {
		return MachineRead{}, ErrNotFound
	}
	return r, err
}

// MachineReads lists up to limit reads, newest first.
func (s *Store) MachineReads(limit int) ([]MachineRead, error) {
	rows, err := s.db.Query(machineReadSelect+` ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []MachineRead
	for rows.Next() {
		r, err := scanMachineRead(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
