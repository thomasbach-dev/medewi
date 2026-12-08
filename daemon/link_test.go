package daemon

import (
	"database/sql"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/backup/backuptest"
	"github.com/thomasbach-dev/medewi/brew"
	"github.com/thomasbach-dev/medewi/leva"
	"github.com/thomasbach-dev/medewi/store"
)

// linkClock is the daemon's clock in the link tests: when a link is
// decided.
var linkClock = time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)

// labelSpec is testSpec with the Selected profile field (nine characters
// at offset 52 of testSpec's lines).
func labelSpec() *leva.RecordSpec {
	spec := testSpec()
	spec.Values = append(spec.Values, leva.ValueSpec{Index: 40, Name: "Selected profile", At: 52, Len: 9, Type: leva.String})
	return spec
}

// withLabel appends the Selected profile field sel to l.
func withLabel(l []byte, sel string) []byte {
	out := append(append([]byte(nil), l...), ' ')
	return append(out, fmt.Sprintf("%-9s", sel)...)
}

// labelledShot is shotLines(psp) with sel as the selected profile, but
// the idle lines before the pump starts select "TEST B" at setpoint 91:
// the brew must take the values of the report that opened it.
func labelledShot(sel string, psp float64) [][]byte {
	ls := shotLines(psp)
	out := make([][]byte, len(ls))
	for i, l := range ls {
		if i < 4 {
			out[i] = withLabel(line('-', "PID", 93, 91, 0, -1, 0, 0), "TEST B")
			continue
		}
		out[i] = withLabel(l, sel)
	}
	return out
}

// storeRead stores a read of img in st, as a daemon does.
func storeRead(t *testing.T, st *store.Store, img []byte) store.MachineRead {
	t.Helper()
	r, _, err := New(daemonConfig("127.0.0.1:1", st)).recordRead(img, "3.2", "request")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// runLabelled runs a daemon with labelSpec on lines and waits for the
// sentinel. It returns the one stored brew.
func runLabelled(t *testing.T, st *store.Store, lines [][]byte) store.Brew {
	t.Helper()
	cfg := simConfig(lines)
	cfg.Once = true
	s := startSim(t, cfg)
	dcfg := daemonConfig(s.Addr().String(), st)
	dcfg.Spec = labelSpec()
	d, _ := runDaemon(t, dcfg, func(tn *tuning) { tn.now = func() time.Time { return linkClock } })
	waitSentinel(t, d)
	bs := brews(t, st)
	if len(bs) != 1 || bs[0].EndedAt == nil {
		t.Fatalf("brews = %+v, want one closed brew", bs)
	}
	return bs[0]
}

func TestBrewRecordsReported(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	r := storeRead(t, st, profileImage())
	b := runLabelled(t, st, labelledShot("TEST A", 9))
	rep := b.Reported
	if rep.Label != "TEST A" || rep.SetpointC == nil || *rep.SetpointC != 93 {
		t.Errorf("reported %q, setpoint %v; want TEST A at 93", rep.Label, rep.SetpointC)
	}
	want := r.Slots[0].ProfileID
	if want == nil || rep.ProfileID == nil || *rep.ProfileID != *want {
		t.Errorf("profile %v, want slot 1's %v", rep.ProfileID, want)
	}
}

func TestBrewReportedUnknownProfile(t *testing.T) {
	t.Parallel()
	twice := profileImage()
	backuptest.SetSlot32(twice, 2, "TEST A", nil)
	for _, tc := range []struct {
		name, sel string
		img       []byte // nil: no read
	}{
		{"no read", "TEST A", nil},
		{"stale read", "TEST C", profileImage()},
		{"label in two slots", "TEST A", twice},
		{"empty label", "", profileImage()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := openStore(t)
			if tc.img != nil {
				storeRead(t, st, tc.img)
			}
			rep := runLabelled(t, st, labelledShot(tc.sel, 9)).Reported
			if rep.Label != tc.sel || rep.SetpointC == nil || *rep.SetpointC != 93 {
				t.Errorf("reported %q, setpoint %v; want %q at 93", rep.Label, rep.SetpointC, tc.sel)
			}
			if rep.ProfileID != nil {
				t.Errorf("profile %d, want none", *rep.ProfileID)
			}
		})
	}
}

