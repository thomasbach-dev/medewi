package daemon

import (
	"errors"
	"slices"
	"testing"
	"time"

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
