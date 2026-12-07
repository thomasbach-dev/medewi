package daemon

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/backup/backuptest"
	"github.com/thomasbach-dev/medewi/sim"
	"github.com/thomasbach-dev/medewi/store"
)

// profileImage is backuptest.Image32 with two invented profiles: slot 1
// "TEST A" (shot point 3 s at 9 bar), slot 2 "TEST B" (5 s at 6 bar).
func profileImage() []byte {
	img := backuptest.Image32()
	backuptest.SetSlot32(img, 1, "TEST A", nil)
	backuptest.SetShotPoint32(img, 1, 1, 3, 9)
	backuptest.SetSlot32(img, 2, "TEST B", nil)
	backuptest.SetShotPoint32(img, 2, 1, 5, 6)
	return img
}

// flipReserved returns a copy of img with the reserved byte 0x0B of
// slot 2 (want 0xb4) at 0x00.
func flipReserved(img []byte) []byte {
	out := append([]byte(nil), img...)
	out[0x04FF+0x6B+0x0B] = 0
	return out
}

// realLayout makes the daemon decode with the real layouts.
func realLayout(k *tuning) { k.layoutFor = backup.LayoutFor }

// machineAPI runs a daemon on the apply sim answering MCm with img and
// returns its handler.
func machineAPI(t *testing.T, img []byte) (applyEnv, http.Handler, *sim.Server) {
	t.Helper()
	s := applySim(t, sim.Config{})
	s.SetImage(img)
	e := startApply(t, s, nil, realLayout)
	return e, NewHandler(e.d, nil), s
}

