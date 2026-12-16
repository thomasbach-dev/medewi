package store

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/brew"
)

func f(v float64) *float64 { return &v }

func openTemp(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "brews.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, path
}

func TestRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	start := time.Date(2026, 11, 3, 8, 0, 0, 123456789, time.UTC)
	id, err := s.BeginBrew(ctx, start, Reported{})
	if err != nil {
		t.Fatal(err)
	}
	same := start.Add(250 * time.Millisecond)
	pts := []brew.Sample{
		{At: start, Temp: f(93.5), Setpoint: f(94), Pressure: f(1.5), Flow: f(0.5), Heat: f(20)},
		{At: same, Temp: f(93.6), Pressure: f(6)}, // nil Setpoint, Flow, Heat
		{At: same, Temp: f(93.7), Pressure: f(7)}, // same millisecond
	}
	if err := s.AddPoints(ctx, id, start, pts); err != nil {
		t.Fatal(err)
	}
	sum := brew.Summary{
		StartedAt: start, EndedAt: start.Add(28 * time.Second), Kind: brew.Shot,
		Duration: 28 * time.Second, PeakBar: 9.1, VolumeML: 36,
	}
	if err := s.FinishBrew(ctx, id, sum); err != nil {
		t.Fatal(err)
	}

	brews, err := s.Brews(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(brews) != 1 {
		t.Fatalf("got %d brews", len(brews))
	}
	b := brews[0]
	if b.ID != id || !b.StartedAt.Equal(start) || b.EndedAt == nil || !b.EndedAt.Equal(sum.EndedAt) ||
		b.Kind != "shot" || b.DurationS != 28 || b.PeakBar != 9.1 || b.VolumeML == nil || *b.VolumeML != 36 {
		t.Errorf("brew = %+v", b)
	}

	got, err := s.Points(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d points", len(got))
	}
	if got[0].TMs != 0 || got[1].TMs != 250 || got[2].TMs != 250 {
		t.Errorf("t_ms = %d %d %d", got[0].TMs, got[1].TMs, got[2].TMs)
	}
	if got[0].Temp == nil || *got[0].Temp != 93.5 || got[0].Heat == nil || *got[0].Heat != 20 {
		t.Errorf("point 0 = %+v", got[0])
	}
	if got[1].Setpoint != nil || got[1].Flow != nil || got[1].Heat != nil {
		t.Errorf("nil fields not preserved: %+v", got[1])
	}
	if got[1].Pressure == nil || *got[1].Pressure != 6 || got[2].Pressure == nil || *got[2].Pressure != 7 {
		t.Errorf("order lost: %+v %+v", got[1], got[2])
	}
}

