package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"

	"modernc.org/sqlite"
)

// ErrOldSchema is returned by Open for a database of the schema before
// version 1 of PRAGMA user_version (it has a schema_version table and its
// user_version is 0; an old medewid started once on a new database adds
// that table and leaves user_version alone, which is no old schema). Open
// has not written to the file then.
var ErrOldSchema = errors.New("store: database of the old schema")

// ErrConflict is returned when a write would break a uniqueness rule.
var ErrConflict = errors.New("store: conflict")

// schemaUserVersion is the PRAGMA user_version this code reads and writes.
const schemaUserVersion = 6

// ErrStale is returned when a write was made on top of a state that is no
// longer the newest.
var ErrStale = errors.New("store: a newer version exists")

// schemaV4 adds a recipe's description: one line in the barista's words,
// not part of a version.
const schemaV4 = `ALTER TABLE recipes ADD COLUMN description TEXT NOT NULL DEFAULT '';`

// schemaV5 adds to each curve point the pressure setpoint (bar), the
// Volume field (ml) and the raw flow-meter ticks. Older points keep NULL.
const schemaV5 = `
ALTER TABLE brew_points ADD COLUMN pressure_setpoint REAL;
ALTER TABLE brew_points ADD COLUMN volume REAL;
ALTER TABLE brew_points ADD COLUMN ticks INTEGER;
`

// schemaV6 adds the maintenance log: what was done to the machine, when,
// and when the entry was made. source says where the entry came from;
// "manual" is the only one so far, and a detected program run can use
// another value later without a new migration. Times use ts().
const schemaV6 = `
CREATE TABLE maintenance (
	id INTEGER PRIMARY KEY,
	kind TEXT NOT NULL,
	done_at TEXT NOT NULL,
	note TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	source TEXT NOT NULL DEFAULT 'manual'
);
CREATE INDEX maintenance_done ON maintenance (kind, done_at);
`

// schema is the version 1 schema, applied to a new, empty database before
// schemaV2. Dates are YYYY-MM-DD text, times use ts().
const schema = `
CREATE TABLE brews (
	id INTEGER PRIMARY KEY, started_at TEXT NOT NULL, ended_at TEXT, kind TEXT,
	duration_s REAL, peak_bar REAL, volume_ml REAL, notes TEXT NOT NULL DEFAULT ''
);
CREATE TABLE brew_points (
	brew_id INTEGER NOT NULL REFERENCES brews(id), seq INTEGER NOT NULL, t_ms INTEGER NOT NULL,
	temp REAL, setpoint REAL, pressure REAL, flow REAL, heat REAL, PRIMARY KEY(brew_id, seq)
);
CREATE TABLE machine_release (id INTEGER PRIMARY KEY CHECK (id = 1), until TEXT NOT NULL);
CREATE TABLE apply (
	id INTEGER PRIMARY KEY CHECK (id = 1), apply_id TEXT NOT NULL, state TEXT NOT NULL,
	old_image BLOB NOT NULL, new_image BLOB NOT NULL, doc BLOB NOT NULL, updated TEXT NOT NULL
);
CREATE TABLE roasters (
	id INTEGER PRIMARY KEY,
	name TEXT NOT NULL UNIQUE COLLATE NOCASE,
	location TEXT NOT NULL DEFAULT '', website TEXT NOT NULL DEFAULT '', notes TEXT NOT NULL DEFAULT ''
);
CREATE TABLE coffees (
	id INTEGER PRIMARY KEY,
	name TEXT NOT NULL COLLATE NOCASE,
	roaster_id INTEGER REFERENCES roasters(id),
	roasted_on TEXT, first_frozen_on TEXT,
	notes TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX coffees_name ON coffees (name, COALESCE(roaster_id, 0));
CREATE TABLE drinks (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE COLLATE NOCASE);
CREATE TABLE batches (
	id INTEGER PRIMARY KEY,
	coffee_id INTEGER NOT NULL REFERENCES coffees(id),
	opened_on TEXT NOT NULL,
	grams_in REAL, basket TEXT NOT NULL DEFAULT '',
	doses_frozen INTEGER, frozen_on TEXT, portioned_at TEXT,
	correction INTEGER NOT NULL DEFAULT 0,
	finished_at TEXT
);
CREATE TABLE recipes (
	id INTEGER PRIMARY KEY,
	batch_id INTEGER NOT NULL REFERENCES batches(id),
	drink_id INTEGER NOT NULL REFERENCES drinks(id),
	created_at TEXT NOT NULL,
	UNIQUE (batch_id, drink_id)
);
CREATE TABLE recipe_versions (
	id INTEGER PRIMARY KEY,
	recipe_id INTEGER NOT NULL REFERENCES recipes(id),
	seq INTEGER NOT NULL,
	created_at TEXT NOT NULL,
	temperature_c REAL NOT NULL, grind TEXT NOT NULL, target_out_g REAL NOT NULL,
	dose TEXT NOT NULL DEFAULT '', dose_volume_ml REAL,
	note TEXT NOT NULL DEFAULT '',
	UNIQUE (recipe_id, seq)
);
CREATE TRIGGER recipe_versions_fixed_update BEFORE UPDATE ON recipe_versions
	BEGIN SELECT RAISE(ABORT, 'a recipe version is never changed'); END;
CREATE TRIGGER recipe_versions_fixed_delete BEFORE DELETE ON recipe_versions
	BEGIN SELECT RAISE(ABORT, 'a recipe version is never deleted'); END;
`

