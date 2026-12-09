package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func userVersion(t *testing.T, db *sql.DB) int {
	t.Helper()
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestOpenFreshIsVersion3(t *testing.T) {
	s, path := openTemp(t)
	if v := userVersion(t, s.db); v != schemaUserVersion {
		t.Fatalf("user_version = %d, want %d", v, schemaUserVersion)
	}
	for _, name := range []string{
		"brews", "brew_points", "machine_release", "apply",
		"roasters", "coffees", "drinks", "batches", "recipes", "recipe_versions",
		"profiles", "machine_reads",
	} {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&n); err != nil || n != 1 {
			t.Errorf("table %q: count %d, %v; want 1", name, n, err)
		}
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'schema_version'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("schema_version tables = %d, %v; want 0", n, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s2.Close() }()
	if v := userVersion(t, s2.db); v != schemaUserVersion {
		t.Fatalf("user_version after reopen = %d, want 3", v)
	}
}

func fileSum(t *testing.T, path string) [sha256.Size]byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		t.Fatal(err)
	}
	var sum [sha256.Size]byte
	copy(sum[:], h.Sum(nil))
	return sum
}

func TestOpenRefusesOldSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE schema_version (version INTEGER NOT NULL)`,
		`INSERT INTO schema_version VALUES (3)`,
		`CREATE TABLE brews (id INTEGER PRIMARY KEY, started_at TEXT NOT NULL)`,
		`INSERT INTO brews (id, started_at) VALUES (1, '2026-01-01T00:00:00.000000000Z')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	sum := fileSum(t, path)

	s, err := Open(path)
	if err == nil {
		_ = s.Close()
		t.Fatal("Open accepted the old schema")
	}
	if !errors.Is(err, ErrOldSchema) {
		t.Errorf("err = %v, want ErrOldSchema", err)
	}
	if !strings.Contains(err.Error(), path) {
		t.Errorf("err %q does not name %q", err, path)
	}
	if fileSum(t, path) != sum {
		t.Error("the old database file changed")
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s exists (stat err %v)", path+suffix, err)
		}
	}
}

func TestOpenRefusesUnknownVersion(t *testing.T) {
	s, path := openTemp(t)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version = 7`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	s2, err := Open(path)
	if err == nil {
		_ = s2.Close()
		t.Fatal("Open accepted user_version 7")
	}
	if !strings.Contains(err.Error(), "unsupported schema version 7 (want 4)") {
		t.Errorf("err = %v", err)
	}
}

func TestOpenRefusesForeignTables(t *testing.T) {
	path := filepath.Join(t.TempDir(), "foreign.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE other (x INTEGER)`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	s, err := Open(path)
	if err == nil {
		_ = s.Close()
		t.Fatal("Open accepted a foreign database")
	}
	if !strings.Contains(err.Error(), "unsupported schema version 0 (want 4)") {
		t.Errorf("err = %v", err)
	}
	db, err = sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("tables = %d, %v; want only \"other\"", n, err)
	}
}