type readWire struct {
	ID         int64     `json:"id"`
	ReadAt     time.Time `json:"read_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	Origin     string    `json:"origin"`
	Firmware   string    `json:"firmware"`
	InUse      int       `json:"in_use"`
	SetpointC  *float64  `json:"setpoint_c"`
	Slots      []struct {
		Slot        int    `json:"slot"`
		Label       string `json:"label"`
		ProfileID   *int64 `json:"profile_id"`
		ProfileName string `json:"profile_name"`
		Archived    bool   `json:"profile_archived"`
	} `json:"slots"`
	Shared backup.Shared `json:"shared"`
	Doses  []backup.Dose `json:"doses"`
}

type machineWire struct {
	Read        *readWire `json:"read"`
	Changed     bool      `json:"changed"`
	Stale       bool      `json:"stale"`
	StaleLabel  string    `json:"stale_label"`
	LastRefusal *struct {
		At      time.Time `json:"at"`
		Message string    `json:"message"`
	} `json:"last_refusal"`
}

func TestMachineReadOnRequest(t *testing.T) {
	t.Parallel()
	e, h, _ := machineAPI(t, profileImage())
	rec := apiDo(t, h, "POST", "/api/machine/read", "{}")
	if rec.Code != 200 {
		t.Fatalf("POST: %d %s", rec.Code, rec.Body)
	}
	first := decode[machineWire](t, rec)
	r := first.Read
	if !first.Changed || r == nil {
		t.Fatalf("changed %v, read %+v", first.Changed, r)
	}
	if r.Origin != "request" || r.Firmware != "3.2" || r.InUse != 1 || r.SetpointC == nil || *r.SetpointC != 93 {
		t.Errorf("origin %q, firmware %q, in use %d, setpoint %v", r.Origin, r.Firmware, r.InUse, r.SetpointC)
	}
	if !r.ReadAt.Equal(e.clk.Now()) || !r.LastSeenAt.Equal(e.clk.Now()) {
		t.Errorf("read at %v, last seen %v; want the daemon's clock %v", r.ReadAt, r.LastSeenAt, e.clk.Now())
	}
	if len(r.Slots) != 4 || len(r.Doses) != 11 || !r.Shared.ExecutePI || !r.Shared.ExecuteShot {
		t.Fatalf("slots %d, doses %d, shared %+v", len(r.Slots), len(r.Doses), r.Shared)
	}
	for i, want := range []string{"TEST A", "TEST B"} {
		sl := r.Slots[i]
		if sl.Slot != i+1 || sl.Label != want || sl.ProfileID == nil || sl.ProfileName != want {
			t.Errorf("slot %d: %+v", i+1, sl)
		}
	}
	for _, sl := range r.Slots[2:] {
		if sl.ProfileID != nil || sl.ProfileName != "" {
			t.Errorf("empty slot %d: %+v", sl.Slot, sl)
		}
	}
	ps, err := e.st.Profiles(true)
	if err != nil || len(ps) != 2 {
		t.Fatalf("profiles %d, %v; want 2", len(ps), err)
	}

	e.clk.Advance(time.Minute)
	rec = apiDo(t, h, "POST", "/api/machine/read", "{}")
	again := decode[machineWire](t, rec)
	if rec.Code != 200 || again.Changed || again.Read == nil || again.Read.ID != r.ID ||
		!again.Read.LastSeenAt.Equal(e.clk.Now()) {
		t.Errorf("again: %d, %s", rec.Code, rec.Body)
	}

	rec = apiDo(t, h, "GET", "/api/machine", "")
	got := decode[machineWire](t, rec)
	if rec.Code != 200 || got.Read == nil || got.Read.ID != r.ID || got.Stale || got.StaleLabel != "" || got.LastRefusal != nil {
		t.Errorf("GET /api/machine: %d, %s", rec.Code, rec.Body)
	}
}

func TestMachineReadRefusedReserved(t *testing.T) {
	t.Parallel()
	e, h, _ := machineAPI(t, flipReserved(profileImage()))
	rec := apiDo(t, h, "POST", "/api/machine/read", "{}")
	want := "profile slot 2: reserved byte 0x0b reads 0x00, want 0xb4"
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), want) {
		t.Errorf("POST: %d %s; want 422 naming %q", rec.Code, rec.Body, want)
	}
	rec = apiDo(t, h, "GET", "/api/machine", "")
	if rec.Code != 404 || !strings.Contains(rec.Body.String(), want) {
		t.Errorf("GET /api/machine: %d %s; want 404 naming the refusal", rec.Code, rec.Body)
	}
	if ps, err := e.st.Profiles(true); err != nil || len(ps) != 0 {
		t.Errorf("profiles %d, %v; want none", len(ps), err)
	}
}

func TestMachineReadWhileReleased(t *testing.T) {
	t.Parallel()
	e, h, _ := machineAPI(t, profileImage())
	if _, err := e.d.Release(reqCtx(t), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	rec := apiDo(t, h, "POST", "/api/machine/read", "{}")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "released") {
		t.Errorf("POST: %d %s; want 409, released", rec.Code, rec.Body)
	}
	if _, err := e.st.LastMachineRead(); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("LastMachineRead: %v; want none", err)
	}
	if st := e.d.Status(); st.ReadRefusal != nil {
		t.Errorf("a dump refusal is kept as a read refusal: %+v", st.ReadRefusal)
	}
}

func TestBackupMCmRecordsRead(t *testing.T) {
	t.Parallel()
	img := profileImage()
	e, h, _ := machineAPI(t, img)
	rec := apiDo(t, h, "GET", "/api/backup/mcm", "")
	if want := strings.Join(applyMCmLines(img), "\n") + "\n"; rec.Code != 200 || rec.Body.String() != want {
		t.Fatalf("backup: %d, body as sent %v", rec.Code, rec.Body.String() == want)
	}
	r, err := e.st.LastMachineRead()
	if err != nil || r.Origin != "backup" || len(r.Slots) != 4 || r.Slots[0].Label != "TEST A" {
		t.Errorf("LastMachineRead: %+v, %v", r, err)
	}
}

func TestBackupMCmDeliveredWhenReadRefused(t *testing.T) {
	t.Parallel()
	e, h, s := machineAPI(t, profileImage())
	if rec := apiDo(t, h, "POST", "/api/machine/read", "{}"); rec.Code != 200 {
		t.Fatalf("POST: %d %s", rec.Code, rec.Body)
	}
	bad := flipReserved(profileImage())
	s.SetImage(bad)
	e.clk.Advance(time.Minute)
	rec := apiDo(t, h, "GET", "/api/backup/mcm", "")
	if want := strings.Join(applyMCmLines(bad), "\n") + "\n"; rec.Code != 200 || rec.Body.String() != want {
		t.Fatalf("backup: %d, body as sent %v", rec.Code, rec.Body.String() == want)
	}
	rec = apiDo(t, h, "GET", "/api/machine", "")
	got := decode[machineWire](t, rec)
	if rec.Code != 200 || got.Read == nil || got.Read.Origin != "request" || got.LastRefusal == nil ||
		!strings.Contains(got.LastRefusal.Message, "profile slot 2") || !got.LastRefusal.At.Equal(e.clk.Now()) {
		t.Errorf("GET /api/machine: %d %s", rec.Code, rec.Body)
	}

	// A good read clears the refusal.
	s.SetImage(profileImage())
	if rec := apiDo(t, h, "POST", "/api/machine/read", "{}"); rec.Code != 200 {
		t.Fatalf("POST: %d %s", rec.Code, rec.Body)
	}
	if got := decode[machineWire](t, apiDo(t, h, "GET", "/api/machine", "")); got.LastRefusal != nil {
		t.Errorf("last refusal after a good read: %+v", got.LastRefusal)
	}
}

func TestMachineReadsLimit(t *testing.T) {
	t.Parallel()
	_, h, _ := machineAPI(t, profileImage())
	if rec := apiDo(t, h, "POST", "/api/machine/read", "{}"); rec.Code != 200 {
		t.Fatalf("POST: %d %s", rec.Code, rec.Body)
	}
	for _, q := range []string{"0", "201", "x"} {
		rec := apiDo(t, h, "GET", "/api/machine/reads?limit="+q, "")
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), "limit") {
			t.Errorf("limit=%s: %d %s; want 400 naming limit", q, rec.Code, rec.Body)
		}
	}
	for _, q := range []string{"", "?limit=1", "?limit=200"} {
		rec := apiDo(t, h, "GET", "/api/machine/reads"+q, "")
		got := decode[struct {
			Reads []readWire `json:"reads"`
		}](t, rec)
		if rec.Code != 200 || len(got.Reads) != 1 || got.Reads[0].Origin != "request" || len(got.Reads[0].Slots) != 4 {
			t.Errorf("reads%s: %d %s", q, rec.Code, rec.Body)
		}
	}
}

// TestMachineReadArchivedProfile: an archived profile found again in a
// slot stays archived, and the read says so.
func TestMachineReadArchivedProfile(t *testing.T) {
	t.Parallel()
	e, h, _ := machineAPI(t, profileImage())
	first := decode[machineWire](t, apiDo(t, h, "POST", "/api/machine/read", "{}"))
	if first.Read == nil || first.Read.Slots[0].ProfileID == nil || first.Read.Slots[0].Archived {
		t.Fatalf("first read: %+v", first.Read)
	}
	at := e.clk.Now()
	if err := e.st.SetProfileArchived(*first.Read.Slots[0].ProfileID, &at); err != nil {
		t.Fatal(err)
	}
	got := decode[machineWire](t, apiDo(t, h, "GET", "/api/machine", ""))
	if got.Read == nil || !got.Read.Slots[0].Archived || got.Read.Slots[1].Archived || got.Read.Slots[2].Archived {
		t.Errorf("GET /api/machine: %+v", got.Read)
	}
}

// TestMachineReadCounterOnly: two images that differ only in a counter of
// the state block are the same read.
func TestMachineReadCounterOnly(t *testing.T) {
	t.Parallel()
	_, h, s := machineAPI(t, profileImage())
	if rec := apiDo(t, h, "POST", "/api/machine/read", "{}"); rec.Code != 200 {
		t.Fatalf("POST: %d %s", rec.Code, rec.Body)
	}
	img := profileImage()
	img[0x0003+0x16]++ // the shot counter of the state block at 0x0003
	s.SetImage(img)
	rec := apiDo(t, h, "POST", "/api/machine/read", "{}")
	if got := decode[machineWire](t, rec); rec.Code != 200 || got.Changed {
		t.Errorf("second POST: %d %s; want changed false", rec.Code, rec.Body)
	}
}

// TestStaleOverHTTP: a true stale mark shows in /api/status and in
// /api/machine.
func TestStaleOverHTTP(t *testing.T) {
	t.Parallel()
	d := staleDaemon(t)
	if _, _, err := d.recordRead(profileImage(), "3.2", "request"); err != nil {
		t.Fatal(err)
	}
	reportSelecting(t, d, "TEST C")
	h := NewHandler(d, nil)
	st := decode[map[string]any](t, apiDo(t, h, "GET", "/api/status", ""))
	if st["machine_read_stale"] != true || st["stale_label"] != "TEST C" {
		t.Errorf("/api/status: stale %v, label %v", st["machine_read_stale"], st["stale_label"])
	}
	rec := apiDo(t, h, "GET", "/api/machine", "")
	if got := decode[machineWire](t, rec); rec.Code != 200 || !got.Stale || got.StaleLabel != "TEST C" {
		t.Errorf("/api/machine: %d %s", rec.Code, rec.Body)
	}
}

func TestMachineNoRead(t *testing.T) {
	t.Parallel()
	_, h, _ := machineAPI(t, profileImage())
	if rec := apiDo(t, h, "GET", "/api/machine", ""); rec.Code != 404 {
		t.Errorf("GET /api/machine: %d %s; want 404", rec.Code, rec.Body)
	}
	rec := apiDo(t, h, "GET", "/api/machine/reads", "")
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"reads":[]}` {
		t.Errorf("reads: %d %s", rec.Code, rec.Body)
	}
}
