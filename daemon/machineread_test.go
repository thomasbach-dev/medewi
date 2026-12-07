package daemon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/backup/backuptest"
	"github.com/thomasbach-dev/medewi/brew"
	"github.com/thomasbach-dev/medewi/leva"
	"github.com/thomasbach-dev/medewi/sim"
)

func TestRecordRead(t *testing.T) {
	t.Parallel()
	d := New(daemonConfig("127.0.0.1:1", openStore(t)))
	clk := &testClock{t: time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)}
	d.tn.now = clk.Now

	_, _, err := d.recordRead(profileImage(), "9.9", "request")
	var rr *ReadRefusedError
	if !errors.As(err, &rr) || err.Error() != "no layout for firmware 9.9" {
		t.Fatalf("unknown firmware: %v", err)
	}
	if st := d.Status(); st.ReadRefusal == nil || st.ReadRefusal.Message != err.Error() || !st.ReadRefusal.At.Equal(clk.Now()) {
		t.Errorf("ReadRefusal = %+v", st.ReadRefusal)
	}

	clk.Advance(time.Minute)
	r, changed, err := d.recordRead(profileImage(), "3.2", "request")
	if err != nil || !changed || r.ID == 0 || !r.ReadAt.Equal(clk.Now()) {
		t.Fatalf("good read: %+v, %v, %v", r, changed, err)
	}
	if st := d.Status(); st.ReadRefusal != nil {
		t.Errorf("a good read keeps the refusal %+v", st.ReadRefusal)
	}
}

// profileApplyImage is the apply fixture's image with the profile area
// of profileImage, so that a read of it is not refused.
func profileApplyImage() []byte {
	img := applyImage()
	p := profileImage()
	copy(img[0x0003:0x0007], p[0x0003:0x0007]) // the 3.2 state block's setpoint
	copy(img[0x04F6:0x06AB], p[0x04F6:0x06AB]) // profile settings and slots
	return img
}

func TestApplyRecordsRead(t *testing.T) {
	t.Parallel()
	s := applySim(t, sim.Config{})
	img := profileApplyImage()
	s.SetImage(img)
	e := startApply(t, s, nil)
	got := confirmed(t, e.d, setGain)
	if got.State != ApplyClosed || got.Result != ResultApplied {
		t.Fatalf("state %q, result %q, steps %q", got.State, got.Result, stepTexts(got))
	}
	r, err := e.st.LastMachineRead()
	if err != nil || r.Origin != "apply" || r.Firmware != "3.2" || r.Slots[0].Label != "TEST A" {
		t.Fatalf("LastMachineRead: %+v, %v", r, err)
	}
	steps := stepTexts(got)
	i := slices.Index(steps, "MCm: identical to the image sent")
	if i < 0 || i+1 >= len(steps) || steps[i+1] != "machine read: stored as #1" {
		t.Errorf("steps %q; want the read right after the MCm step", steps)
	}

	// A second apply back to the old image: the read is unchanged.
	got = confirmed(t, e.d, ApplySet{Path: "Alpha/Gain", Value: "12.5"})
	if got.State != ApplyClosed || got.Result != ResultApplied {
		t.Fatalf("state %q, result %q, steps %q", got.State, got.Result, stepTexts(got))
	}
	if !slices.Contains(stepTexts(got), "machine read: unchanged (#1)") {
		t.Errorf("steps %q", stepTexts(got))
	}
}

// staleDaemon is a daemon whose spec has the Selected profile field
// (nine characters at offset 52 of testSpec's lines).
func staleDaemon(t *testing.T) *Daemon {
	t.Helper()
	cfg := daemonConfig("127.0.0.1:1", openStore(t))
	spec := testSpec()
	spec.Values = append(spec.Values, leva.ValueSpec{Index: 40, Name: "Selected profile", At: 52, Len: 9, Type: leva.String})
	cfg.Spec = spec
	d := New(cfg)
	d.tn.layoutFor = backup.LayoutFor
	return d
}

// reportSelecting feeds d one report whose Selected profile field is sel.
func reportSelecting(t *testing.T, d *Daemon, sel string) {
	t.Helper()
	l := append(line('-', "PID", 93, 93, 0, -1, 0, 0), ' ')
	d.handle(context.Background(), append(l, fmt.Sprintf("%-9s", sel)...))
}

func staleMark(d *Daemon) (bool, string) {
	s := d.Status()
	return s.MachineReadStale, s.StaleLabel
}

func TestStaleWhenLabelUnknown(t *testing.T) {
	t.Parallel()
	d := staleDaemon(t)
	if _, _, err := d.recordRead(profileImage(), "3.2", "request"); err != nil {
		t.Fatal(err)
	}
	reportSelecting(t, d, "TEST C")
	if st, l := staleMark(d); !st || l != "TEST C" {
		t.Errorf("unknown label: stale %v, label %q", st, l)
	}
	reportSelecting(t, d, "TEST A")
	if st, l := staleMark(d); st || l != "" {
		t.Errorf("known label: stale %v, label %q", st, l)
	}
}

