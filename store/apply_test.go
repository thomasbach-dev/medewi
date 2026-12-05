package store

import (
	"bytes"
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestApplyNone(t *testing.T) {
	s, _ := openTemp(t)
	if _, ok, err := s.Apply(context.Background()); err != nil || ok {
		t.Fatalf("Apply = ok %v, %v; want none", ok, err)
	}
}

func TestApplyRoundTrip(t *testing.T) {
	s, path := openTemp(t)
	ctx := context.Background()
	rec := ApplyRecord{
		ID:       "a1",
		State:    "running",
		OldImage: bytes.Repeat([]byte{0x01, 0xff}, 2048),
		NewImage: bytes.Repeat([]byte{0x00, 0x7f}, 2048),
		Doc:      []byte(`{"id":"a1","steps":[]}`),
		Updated:  time.Date(2026, 12, 5, 10, 0, 0, 123456789, time.UTC),
	}
	if err := s.SaveApply(ctx, rec); err != nil {
		t.Fatal(err)
	}
	check := func(s *Store, want ApplyRecord) {
		t.Helper()
		got, ok, err := s.Apply(ctx)
		if err != nil || !ok {
			t.Fatalf("Apply = ok %v, %v", ok, err)
		}
		if got.ID != want.ID || got.State != want.State ||
			!bytes.Equal(got.OldImage, want.OldImage) || !bytes.Equal(got.NewImage, want.NewImage) ||
			!bytes.Equal(got.Doc, want.Doc) || !got.Updated.Equal(want.Updated) || got.Updated.Location() != time.UTC {
			t.Fatalf("Apply = %+v, want %+v", got, want)
		}
	}
	check(s, rec)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	check(s2, rec)
}

func TestApplyEmptyImages(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	rec := ApplyRecord{ID: "a2", State: "open", Doc: []byte(`{}`), Updated: time.Unix(1, 0).UTC()}
	if err := s.SaveApply(ctx, rec); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.Apply(ctx)
	if err != nil || !ok || len(got.OldImage) != 0 || len(got.NewImage) != 0 {
		t.Fatalf("Apply = %+v, %v, %v", got, ok, err)
	}
}

func TestApplyReplace(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	t1 := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	first := ApplyRecord{ID: "a1", State: "running", OldImage: []byte{1}, NewImage: []byte{2}, Doc: []byte(`{"n":1}`), Updated: t1}
	second := ApplyRecord{ID: "a2", State: "closed", OldImage: []byte{3}, NewImage: []byte{4}, Doc: []byte(`{"n":2}`), Updated: t1.Add(time.Minute)}
	for _, r := range []ApplyRecord{first, second} {
		if err := s.SaveApply(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	got, ok, err := s.Apply(ctx)
	if err != nil || !ok || got.ID != "a2" || got.State != "closed" || !bytes.Equal(got.Doc, second.Doc) ||
		!bytes.Equal(got.OldImage, []byte{3}) || !got.Updated.Equal(second.Updated) {
		t.Fatalf("Apply = %+v, %v, %v; want the second record", got, ok, err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM apply`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows = %d, %v; want 1", n, err)
	}
}

func TestMigrateV2ToV3(t *testing.T) {
	path := filepath.Join(t.TempDir(), "brews.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		schemaV1,
		schemaV2,
		`INSERT INTO schema_version VALUES (2)`,
		`INSERT INTO brews (id, started_at, ended_at, kind) VALUES (1, '2026-01-01T00:00:00.000000000Z', '2026-01-01T00:00:01.000000000Z', 'shot')`,
		`INSERT INTO brew_points (brew_id, seq, t_ms) VALUES (1, 0, 0)`,
		`INSERT INTO machine_release (id, until) VALUES (1, '2026-01-02T00:00:00.000000000Z')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()

	for range 2 { // the second Open checks idempotence
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		if brews, err := s.Brews(ctx, 10); err != nil || len(brews) != 1 || brews[0].ID != 1 {
			t.Fatalf("Brews = %+v, %v; want brew 1", brews, err)
		}
		if pts, err := s.Points(ctx, 1); err != nil || len(pts) != 1 {
			t.Fatalf("Points = %v, %v; want 1 point", pts, err)
		}
		want := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
		if got, ok, err := s.Release(ctx); err != nil || !ok || !got.Equal(want) {
			t.Fatalf("Release = %v, %v, %v; want %v", got, ok, err, want)
		}
		if _, ok, err := s.Apply(ctx); err != nil || ok {
			t.Fatalf("Apply = ok %v, %v; want none", ok, err)
		}
		var v int
		if err := s.db.QueryRow(`SELECT MAX(version) FROM schema_version`).Scan(&v); err != nil || v != 3 {
			t.Fatalf("version = %d, %v; want 3", v, err)
		}
		_ = s.Close()
	}
}
