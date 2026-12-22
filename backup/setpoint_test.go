package backup

import (
	"testing"

	"github.com/thomasbach-dev/medewi/backup/backuptest"
)

func TestSetpointMayHide(t *testing.T) {
	l, _ := LayoutFor("3.2")
	own := func(raw int) []byte { // slot 2 in use, own setpoint raw/10
		img := backuptest.Image32()
		backuptest.SetSlot32(img, 2, "X", map[int]byte{slotPID1C32: byte(raw), slotPID1C32 + 1: byte(raw >> 8)})
		img[inUse32] = 2
		return img
	}
	for _, c := range []struct {
		name string
		img  []byte
		want bool
	}{
		{"own differs", own(900), true},
		{"own equals", own(930), true}, // blank seen, and the number (#177)
		{"no own", func() []byte { i := own(0); return i }(), false},
		{"slot 1, none own", backuptest.Image32(), false},
	} {
		m, err := l.Machine(c.img)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := m.SetpointMayHide(); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	if (Machine{}).SetpointMayHide() {
		t.Error("zero machine")
	}
	if !SetpointBlank(" °  ") || SetpointBlank("93.0°") || SetpointBlank("") {
		t.Error("SetpointBlank")
	}
}