// addRecipe stores a coffee, a drink, an open batch and a recipe of them,
// all made before the brews of a test, and returns the recipe's id.
func addRecipe(t *testing.T, st *store.Store) int64 {
	t.Helper()
	ctx := t.Context()
	at := time.Date(2026, 1, 1, 8, 0, 0, 0, time.UTC)
	coffee, err := st.AddCoffee(ctx, store.Coffee{Name: "medium roast A"})
	if err != nil {
		t.Fatal(err)
	}
	drink, err := st.AddDrink(ctx, "Espresso")
	if err != nil {
		t.Fatal(err)
	}
	batch, err := st.AddBatch(ctx, coffee, store.DateOf(at))
	if err != nil {
		t.Fatal(err)
	}
	id, err := st.AddRecipe(ctx, batch, drink, store.RecipeVersion{TemperatureC: 93, Grind: "2", TargetOutG: 40}, at)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// runShot runs a daemon with the default config on lines and returns the
// one stored brew.
func runShot(t *testing.T, st *store.Store, lines [][]byte) store.Brew {
	t.Helper()
	cfg := simConfig(lines)
	cfg.Once = true
	s := startSim(t, cfg)
	d, _ := runDaemon(t, daemonConfig(s.Addr().String(), st), func(tn *tuning) { tn.now = func() time.Time { return linkClock } })
	waitSentinel(t, d)
	bs := brews(t, st)
	if len(bs) != 1 || bs[0].EndedAt == nil {
		t.Fatalf("brews = %+v, want one closed brew", bs)
	}
	return bs[0]
}

func TestShotLinkedToDefault(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	id := addRecipe(t, st)
	if err := st.SetDefault(t.Context(), &id); err != nil {
		t.Fatal(err)
	}
	b := runShot(t, st, shotLines(9))
	if b.Kind != string(brew.Shot) || b.Link != "default" || b.RecipeID == nil || *b.RecipeID != id || b.VersionSeq != 1 {
		t.Errorf("brew %+v, want a shot linked to recipe %d, version 1, by default", b, id)
	}
}

func TestFlushNotLinked(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	id := addRecipe(t, st)
	if err := st.SetDefault(t.Context(), &id); err != nil {
		t.Fatal(err)
	}
	if err := st.SetNext(t.Context(), &id, time.Now()); err != nil {
		t.Fatal(err)
	}
	b := runShot(t, st, shotLines(-1))
	if b.Kind != string(brew.Flush) || b.Link != "" || b.VersionID != nil {
		t.Errorf("brew %+v, want an unlinked flush", b)
	}
	c, err := st.Choice(t.Context(), time.Now())
	if err != nil || c.NextRecipeID == nil || *c.NextRecipeID != id {
		t.Errorf("choice %+v, %v; the flush used up the next", c, err)
	}
}

// captureLogs sends the default logger to a buffer for the test. Tests
// that use it are not parallel (see TestDialFailuresQuiet).
func captureLogs(t *testing.T) *lockedBuffer {
	t.Helper()
	logs := &lockedBuffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return logs
}

func TestShotWithoutDefault(t *testing.T) {
	logs := captureLogs(t)
	st := openStore(t)
	b := runShot(t, st, shotLines(9))
	if b.Kind != string(brew.Shot) || b.Link != "" || b.VersionID != nil {
		t.Errorf("brew %+v, want an unlinked shot", b)
	}
	out := logs.String()
	if strings.Contains(out, "level=ERROR") {
		t.Errorf("an unlinked shot logs an error:\n%s", out)
	}
	if !strings.Contains(out, `msg="brew closed"`) || !strings.Contains(out, `link=""`) {
		t.Errorf("no closed brew with an empty link logged:\n%s", out)
	}
}

func TestLinkErrorKeepsSummary(t *testing.T) {
	logs := captureLogs(t)
	path := filepath.Join(t.TempDir(), "medewi.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	id := addRecipe(t, st)
	if err := st.SetDefault(t.Context(), &id); err != nil {
		t.Fatal(err)
	}
	// The link fails when it marks the brew examined; the summary does
	// not touch that column.
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(`CREATE TRIGGER link_fails BEFORE UPDATE OF link_checked_at ON brews
		BEGIN SELECT RAISE(ABORT, 'link fails'); END`); err != nil {
		t.Fatal(err)
	}

	b := runShot(t, st, shotLines(9))
	if b.Kind != string(brew.Shot) || b.VolumeML == nil || *b.VolumeML != 36 || b.PeakBar != 9 || b.Link != "" {
		t.Errorf("brew %+v, want the shot's summary, unlinked", b)
	}
	if out := logs.String(); !strings.Contains(out, `level=ERROR msg="linking brew"`) || !strings.Contains(out, "link fails") {
		t.Errorf("the link error is not logged:\n%s", out)
	}
}

// A shot cut by a lost connection is stored truncated-lost and linked, as
// it looked like a shot: finish links by the run's normal kind.
func TestTruncatedShotLinked(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	id := addRecipe(t, st)
	if err := st.SetDefault(t.Context(), &id); err != nil {
		t.Fatal(err)
	}
	pump := idleLines(1) // a pump found running at the start would be waited out
	for i := range 20 {
		pump = append(pump, line('*', "PID", 93, 93, 9, 9, 120, float64(i+1)))
	}
	s := startSim(t, simConfig(pump))
	d, _ := runDaemon(t, daemonConfig(s.Addr().String(), st), func(tn *tuning) { tn.now = func() time.Time { return linkClock } })
	waitFor(t, "brew open", func() bool { return d.Status().BrewOpen })
	if err := s.Stop(); err != nil {
		t.Fatal(err)
	}
	// finish refreshes the last brew after the link.
	waitFor(t, "truncated brew closed", func() bool { return d.Status().LastBrew != nil })
	bs := brews(t, st)
	if len(bs) != 1 {
		t.Fatalf("brews = %+v, want one", bs)
	}
	b := bs[0]
	if b.Kind != string(brew.TruncatedLost) || b.Link != "default" || b.RecipeID == nil || *b.RecipeID != id {
		t.Errorf("brew %+v, want truncated-lost linked to recipe %d by default", b, id)
	}
}

// maskSetpoint masks the setpoint field of a line of testSpec.
func maskSetpoint(l []byte) []byte {
	out := append([]byte(nil), l...)
	copy(out[15:21], "??????")
	return out
}

// A setpoint masked at pump start is stored as unknown, the label still
// stored; the deviation's temperature is then unknown.
func TestMaskedSetpointAtPumpStart(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	id := addRecipe(t, st)
	if err := st.SetDefault(t.Context(), &id); err != nil {
		t.Fatal(err)
	}
	lines := labelledShot("TEST A", 9)
	for i := 4; i < len(lines); i++ {
		lines[i] = maskSetpoint(lines[i])
	}
	b := runLabelled(t, st, lines)
	if b.Reported.SetpointC != nil || b.Reported.Label != "TEST A" || b.Link != "default" {
		t.Fatalf("brew %+v, want TEST A without a setpoint, linked by default", b)
	}
	h := NewHandler(New(daemonConfig("127.0.0.1:1", st)), nil)
	dev := obj(decode[map[string]any](t, apiDo(t, h, "GET", "/api/brews/"+itoa(b.ID), ""))["deviation"])
	if dev["temperature"] != "unknown" {
		t.Errorf("deviation = %v, want temperature unknown", dev)
	}
}
