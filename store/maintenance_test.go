package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/maintenance"
)

// v5File builds a database as version 5 of the schema wrote it, with a
// brew.
func v5File(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "v5.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		schema, schemaV2, schemaV3, schemaV4, schemaV5,
		`PRAGMA user_version = 5`,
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

// The step to version 6 adds the maintenance table and keeps the data.
func TestOpenUpgradesV5(t *testing.T) {
	s, err := Open(v5File(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if v := userVersion(t, s.db); v != 6 {
		t.Fatalf("user_version = %d, want 6", v)
	}
	ctx := context.Background()
	b, err := s.Brew(ctx, 1)
	if err != nil || b.Notes != "old" {
		t.Fatalf("brew = %+v, %v", b, err)
	}
	es, err := s.Maintenance(ctx, MaintenanceFilter{})
	if err != nil || len(es) != 0 {
		t.Fatalf("entries = %v, %v", es, err)
	}
}

func TestFreshDatabaseHasMaintenance(t *testing.T) {
	s, _ := openTemp(t)
	if v := userVersion(t, s.db); v != 6 {
		t.Fatalf("user_version = %d, want 6", v)
	}
	if _, err := s.AddMaintenance(context.Background(), maintenance.Descale, time.Now(), "", time.Now()); err != nil {
		t.Fatal(err)
	}
}

var (
	zoneA = time.FixedZone("A", 2*3600)
	zoneB = time.FixedZone("B", -5*3600)
)

func TestMaintenanceAddGetUpdateDelete(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	done := time.Date(2026, 12, 1, 9, 30, 0, 0, zoneA)
	made := time.Date(2026, 12, 2, 20, 0, 0, 0, zoneB)
	id, err := s.AddMaintenance(ctx, maintenance.Descale, done, "citric acid", made)
	if err != nil {
		t.Fatal(err)
	}
	e, err := s.MaintenanceEntry(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if e.ID != id || e.Kind != maintenance.Descale || !e.DoneAt.Equal(done) || e.Note != "citric acid" || !e.CreatedAt.Equal(made) {
		t.Fatalf("entry = %+v", e)
	}
	if _, off := e.DoneAt.Zone(); off != 0 {
		t.Errorf("DoneAt zone offset %d, want UTC as stored", off)
	}

	e.Kind = maintenance.WaterFilter
	e.DoneAt = done.Add(-48 * time.Hour)
	e.Note = ""
	e.CreatedAt = time.Time{} // never written
	if err := s.UpdateMaintenance(ctx, e); err != nil {
		t.Fatal(err)
	}
	got, _ := s.MaintenanceEntry(ctx, id)
	if got.Kind != maintenance.WaterFilter || !got.DoneAt.Equal(done.Add(-48*time.Hour)) || got.Note != "" || !got.CreatedAt.Equal(made) {
		t.Fatalf("after update = %+v", got)
	}

	if err := s.DeleteMaintenance(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MaintenanceEntry(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("after delete err = %v", err)
	}
	for name, err := range map[string]error{
		"update": s.UpdateMaintenance(ctx, MaintenanceEntry{ID: id, Kind: maintenance.Descale, DoneAt: done}),
		"delete": s.DeleteMaintenance(ctx, id),
	} {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("%s of a missing entry: err = %v", name, err)
		}
	}
}

func TestMaintenanceRefusesUnknownKind(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	now := time.Now()
	if _, err := s.AddMaintenance(ctx, "backflush", now, "", now); err == nil || !strings.Contains(err.Error(), "unknown maintenance kind") {
		t.Errorf("add err = %v", err)
	}
	id, _ := s.AddMaintenance(ctx, maintenance.Descale, now, "", now)
	if err := s.UpdateMaintenance(ctx, MaintenanceEntry{ID: id, Kind: "x", DoneAt: now}); err == nil {
		t.Error("update accepted an unknown kind")
	}
	if _, err := s.Maintenance(ctx, MaintenanceFilter{Kind: "x"}); err == nil {
		t.Error("list accepted an unknown kind")
	}
	if e, _ := s.MaintenanceEntry(ctx, id); e.Kind != maintenance.Descale {
		t.Errorf("entry changed: %+v", e)
	}
}

func TestMaintenanceListFilters(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	base := time.Date(2026, 12, 1, 12, 0, 0, 0, zoneA)
	add := func(k maintenance.Kind, d int) int64 {
		id, err := s.AddMaintenance(ctx, k, base.AddDate(0, 0, d), "", base)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	a := add(maintenance.Descale, 0)
	b := add(maintenance.WaterFilter, 1)
	c := add(maintenance.Descale, 5)
	// Entered later than c, done earlier than b: sorted by when it was done.
	d := add(maintenance.GroupGasket, 3)
	ids := func(es []MaintenanceEntry) []int64 {
		out := []int64{}
		for _, e := range es {
			out = append(out, e.ID)
		}
		return out
	}
	same := func(got, want []int64) bool {
		if len(got) != len(want) {
			return false
		}
		for i := range got {
			if got[i] != want[i] {
				return false
			}
		}
		return true
	}
	since := base.AddDate(0, 0, 1)
	until := base.AddDate(0, 0, 5)
	for name, tc := range map[string]struct {
		f    MaintenanceFilter
		want []int64
	}{
		"all, newest first":   {MaintenanceFilter{}, []int64{c, d, b, a}},
		"kind":                {MaintenanceFilter{Kind: maintenance.Descale}, []int64{c, a}},
		"since inclusive":     {MaintenanceFilter{Since: &since}, []int64{c, d, b}},
		"until exclusive":     {MaintenanceFilter{Until: &until}, []int64{d, b, a}},
		"window and kind":     {MaintenanceFilter{Kind: maintenance.Descale, Since: &since}, []int64{c}},
		"limit":               {MaintenanceFilter{Limit: 2}, []int64{c, d}},
		"since in other zone": {MaintenanceFilter{Since: ptr(since.In(zoneB))}, []int64{c, d, b}},
	} {
		got, err := s.Maintenance(ctx, tc.f)
		if err != nil || !same(ids(got), tc.want) {
			t.Errorf("%s: got %v, %v; want %v", name, ids(got), err, tc.want)
		}
	}
}

func ptr[T any](v T) *T { return &v }

func TestMaintenanceLast(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	last, err := s.MaintenanceLast(ctx)
	if err != nil || len(last) != 0 {
		t.Fatalf("empty: %v, %v", last, err)
	}
	base := time.Date(2026, 12, 1, 12, 0, 0, 0, zoneA)
	old, _ := s.AddMaintenance(ctx, maintenance.Descale, base, "", base)
	newer, _ := s.AddMaintenance(ctx, maintenance.Descale, base.Add(48*time.Hour), "", base)
	_, _ = s.AddMaintenance(ctx, maintenance.Descale, base.Add(24*time.Hour), "", base.Add(72*time.Hour))
	one, _ := s.AddMaintenance(ctx, maintenance.WaterFilter, base, "", base)
	last, err = s.MaintenanceLast(ctx)
	if err != nil || len(last) != 2 {
		t.Fatalf("last = %v, %v", last, err)
	}
	if last[maintenance.Descale].ID != newer || last[maintenance.WaterFilter].ID != one {
		t.Errorf("last = %+v (old %d)", last, old)
	}
}