func TestStaleClearedByRead(t *testing.T) {
	t.Parallel()
	d := staleDaemon(t)
	if _, _, err := d.recordRead(profileImage(), "3.2", "request"); err != nil {
		t.Fatal(err)
	}
	reportSelecting(t, d, "TEST C")
	if st, _ := staleMark(d); !st {
		t.Fatal("not stale")
	}
	img := profileImage()
	backuptest.SetSlot32(img, 3, "TEST C", nil)
	if _, _, err := d.recordRead(img, "3.2", "request"); err != nil {
		t.Fatal(err)
	}
	if st, l := staleMark(d); st || l != "" {
		t.Errorf("after the read: stale %v, label %q", st, l)
	}
	// An equal read that does not hold the label sets it again.
	reportSelecting(t, d, "TEST D")
	if st, _ := staleMark(d); !st {
		t.Fatal("TEST D: not stale")
	}
	if _, changed, err := d.recordRead(img, "3.2", "request"); err != nil || changed {
		t.Fatalf("equal read: changed %v, %v", changed, err)
	}
	if st, l := staleMark(d); !st || l != "TEST D" {
		t.Errorf("equal read: stale %v, label %q", st, l)
	}
}

func TestStaleNeverWithoutRead(t *testing.T) {
	t.Parallel()
	d := staleDaemon(t)
	reportSelecting(t, d, "TEST C")
	if st, l := staleMark(d); st || l != "" {
		t.Errorf("stale %v, label %q", st, l)
	}
}

func TestStaleIgnoresMaskedAndEmpty(t *testing.T) {
	t.Parallel()
	d := staleDaemon(t)
	if _, _, err := d.recordRead(profileImage(), "3.2", "request"); err != nil {
		t.Fatal(err)
	}
	for _, sel := range []string{"?????????", ""} {
		reportSelecting(t, d, sel)
		if st, l := staleMark(d); st || l != "" {
			t.Errorf("selected %q: stale %v, label %q", sel, st, l)
		}
	}
}

func TestStaleLabelTrimmed(t *testing.T) {
	t.Parallel()
	d := staleDaemon(t)
	if _, _, err := d.recordRead(profileImage(), "3.2", "request"); err != nil {
		t.Fatal(err)
	}
	reportSelecting(t, d, "   TEST A")
	if st, l := staleMark(d); st || l != "" {
		t.Errorf("stale %v, label %q", st, l)
	}
}

func TestStaleSpecWithoutField(t *testing.T) {
	t.Parallel()
	d := New(daemonConfig("127.0.0.1:1", openStore(t)))
	d.tn.layoutFor = backup.LayoutFor
	if _, _, err := d.recordRead(profileImage(), "3.2", "request"); err != nil {
		t.Fatal(err)
	}
	d.handle(context.Background(), append(line('-', "PID", 93, 93, 0, -1, 0, 0), " TEST C   "...))
	if st, _ := staleMark(d); st {
		t.Error("stale without the field")
	}
}

func TestStaleLoadedAtStart(t *testing.T) {
	t.Parallel()
	d := staleDaemon(t)
	if _, _, err := d.recordRead(profileImage(), "3.2", "request"); err != nil {
		t.Fatal(err)
	}
	d2 := New(d.cfg)
	d2.loadReadLabels()
	reportSelecting(t, d2, "TEST C")
	if st, _ := staleMark(d2); !st {
		t.Error("labels not loaded from the last read")
	}
}

// TestStaleLatin1Label: the read converts a label from ISO 8859-1, the
// stream keeps its bytes; a label with a byte above 0x7F still matches.
func TestStaleLatin1Label(t *testing.T) {
	t.Parallel()
	d := staleDaemon(t)
	img := profileImage()
	backuptest.SetSlot32(img, 3, "TEST \xb0C", nil)
	if _, _, err := d.recordRead(img, "3.2", "request"); err != nil {
		t.Fatal(err)
	}
	reportSelecting(t, d, "TEST \xb0C")
	if st, l := staleMark(d); st || l != "" {
		t.Errorf("stale %v, label %q", st, l)
	}
	reportSelecting(t, d, "TEST \xb0F")
	if st, l := staleMark(d); !st || l != "TEST °F" {
		t.Errorf("unknown label: stale %v, label %q", st, l)
	}
}

func TestReadRefusalKeptOnDisconnect(t *testing.T) {
	t.Parallel()
	d := New(daemonConfig("127.0.0.1:1", openStore(t)))
	if _, _, err := d.recordRead(profileImage(), "9.9", "request"); err == nil {
		t.Fatal("unknown firmware: no error")
	}
	want := d.Status().ReadRefusal
	nc, peer := net.Pipe()
	defer func() { _ = peer.Close() }()
	d.disconnected(context.Background(), leva.NewConn(nc), brew.TruncatedLost)
	if got := d.Status().ReadRefusal; got == nil || *got != *want {
		t.Errorf("after a disconnect: ReadRefusal = %+v, want %+v", got, want)
	}
}

// TestStoreFailureNotARefusal: a read the store fails to keep is no
// refusal; the refusal state stays as it was.
func TestStoreFailureNotARefusal(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	d := New(daemonConfig("127.0.0.1:1", st))
	if _, _, err := d.recordRead(profileImage(), "9.9", "request"); err == nil {
		t.Fatal("unknown firmware: no error")
	}
	want := d.Status().ReadRefusal
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	_, _, err := d.recordRead(profileImage(), "3.2", "request")
	var rr *ReadRefusedError
	if err == nil || errors.As(err, &rr) {
		t.Fatalf("closed store: %v", err)
	}
	if got := d.Status().ReadRefusal; got == nil || *got != *want {
		t.Errorf("ReadRefusal = %+v, want %+v", got, want)
	}
}