func TestRecipeVersionsAreFixed(t *testing.T) {
	s, _ := openTemp(t)
	for _, q := range []string{
		`INSERT INTO coffees (id, name) VALUES (1, 'house blend')`,
		`INSERT INTO batches (id, coffee_id, opened_on) VALUES (1, 1, '2026-01-01')`,
		`INSERT INTO drinks (id, name) VALUES (1, 'espresso')`,
		`INSERT INTO recipes (id, batch_id, drink_id, created_at) VALUES (1, 1, 1, '2026-01-01T00:00:00.000000000Z')`,
		`INSERT INTO recipe_versions (id, recipe_id, seq, created_at, temperature_c, grind, target_out_g)
			VALUES (1, 1, 1, '2026-01-01T00:00:00.000000000Z', 93, '12', 36)`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(`UPDATE recipe_versions SET grind = 'x'`); err == nil || !strings.Contains(err.Error(), "never changed") {
		t.Errorf("UPDATE err = %v, want \"never changed\"", err)
	}
	if _, err := s.db.Exec(`DELETE FROM recipe_versions`); err == nil || !strings.Contains(err.Error(), "never deleted") {
		t.Errorf("DELETE err = %v, want \"never deleted\"", err)
	}
}

func TestConstraintErr(t *testing.T) {
	s, _ := openTemp(t)
	if _, err := s.db.Exec(`INSERT INTO drinks (name) VALUES ('espresso')`); err != nil {
		t.Fatal(err)
	}
	_, err := s.db.Exec(`INSERT INTO drinks (name) VALUES ('ESPRESSO')`)
	if got := constraintErr(err); !errors.Is(got, ErrConflict) {
		t.Errorf("unique: constraintErr = %v, want ErrConflict", got)
	}
	_, err = s.db.Exec(`INSERT INTO drinks (id, name) VALUES (1, 'lungo')`)
	if got := constraintErr(err); !errors.Is(got, ErrConflict) {
		t.Errorf("primary key: constraintErr = %v, want ErrConflict", got)
	}
	_, err = s.db.Exec(`INSERT INTO batches (coffee_id, opened_on) VALUES (999, '2026-01-01')`)
	if got := constraintErr(err); !errors.Is(got, ErrNotFound) {
		t.Errorf("foreign key: constraintErr = %v, want ErrNotFound", got)
	}
	if got := constraintErr(io.EOF); got != io.EOF {
		t.Errorf("constraintErr(io.EOF) = %v", got)
	}
}

// buildOldWAL writes a database the way the previous Open did: WAL mode, a
// schema_version table, an apply table with an open row. With uncheckpointed
// set, the main file is copied together with its -wal while the writer is
// still open, so the schema lives in the -wal only (as after a crash); the
// copy has no -shm.
func buildOldWAL(t *testing.T, uncheckpointed bool) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "old.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint(0)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	for _, q := range []string{
		`CREATE TABLE schema_version (version INTEGER NOT NULL)`,
		`INSERT INTO schema_version VALUES (3)`,
		`CREATE TABLE brews (id INTEGER PRIMARY KEY, started_at TEXT NOT NULL)`,
		`INSERT INTO brews (id, started_at) VALUES (1, '2026-01-01T00:00:00.000000000Z')`,
		`CREATE TABLE apply (id INTEGER PRIMARY KEY CHECK (id = 1), apply_id TEXT NOT NULL, state TEXT NOT NULL,
			old_image BLOB NOT NULL, new_image BLOB NOT NULL, doc BLOB NOT NULL, updated TEXT NOT NULL)`,
		`INSERT INTO apply VALUES (1, 'abc', 'failed', x'01', x'02', x'03', '2026-01-01T00:00:00.000000000Z')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if !uncheckpointed {
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		return path
	}
	defer func() { _ = db.Close() }()
	copyPath := filepath.Join(t.TempDir(), "old.db")
	for _, suffix := range []string{"", "-wal"} {
		b, err := os.ReadFile(path + suffix)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(copyPath+suffix, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return copyPath
}

// A real old database is in WAL mode. The main file must stay byte for byte
// the same and the -wal must keep its data; side files may exist afterwards.
func TestOpenRefusesOldSchemaWAL(t *testing.T) {
	for name, uncheckpointed := range map[string]bool{"checkpointed": false, "uncheckpointed": true} {
		t.Run(name, func(t *testing.T) {
			path := buildOldWAL(t, uncheckpointed)
			sum := fileSum(t, path)
			var walBefore []byte
			if uncheckpointed {
				var err error
				if walBefore, err = os.ReadFile(path + "-wal"); err != nil {
					t.Fatal(err)
				}
			}
			s, err := Open(path)
			if err == nil {
				_ = s.Close()
				t.Fatal("Open accepted the old schema")
			}
			if !errors.Is(err, ErrOldSchema) {
				t.Fatalf("err = %v, want ErrOldSchema", err)
			}
			if fileSum(t, path) != sum {
				t.Error("the main file changed")
			}
			if uncheckpointed {
				walAfter, err := os.ReadFile(path + "-wal")
				if err != nil || !bytes.HasPrefix(walAfter, walBefore) {
					t.Errorf("the -wal lost data (err %v)", err)
				}
			}
		})
	}
}

// A directory the daemon cannot write to must still give the old-schema
// message, not a generic read error.
func TestOpenRefusesOldSchemaWALReadOnlyDir(t *testing.T) {
	path := buildOldWAL(t, false)
	dir := filepath.Dir(path)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if f, err := os.Create(filepath.Join(dir, "probe")); err == nil { // running as root
		_ = f.Close()
		t.Skip("directory is writable despite mode 0500")
	}
	sum := fileSum(t, path)
	s, err := Open(path)
	if err == nil {
		_ = s.Close()
		t.Fatal("Open accepted the old schema")
	}
	if !errors.Is(err, ErrOldSchema) {
		t.Fatalf("err = %v, want ErrOldSchema", err)
	}
	if fileSum(t, path) != sum {
		t.Error("the main file changed")
	}
}

// An old medewid started once on a new database adds a schema_version
// table and leaves user_version alone; that file is still of the new schema.
func TestOpenAcceptsNewDatabaseWithStraySchemaVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddDrink(context.Background(), "cappuccino"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE schema_version (version INTEGER NOT NULL)`,
		`INSERT INTO schema_version VALUES (3)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = s.Close() }()
	drinks, err := s.Drinks(context.Background())
	if err != nil || len(drinks) != 1 || drinks[0].Name != "cappuccino" {
		t.Errorf("drinks = %v, %v", drinks, err)
	}
}

// v1File builds a database as version 1 of the schema wrote it.
func v1File(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "v1.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		schema,
		`PRAGMA user_version = 1`,
		`INSERT INTO coffees (id, name) VALUES (1, 'house blend')`,
		`INSERT INTO batches (id, coffee_id, opened_on) VALUES (1, 1, '2026-01-01')`,
		`INSERT INTO drinks (id, name) VALUES (1, 'espresso')`,
		`INSERT INTO recipes (id, batch_id, drink_id, created_at) VALUES (1, 1, 1, '2026-01-01T00:00:00.000000000Z')`,
		`INSERT INTO recipe_versions (id, recipe_id, seq, created_at, temperature_c, grind, target_out_g)
			VALUES (1, 1, 1, '2026-01-01T00:00:00.000000000Z', 93, '12', 36)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOpenUpgradesV1(t *testing.T) {
	path := v1File(t)
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if v := userVersion(t, s.db); v != schemaUserVersion {
		t.Fatalf("user_version = %d, want %d", v, schemaUserVersion)
	}
	var grind string
	var profile sql.NullInt64
	if err := s.db.QueryRow(`SELECT grind, profile_id FROM recipe_versions WHERE id = 1`).Scan(&grind, &profile); err != nil {
		t.Fatal(err)
	}
	if grind != "12" || profile.Valid {
		t.Errorf("row = %q, %v; want \"12\" and a NULL profile", grind, profile)
	}
	for _, name := range []string{"profiles", "machine_reads"} {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&n); err != nil || n != 1 {
			t.Errorf("table %q: count %d, %v; want 1", name, n, err)
		}
	}
}