// A run whose volume is unknown (Volume masked, no tick ratio; issue #67)
// stores NULL, not the part that was seen.
func TestUnknownVolumeIsNull(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	start := time.Date(2026, 11, 20, 5, 24, 16, 0, time.UTC)
	id, err := s.BeginBrew(ctx, start, Reported{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishBrew(ctx, id, brew.Summary{
		StartedAt: start, EndedAt: start.Add(20 * time.Second), Kind: brew.Flush,
		Duration: 20 * time.Second, VolumeML: 999, VolumeUnknown: true,
	}); err != nil {
		t.Fatal(err)
	}
	brews, err := s.Brews(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(brews) != 1 || brews[0].VolumeML != nil {
		t.Errorf("brews = %+v, want one with a nil volume", brews)
	}
}

func TestReopenKeepsData(t *testing.T) {
	ctx := context.Background()
	s, path := openTemp(t)
	if _, err := s.BeginBrew(ctx, time.Now(), Reported{}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s2.Close() }()
	brews, err := s2.Brews(ctx, 10)
	if err != nil || len(brews) != 1 {
		t.Fatalf("brews = %v, err = %v", brews, err)
	}
}

func TestCloseDangling(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	start := time.Date(2026, 11, 3, 8, 0, 0, 0, time.UTC)
	open, _ := s.BeginBrew(ctx, start, Reported{})
	done, _ := s.BeginBrew(ctx, start.Add(time.Hour), Reported{})
	if err := s.FinishBrew(ctx, done, brew.Summary{
		StartedAt: start.Add(time.Hour), EndedAt: start.Add(time.Hour + 20*time.Second), Kind: brew.Flush,
	}); err != nil {
		t.Fatal(err)
	}
	n, err := s.CloseDangling(ctx)
	if err != nil || n != 1 {
		t.Fatalf("n = %d, err = %v", n, err)
	}
	brews, _ := s.Brews(ctx, 10)
	for _, b := range brews {
		switch b.ID {
		case open:
			if b.Kind != "truncated-crash" || b.EndedAt == nil || !b.EndedAt.Equal(start) {
				t.Errorf("dangling = %+v", b)
			}
		case done:
			if b.Kind != "flush" {
				t.Errorf("finished brew touched: %+v", b)
			}
		}
	}
	if n, _ := s.CloseDangling(ctx); n != 0 {
		t.Errorf("second call n = %d", n)
	}
}

func TestBrewsLimitNewestFirst(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	base := time.Date(2026, 11, 3, 8, 0, 0, 0, time.UTC)
	var ids []int64
	for i := range 3 {
		id, err := s.BeginBrew(ctx, base.Add(time.Duration(i)*time.Hour), Reported{})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	got, err := s.Brews(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != ids[2] || got[1].ID != ids[1] {
		t.Errorf("got %+v", got)
	}
}

// LastClosedBrew skips an open brew; nil without a closed one.
func TestLastClosedBrew(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	if b, err := s.LastClosedBrew(ctx); err != nil || b != nil {
		t.Fatalf("empty store = %+v, %v; want nil", b, err)
	}
	base := time.Date(2026, 11, 3, 8, 0, 0, 0, time.UTC)
	if _, err := s.BeginBrew(ctx, base, Reported{}); err != nil {
		t.Fatal(err)
	}
	if b, err := s.LastClosedBrew(ctx); err != nil || b != nil {
		t.Fatalf("only an open brew = %+v, %v; want nil", b, err)
	}
	closed := closedBrew(t, s, base.Add(time.Hour), brew.Shot)
	if _, err := s.BeginBrew(ctx, base.Add(2*time.Hour), Reported{}); err != nil {
		t.Fatal(err)
	}
	if b, err := s.LastClosedBrew(ctx); err != nil || b == nil || b.ID != closed {
		t.Errorf("= %+v, %v; want brew %d", b, err, closed)
	}
}

// TestSetNotes: a note is stored, survives a reopen, can be changed and
// cleared, and leaves the rest of the brew alone.
func TestSetNotes(t *testing.T) {
	ctx := context.Background()
	s, path := openTemp(t)
	start := time.Date(2026, 11, 3, 8, 0, 0, 0, time.UTC)
	id, err := s.BeginBrew(ctx, start, Reported{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishBrew(ctx, id, brew.Summary{
		StartedAt: start, EndedAt: start.Add(28 * time.Second), Kind: brew.Shot,
		Duration: 28 * time.Second, PeakBar: 9.1, VolumeML: 36,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetNotes(ctx, id, "a bit sour, grind finer"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s2.Close() }()
	bs, err := s2.Brews(ctx, 1)
	if err != nil || len(bs) != 1 {
		t.Fatalf("brews = %v, err = %v", bs, err)
	}
	if b := bs[0]; b.Notes != "a bit sour, grind finer" || b.Kind != "shot" || b.DurationS != 28 || b.VolumeML == nil || *b.VolumeML != 36 {
		t.Errorf("brew = %+v", b)
	}
	for _, n := range []string{"balanced", ""} {
		if err := s2.SetNotes(ctx, id, n); err != nil {
			t.Fatal(err)
		}
		if bs, err := s2.Brews(ctx, 1); err != nil || bs[0].Notes != n {
			t.Errorf("after SetNotes(%q): brews = %+v, err = %v", n, bs, err)
		}
	}
}

func TestSetNotesUnknownBrew(t *testing.T) {
	s, _ := openTemp(t)
	if err := s.SetNotes(context.Background(), 42, "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestPointsUnknownBrew(t *testing.T) {
	s, _ := openTemp(t)
	if _, err := s.Points(context.Background(), 42); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v", err)
	}
}

// TestTimestampsSortAsText: started_at and ended_at are fixed-width UTC
// text, so ORDER BY on them is chronological.
func TestTimestampsSortAsText(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	base := time.Date(2026, 11, 3, 8, 0, 0, 0, time.UTC)
	early, err := s.BeginBrew(ctx, base, Reported{})
	if err != nil {
		t.Fatal(err)
	}
	late, err := s.BeginBrew(ctx, base.Add(500*time.Millisecond).In(time.FixedZone("CET", 3600)), Reported{})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, started_at FROM brews ORDER BY started_at`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var (
		ids  []int64
		txts []string
	)
	for rows.Next() {
		var (
			id  int64
			txt string
		)
		if err := rows.Scan(&id, &txt); err != nil {
			t.Fatal(err)
		}
		ids, txts = append(ids, id), append(txts, txt)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || ids[0] != early || ids[1] != late {
		t.Errorf("ORDER BY started_at = %v (%q), want [%d %d]", ids, txts, early, late)
	}
	if len(txts) == 2 && len(txts[0]) != len(txts[1]) {
		t.Errorf("timestamps differ in width: %q", txts)
	}
	got, err := s.Brews(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !got[0].StartedAt.Equal(base.Add(500*time.Millisecond)) || !got[1].StartedAt.Equal(base) {
		t.Errorf("round trip = %+v", got)
	}
}

func TestReleaseRoundTrip(t *testing.T) {
	s, path := openTemp(t)
	ctx := context.Background()
	if _, ok, err := s.Release(ctx); err != nil || ok {
		t.Fatalf("fresh Release = ok %v, %v; want none", ok, err)
	}
	t1 := time.Date(2026, 11, 8, 12, 0, 0, 123456789, time.UTC)
	t2 := t1.Add(time.Hour)
	if err := s.SetRelease(ctx, t1); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := s.Release(ctx); err != nil || !ok || !got.Equal(t1) || got.Location() != time.UTC {
		t.Fatalf("Release = %v, %v, %v; want %v", got, ok, err, t1)
	}
	if err := s.SetRelease(ctx, t2.In(time.FixedZone("x", 3600))); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := s.Release(ctx); err != nil || !ok || !got.Equal(t2) {
		t.Fatalf("Release after replace = %v, %v, %v; want %v", got, ok, err, t2)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if got, ok, err := s.Release(ctx); err != nil || !ok || !got.Equal(t2) {
		t.Fatalf("Release after reopen = %v, %v, %v; want %v", got, ok, err, t2)
	}
	for range 2 {
		if err := s.ClearRelease(ctx); err != nil {
			t.Fatal(err)
		}
		if _, ok, err := s.Release(ctx); err != nil || ok {
			t.Fatalf("Release after clear = ok %v, %v", ok, err)
		}
	}
}

func TestBeginBrewReported(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	pid := int64(7)
	if _, err := s.db.Exec(`INSERT INTO profiles (id, fields, label, name, origin, created_at)
		VALUES (7, 'x', 'TEST A', 'test a', 'machine', '2026-01-01T00:00:00.000000000Z')`); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 11, 3, 8, 0, 0, 0, time.UTC)
	full, err := s.BeginBrew(ctx, start, Reported{Label: "TEST A", SetpointC: f(93.5), ProfileID: &pid})
	if err != nil {
		t.Fatal(err)
	}
	empty, err := s.BeginBrew(ctx, start.Add(time.Hour), Reported{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Brew(ctx, full)
	if err != nil {
		t.Fatal(err)
	}
	if b.Reported.Label != "TEST A" || b.Reported.SetpointC == nil || *b.Reported.SetpointC != 93.5 ||
		b.Reported.ProfileID == nil || *b.Reported.ProfileID != 7 {
		t.Errorf("reported = %+v", b.Reported)
	}
	b, err = s.Brew(ctx, empty)
	if err != nil {
		t.Fatal(err)
	}
	if b.Reported.Label != "" || b.Reported.SetpointC != nil || b.Reported.ProfileID != nil {
		t.Errorf("empty reported = %+v", b.Reported)
	}
	if b.Link != "" || b.VersionID != nil || b.RecipeID != nil || b.VersionSeq != 0 ||
		b.CoffeeName != "" || b.DrinkName != "" || b.GramsInG != nil || b.GramsOutG != nil || b.SuggestedRecipeID != nil {
		t.Errorf("unlinked brew = %+v", b)
	}
}

func TestBrewLinkedNames(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	for _, q := range []string{
		`INSERT INTO coffees (id, name) VALUES (1, 'medium roast A')`,
		`INSERT INTO batches (id, coffee_id, opened_on) VALUES (1, 1, '2026-01-01')`,
		`INSERT INTO drinks (id, name) VALUES (1, 'espresso')`,
		`INSERT INTO recipes (id, batch_id, drink_id, created_at) VALUES (4, 1, 1, '2026-01-01T00:00:00.000000000Z')`,
		`INSERT INTO recipe_versions (id, recipe_id, seq, created_at, temperature_c, grind, target_out_g)
			VALUES (9, 4, 3, '2026-01-01T00:00:00.000000000Z', 93, '12', 36)`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	id, err := s.BeginBrew(ctx, time.Now(), Reported{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE brews SET recipe_version_id = 9, link = 'default', grams_in_g = 18,
		grams_out_g = 36.5, suggested_recipe_id = 4 WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	b, err := s.Brew(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if b.Link != "default" || b.VersionID == nil || *b.VersionID != 9 || b.RecipeID == nil || *b.RecipeID != 4 ||
		b.VersionSeq != 3 || b.CoffeeName != "medium roast A" || b.DrinkName != "espresso" ||
		b.GramsInG == nil || *b.GramsInG != 18 || b.GramsOutG == nil || *b.GramsOutG != 36.5 ||
		b.SuggestedRecipeID == nil || *b.SuggestedRecipeID != 4 {
		t.Errorf("brew = %+v", b)
	}
	bs, err := s.Brews(ctx, 10)
	if err != nil || len(bs) != 1 || bs[0].DrinkName != "espresso" {
		t.Errorf("Brews = %+v, %v", bs, err)
	}
}

func TestBrewsBetween(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	base := time.Date(2026, 11, 3, 8, 0, 0, 0, time.UTC)
	var ids []int64
	for i := range 4 {
		id, err := s.BeginBrew(ctx, base.Add(time.Duration(i)*time.Hour), Reported{})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	got := func(since, until *time.Time, limit int) []int64 {
		t.Helper()
		bs, err := s.BrewsBetween(ctx, since, until, limit)
		if err != nil {
			t.Fatal(err)
		}
		var out []int64
		for _, b := range bs {
			out = append(out, b.ID)
		}
		return out
	}
	eq := func(name string, g []int64, want ...int64) {
		t.Helper()
		if len(g) != len(want) {
			t.Errorf("%s: %v, want %v", name, g, want)
			return
		}
		for i := range g {
			if g[i] != want[i] {
				t.Errorf("%s: %v, want %v", name, g, want)
				return
			}
		}
	}
	since, until := base.Add(time.Hour), base.Add(2*time.Hour)
	eq("open", got(nil, nil, 10), ids[3], ids[2], ids[1], ids[0])
	eq("since inclusive, until exclusive", got(&since, &until, 10), ids[1])
	eq("since only", got(&since, nil, 10), ids[3], ids[2], ids[1])
	eq("until only", got(nil, &until, 10), ids[1], ids[0])
	eq("limit", got(nil, nil, 2), ids[3], ids[2])
	eq("limit with bounds", got(&since, &until, 1), ids[1])
}

func TestBrewBatchGramsIn(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	for _, q := range []string{
		`INSERT INTO coffees (id, name) VALUES (1, 'medium roast A')`,
		`INSERT INTO batches (id, coffee_id, opened_on, grams_in) VALUES (1, 1, '2026-01-01', 18.5)`,
		`INSERT INTO batches (id, coffee_id, opened_on) VALUES (2, 1, '2026-01-02')`,
		`INSERT INTO drinks (id, name) VALUES (1, 'espresso')`,
		`INSERT INTO recipes (id, batch_id, drink_id, created_at) VALUES (1, 1, 1, '2026-01-01T00:00:00.000000000Z')`,
		`INSERT INTO recipes (id, batch_id, drink_id, created_at) VALUES (2, 2, 1, '2026-01-01T00:00:00.000000000Z')`,
		`INSERT INTO recipe_versions (id, recipe_id, seq, created_at, temperature_c, grind, target_out_g)
			VALUES (1, 1, 1, '2026-01-01T00:00:00.000000000Z', 93, '12', 36)`,
		`INSERT INTO recipe_versions (id, recipe_id, seq, created_at, temperature_c, grind, target_out_g)
			VALUES (2, 2, 1, '2026-01-01T00:00:00.000000000Z', 93, '12', 36)`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	var ids [3]int64
	for i, version := range []any{1, 2, nil} {
		id, err := s.BeginBrew(ctx, time.Now(), Reported{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec(`UPDATE brews SET recipe_version_id = ? WHERE id = ?`, version, id); err != nil {
			t.Fatal(err)
		}
		ids[i] = id
	}
	// Linked to a batch with grams in, linked to one without, unlinked.
	for i, want := range []*float64{fp(18.5), nil, nil} {
		b, err := s.Brew(ctx, ids[i])
		if err != nil {
			t.Fatal(err)
		}
		if (b.BatchGramsInG == nil) != (want == nil) || want != nil && *b.BatchGramsInG != *want {
			t.Errorf("brew %d: BatchGramsInG = %v, want %v", ids[i], b.BatchGramsInG, want)
		}
	}
}

func TestBrewNotFound(t *testing.T) {
	s, _ := openTemp(t)
	if _, err := s.Brew(context.Background(), 99); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestHasPoints(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	start := time.Date(2026, 11, 3, 8, 0, 0, 0, time.UTC)
	id, err := s.BeginBrew(ctx, start, Reported{})
	if err != nil {
		t.Fatal(err)
	}
	if has, err := s.HasPoints(ctx, id); err != nil || has {
		t.Errorf("no points yet: %v, %v", has, err)
	}
	if err := s.AddPoints(ctx, id, start, []brew.Sample{{At: start, Pressure: f(1)}}); err != nil {
		t.Fatal(err)
	}
	if has, err := s.HasPoints(ctx, id); err != nil || !has {
		t.Errorf("one point: %v, %v", has, err)
	}
	if has, err := s.HasPoints(ctx, 99); err != nil || has {
		t.Errorf("unknown brew: %v, %v", has, err)
	}
}

func TestPointsFrom(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	start := time.Date(2026, 11, 3, 8, 0, 0, 0, time.UTC)
	id, err := s.BeginBrew(ctx, start, Reported{})
	if err != nil {
		t.Fatal(err)
	}
	// The second and third point share one millisecond.
	at := []time.Duration{0, 250, 250, 500, 750}
	var pts []brew.Sample
	for i, ms := range at {
		pts = append(pts, brew.Sample{At: start.Add(ms * time.Millisecond), Pressure: f(float64(i))})
	}
	if err := s.AddPoints(ctx, id, start, pts); err != nil {
		t.Fatal(err)
	}
	tms := func(from int) []int64 {
		t.Helper()
		got, err := s.PointsFrom(ctx, id, from)
		if err != nil {
			t.Fatalf("PointsFrom(%d): %v", from, err)
		}
		out := []int64{}
		for _, p := range got {
			out = append(out, p.TMs)
		}
		return out
	}
	for _, c := range []struct {
		from int
		want []int64
	}{
		{0, []int64{0, 250, 250, 500, 750}},
		{1, []int64{250, 250, 500, 750}},
		{2, []int64{250, 500, 750}},
		{3, []int64{500, 750}},
		{5, []int64{}},
		{9, []int64{}},
	} {
		if got := tms(c.from); !slices.Equal(got, c.want) {
			t.Errorf("from %d: t_ms = %v, want %v", c.from, got, c.want)
		}
	}
	// Stored order within the shared millisecond.
	got, err := s.PointsFrom(ctx, id, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Pressure == nil || *got[0].Pressure != 1 || got[1].Pressure == nil || *got[1].Pressure != 2 {
		t.Errorf("shared t_ms out of stored order: %v %v", got[0].Pressure, got[1].Pressure)
	}
	if _, err := s.PointsFrom(ctx, 42, 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown brew: %v, want ErrNotFound", err)
	}
}

func TestBrewCoffeeID(t *testing.T) {
	ctx := context.Background()
	s, b1, _, r1, _ := linkSetup(t)
	batch, err := s.Batch(ctx, b1)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetDefault(ctx, &r1); err != nil {
		t.Fatal(err)
	}
	linked := shotAt(t, s, at10(5, 0))
	link(t, s, linked, "default")
	if b := getBrew(t, s, linked); b.CoffeeID == nil || *b.CoffeeID != batch.CoffeeID {
		t.Errorf("linked CoffeeID = %v, want %d", b.CoffeeID, batch.CoffeeID)
	}
	open, err := s.BeginBrew(ctx, at10(6, 0), Reported{})
	if err != nil {
		t.Fatal(err)
	}
	if b := getBrew(t, s, open); b.CoffeeID != nil {
		t.Errorf("unlinked CoffeeID = %v, want nil", b.CoffeeID)
	}
}

// BrewsPage skips an open brew, goes newest first and honours the offset.
func TestBrewsPage(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	base := time.Date(2026, 11, 3, 8, 0, 0, 0, time.UTC)
	var ids []int64
	for i := range 3 {
		ids = append(ids, closedBrew(t, s, base.Add(time.Duration(i)*time.Hour), brew.Shot))
	}
	if _, err := s.BeginBrew(ctx, base.Add(5*time.Hour), Reported{}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		offset, limit int
		want          []int64
	}{
		{0, 10, []int64{ids[2], ids[1], ids[0]}},
		{0, 2, []int64{ids[2], ids[1]}},
		{2, 2, []int64{ids[0]}},
		{3, 2, nil},
	} {
		got, err := s.BrewsPage(ctx, c.offset, c.limit)
		if err != nil {
			t.Fatal(err)
		}
		var have []int64
		for _, b := range got {
			have = append(have, b.ID)
		}
		if !slices.Equal(have, c.want) {
			t.Errorf("offset %d limit %d: %v, want %v", c.offset, c.limit, have, c.want)
		}
	}
}