// schemaV2 is the step from version 1 to version 2: the profile library,
// the machine reads and the profile of a recipe version. A new database
// gets it after schema; a version 1 database gets it alone.
const schemaV2 = `
CREATE TABLE profiles (
	id INTEGER PRIMARY KEY,
	fields TEXT NOT NULL UNIQUE,
	label TEXT NOT NULL,
	name TEXT NOT NULL,
	made_from_id INTEGER REFERENCES profiles(id),
	origin TEXT NOT NULL,
	created_at TEXT NOT NULL,
	archived_at TEXT
);
CREATE TRIGGER profiles_fixed_update BEFORE UPDATE OF fields, label, origin, created_at ON profiles
	BEGIN SELECT RAISE(ABORT, 'a stored profile is never changed'); END;
CREATE TRIGGER profiles_fixed_delete BEFORE DELETE ON profiles
	BEGIN SELECT RAISE(ABORT, 'a stored profile is never deleted'); END;
CREATE TABLE machine_reads (
	id INTEGER PRIMARY KEY,
	read_at TEXT NOT NULL, last_seen_at TEXT NOT NULL,
	origin TEXT NOT NULL,
	firmware TEXT NOT NULL,
	in_use INTEGER NOT NULL,
	setpoint_c REAL,
	content TEXT NOT NULL
);
ALTER TABLE recipe_versions ADD COLUMN profile_id INTEGER REFERENCES profiles(id);
`

// schemaV3 is the step from version 2 to version 3: the link of a brew to
// a recipe version, what the machine reported when the brew started, the
// weights, and the choice of default and next recipe. A new database gets
// it after schemaV2; an older one gets the steps it lacks.
const schemaV3 = `
ALTER TABLE brews ADD COLUMN recipe_version_id INTEGER REFERENCES recipe_versions(id);
ALTER TABLE brews ADD COLUMN link TEXT NOT NULL DEFAULT '';
ALTER TABLE brews ADD COLUMN link_checked_at TEXT;
ALTER TABLE brews ADD COLUMN reported_label TEXT NOT NULL DEFAULT '';
ALTER TABLE brews ADD COLUMN reported_setpoint_c REAL;
ALTER TABLE brews ADD COLUMN reported_profile_id INTEGER REFERENCES profiles(id);
ALTER TABLE brews ADD COLUMN grams_in_g REAL;
ALTER TABLE brews ADD COLUMN grams_out_g REAL;
ALTER TABLE brews ADD COLUMN suggested_recipe_id INTEGER REFERENCES recipes(id);
CREATE INDEX brews_version ON brews (recipe_version_id);
CREATE TABLE choice (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	default_recipe_id INTEGER REFERENCES recipes(id),
	next_recipe_id INTEGER REFERENCES recipes(id),
	next_set_at TEXT
);
INSERT INTO choice (id) VALUES (1);
`

// Open opens the database at path and creates the schema if the file is
// new. A database of the old schema is refused with ErrOldSchema before
// anything is written to it.
func Open(path string) (*Store, error) {
	if err := refuseOld(path); err != nil {
		return nil, err
	}
	// _txlock=immediate: a transaction takes the write lock at BEGIN and
	// waits for it under the busy timeout. A deferred one that read first
	// fails at once when another connection wrote in between.
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	s := &Store{db: db}
	if err := s.initSchema(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// refuseOld opens an existing file read-only, so that not even the WAL
// switch touches it, and returns ErrOldSchema if it has a schema_version
// table and a user_version of 0.
func refuseOld(path string) error {
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	n, err := countOldTable(path, "?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		// A WAL-mode file in a directory that cannot be written to cannot
		// get its -shm file, and a read-only open then fails. Read the main
		// file alone, as it is; the checkpointed schema_version table is in
		// it unless a crash left it only in the -wal.
		n, err = countOldTable(path, "?mode=ro&immutable=1")
	}
	if err != nil {
		return fmt.Errorf("store: read %s: %w", path, err)
	}
	if n > 0 {
		return fmt.Errorf("%s: %w", path, ErrOldSchema)
	}
	return nil
}

func countOldTable(path, query string) (int, error) {
	db, err := sql.Open("sqlite", "file:"+path+query)
	if err != nil {
		return 0, err
	}
	defer func() { _ = db.Close() }()
	var n int
	err = db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'schema_version'
		AND (SELECT user_version FROM pragma_user_version) = 0`).Scan(&n)
	return n, err
}

func (s *Store) initSchema() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var version, tables int
	if err := tx.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if err := tx.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table'`).Scan(&tables); err != nil {
		return err
	}
	switch {
	case version == schemaUserVersion:
		return nil
	case version == 0 && tables == 0, version >= 1 && version < schemaUserVersion:
		// steps[i] takes a database from version i to i+1.
		steps := []string{schema, schemaV2, schemaV3, schemaV4, schemaV5, schemaV6}
		for _, q := range steps[version:] {
			if _, err := tx.Exec(q); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, schemaUserVersion)); err != nil {
			return err
		}
		return tx.Commit()
	default:
		return fmt.Errorf("store: unsupported schema version %d (want %d)", version, schemaUserVersion)
	}
}

// SQLite extended result codes.
const (
	sqliteConstraintForeignKey = 787
	sqliteConstraintPrimaryKey = 1555
	sqliteConstraintUnique     = 2067
)

// constraintErr maps a unique or primary-key violation to ErrConflict and a
// foreign-key violation to ErrNotFound; other errors pass unchanged.
func constraintErr(err error) error {
	var se *sqlite.Error
	if !errors.As(err, &se) {
		return err
	}
	switch se.Code() {
	case sqliteConstraintUnique, sqliteConstraintPrimaryKey:
		return ErrConflict
	case sqliteConstraintForeignKey:
		return ErrNotFound
	}
	return err
}