func TestOpenRefusesNewer(t *testing.T) {
	path := v1File(t)
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version = 5`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	s, err := Open(path)
	if err == nil {
		_ = s.Close()
		t.Fatal("Open accepted user_version 5")
	}
	if !strings.Contains(err.Error(), "unsupported schema version 5 (want 4)") {
		t.Errorf("err = %v", err)
	}
}

// v2File builds a database as version 2 of the schema wrote it, with a
// brew.
func v2File(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "v2.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		schema,
		schemaV2,
		`PRAGMA user_version = 2`,
		`INSERT INTO brews (id, started_at, notes) VALUES (1, '2026-01-01T08:00:00.000000000Z', 'old')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOpenUpgradesV2(t *testing.T) {
	s, err := Open(v2File(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if v := userVersion(t, s.db); v != schemaUserVersion {
		t.Fatalf("user_version = %d, want %d", v, schemaUserVersion)
	}
	b, err := s.Brew(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if b.Notes != "old" || b.Link != "" || b.VersionID != nil || b.Reported != (Reported{}) || b.GramsInG != nil {
		t.Errorf("brew = %+v", b)
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM choice WHERE id = 1 AND default_recipe_id IS NULL
		AND next_recipe_id IS NULL AND next_set_at IS NULL`).Scan(&n); err != nil || n != 1 {
		t.Errorf("choice rows = %d, %v; want 1", n, err)
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM choice`).Scan(&n); err != nil || n != 1 {
		t.Errorf("choice has %d rows, %v; want 1", n, err)
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM brews WHERE link_checked_at IS NULL`).Scan(&n); err != nil || n != 1 {
		t.Errorf("brews with no link_checked_at = %d, %v; want 1", n, err)
	}
}

func TestOpenUpgradesV1ToV3(t *testing.T) {
	s, err := Open(v1File(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if v := userVersion(t, s.db); v != schemaUserVersion {
		t.Fatalf("user_version = %d, want %d", v, schemaUserVersion)
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM choice`).Scan(&n); err != nil || n != 1 {
		t.Errorf("choice has %d rows, %v; want 1", n, err)
	}
	if _, err := s.db.Exec(`SELECT recipe_version_id, link, reported_label, reported_setpoint_c,
		reported_profile_id, grams_in_g, grams_out_g, suggested_recipe_id, link_checked_at FROM brews`); err != nil {
		t.Error(err)
	}
}

// Every transaction of the store takes the write lock at BEGIN, so a
// read-then-write transaction waits for another writer under the busy
// timeout instead of failing at its first write: another connection
// cannot write while one is open, and the transaction's own write goes
// through after another connection wrote between its read and its write.
func TestTransactionsTakeTheWriteLockAtBegin(t *testing.T) {
	ctx := context.Background()
	s, path := openTemp(t)
	other, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(0)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })
	other.SetMaxOpenConns(1)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM drinks`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if _, err := other.ExecContext(ctx, `INSERT INTO drinks (name) VALUES ('Lungo')`); err == nil {
		t.Error("another connection wrote while a store transaction was open")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO drinks (name) VALUES ('Espresso')`); err != nil {
		t.Fatalf("the store transaction's write: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}
