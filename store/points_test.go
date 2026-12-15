package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/brew"
)

// v4File builds a database as version 4 of the schema wrote it, with a
// brew and two points.
func v4File(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "v4.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		schema,
		schemaV2,
		schemaV3,
		schemaV4,
		`PRAGMA user_version = 4`,
		`INSERT INTO brews (id, started_at, notes) VALUES (1, '2026-01-01T08:00:00.000000000Z', 'old')`,
		`INSERT INTO brew_points (brew_id, seq, t_ms, temp, setpoint, pressure, flow, heat)
			VALUES (1, 0, 0, 93.5, 94, 1.5, 0.5, 20), (1, 1, 250, 93.6, NULL, 6, NULL, NULL)`,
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

// The step to version 5 adds the pressure setpoint, the volume and the
// ticks; old points keep their values and have NULL in the new columns.
func TestOpenUpgradesV4(t *testing.T) {
	s, err := Open(v4File(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if v := userVersion(t, s.db); v != schemaUserVersion {
		t.Fatalf("user_version = %d, want %d", v, schemaUserVersion)
	}
	got, err := s.Points(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].TMs != 0 || got[1].TMs != 250 ||
		got[0].Temp == nil || *got[0].Temp != 93.5 || got[0].Heat == nil || *got[0].Heat != 20 ||
		got[1].Pressure == nil || *got[1].Pressure != 6 || got[1].Setpoint != nil {
		t.Fatalf("points = %+v", got)
	}
	for i, p := range got {
		if p.PressureSP != nil || p.Volume != nil || p.Ticks != nil {
			t.Errorf("point %d: new columns %v %v %v, want NULL", i, p.PressureSP, p.Volume, p.Ticks)
		}
	}
}

// A shot stores the pressure setpoint, the volume and the ticks; a flush
// has no pressure setpoint; above 999 ml the Volume field reads ?, the
// recorder derives the volume from the ticks, and the point stores NULL
// for it and the ticks as read.
func TestPointsNewColumns(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	start := time.Date(2026, 11, 3, 8, 0, 0, 0, time.UTC)
	id, err := s.BeginBrew(ctx, start, Reported{})
	if err != nil {
		t.Fatal(err)
	}
	pts := []brew.Sample{
		{At: start, Pressure: f(2), PressureSP: f(2.5), Volume: f(3), Ticks: f(6)},
		{At: start.Add(time.Second), Pressure: f(1)},                                           // flush: nothing masked stored
		{At: start.Add(2 * time.Second), Volume: f(1200), VolumeDerived: true, Ticks: f(2400)}, // derived
		{At: start.Add(3 * time.Second), Volume: f(999), Ticks: f(99999), PressureSP: f(0)},    // a zero is a value
	}
	if err := s.AddPoints(ctx, id, start, pts); err != nil {
		t.Fatal(err)
	}
	got, err := s.Points(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 {
		t.Fatalf("got %d points", len(got))
	}
	if p := got[0]; p.PressureSP == nil || *p.PressureSP != 2.5 || p.Volume == nil || *p.Volume != 3 || p.Ticks == nil || *p.Ticks != 6 {
		t.Errorf("shot point = %+v", p)
	}
	if p := got[1]; p.PressureSP != nil || p.Volume != nil || p.Ticks != nil {
		t.Errorf("flush point = %+v, want NULLs", p)
	}
	if p := got[2]; p.Volume != nil || p.Ticks == nil || *p.Ticks != 2400 {
		t.Errorf("derived point = %+v, want no volume and 2400 ticks", p)
	}
	if p := got[3]; p.PressureSP == nil || *p.PressureSP != 0 || p.Volume == nil || *p.Volume != 999 || p.Ticks == nil || *p.Ticks != 99999 {
		t.Errorf("last point = %+v", p)
	}
	var typ string
	if err := s.db.QueryRow(`SELECT typeof(ticks) FROM brew_points WHERE brew_id = ? AND seq = 0`, id).Scan(&typ); err != nil || typ != "integer" {
		t.Errorf("ticks stored as %q, %v; want integer", typ, err)
	}
}
