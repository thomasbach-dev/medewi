package store

import (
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

func TestOpenFreshIsVersion1(t *testing.T) {
	s, path := openTemp(t)
	if v := userVersion(t, s.db); v != 1 {
		t.Fatalf("user_version = %d, want 1", v)
	}
	for _, name := range []string{
		"brews", "brew_points", "machine_release", "apply",
		"roasters", "coffees", "drinks", "batches", "recipes", "recipe_versions",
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
	if v := userVersion(t, s2.db); v != 1 {
		t.Fatalf("user_version after reopen = %d, want 1", v)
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
	if !strings.Contains(err.Error(), "unsupported schema version 7 (want 1)") {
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
	if !strings.Contains(err.Error(), "unsupported schema version 0 (want 1)") {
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
