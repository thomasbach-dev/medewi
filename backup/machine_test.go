package backup

import (
	"errors"
	"strings"
	"testing"

	"github.com/thomasbach-dev/medewi/backup/backuptest"
)

func layout32T(t *testing.T) Layout {
	t.Helper()
	l, ok := LayoutFor("3.2")
	if !ok {
		t.Fatal("no 3.2 layout")
	}
	return l
}

// u16raw returns the two bytes of v, little-endian, at in-slot offset off.
func u16raw(m map[int]byte, off, v int) {
	m[off], m[off+1] = byte(v), byte(v>>8)
}

func f(v float64) *float64 { return &v }

func eqPtr(a, b *float64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func TestMachineDecodesSlot(t *testing.T) {
	img := backuptest.Image32()
	raw := map[int]byte{}
	u16raw(raw, slotPI32, 1)
	u16raw(raw, slotPI32+2, 196)
	u16raw(raw, slotShot32, 11)
	u16raw(raw, slotShot32+2, 241)
	u16raw(raw, slotShot32+4, 101)
	u16raw(raw, slotShot32+6, 271)
	raw[slotPIRepeat32] = 2
	raw[slotPIWait32] = 44
	raw[slotResizePI32] = 15
	raw[slotEnd32] = 2
	raw[slotTrackFlow32] = 35
	raw[slotTrackS32] = 45
	raw[slotCue32] = 23
	u16raw(raw, slotPID1C32, 933)
	u16raw(raw, slotPID2C32, 1200)
	backuptest.SetSlot32(img, 2, "   TEST A", raw)

	m, err := layout32T(t).Machine(img)
	if err != nil {
		t.Fatal(err)
	}
	s := m.Slots[1]
	p := s.Profile
	if s.Label != "TEST A" || s.Empty {
		t.Errorf("label %q empty %v", s.Label, s.Empty)
	}
	if len(p.PI) != 1 || !eqPtr(p.PI[0].TimeS, f(0)) || !eqPtr(p.PI[0].Bar, f(1.5)) {
		t.Errorf("PI = %+v", p.PI)
	}
	if len(p.Shot) != 2 || !eqPtr(p.Shot[0].TimeS, f(1)) || !eqPtr(p.Shot[0].Bar, f(6)) ||
		!eqPtr(p.Shot[1].TimeS, f(10)) || !eqPtr(p.Shot[1].Bar, f(9)) {
		t.Errorf("shot = %+v", p.Shot)
	}
	if p.PIRepeat != 2 || p.PIWaitS != 4.4 || p.ResizePIBar != 1.5 || p.ResizeSBar != 0 {
		t.Errorf("PI fields %+v", p)
	}
	if p.End != "full power" || p.TrackFlowMLS != 3.5 || p.TrackS != 4.5 || p.CueS != 23 {
		t.Errorf("tail fields %+v", p)
	}
	if !eqPtr(p.PID1C, f(93.3)) || !eqPtr(p.PID2C, f(120)) {
		t.Errorf("PID %v %v", p.PID1C, p.PID2C)
	}
	if m.InUse != 1 {
		t.Errorf("InUse = %d", m.InUse)
	}
	if !eqPtr(m.SetpointC, f(93)) {
		t.Errorf("SetpointC = %v", m.SetpointC)
	}
	if len(m.Doses) != len(doseNames32) || len(m.Doses) != 11 {
		t.Fatalf("%d doses", len(m.Doses))
	}
	for i, d := range m.Doses {
		if d.Name != doseNames32[i] {
			t.Errorf("dose %d is %q", i, d.Name)
		}
	}
}

func TestMachineDoseValues(t *testing.T) {
	img := backuptest.Image32()
	base := doseBase32 + 2*doseSize32
	img[base+2], img[base+3] = 110, 0
	img[base+4], img[base+5] = 0xc2, 0x00 // 19.4
	img[base+6], img[base+7] = 0x08, 0x01 // 26.4
	img[base+8], img[base+9] = 14, 0
	m, err := layout32T(t).Machine(img)
	if err != nil {
		t.Fatal(err)
	}
	d := m.Doses[2]
	if d.VolumeML != 110 || d.InG != 19.4 || d.OutG != 26.4 || d.Ratio != 1.4 {
		t.Errorf("dose = %+v", d)
	}
}

func TestMachineSparsePoints(t *testing.T) {
	img := backuptest.Image32()
	raw := map[int]byte{}
	u16raw(raw, slotShot32, 5)                  // point 1: time only
	u16raw(raw, slotShot32+4*2+2, 191)          // point 3: pressure only
	backuptest.SetSlot32(img, 1, "TEST B", raw) // point 2 unset, stays
	m, err := layout32T(t).Machine(img)
	if err != nil {
		t.Fatal(err)
	}
	sh := m.Slots[0].Profile.Shot
	if len(sh) != 3 {
		t.Fatalf("shot = %+v", sh)
	}
	if !eqPtr(sh[0].TimeS, f(0.4)) || sh[0].Bar != nil {
		t.Errorf("point 1 = %+v", sh[0])
	}
	if sh[1].TimeS != nil || sh[1].Bar != nil {
		t.Errorf("point 2 = %+v", sh[1])
	}
	if sh[2].TimeS != nil || !eqPtr(sh[2].Bar, f(1)) {
		t.Errorf("point 3 = %+v", sh[2])
	}
}

func TestMachinePointlessSlotWithFields(t *testing.T) {
	for name, tc := range map[string]struct {
		raw   map[int]byte
		check func(p Profile) bool
	}{
		"cue":    {map[int]byte{slotCue32: 23}, func(p Profile) bool { return p.CueS == 23 }},
		"pid1":   {map[int]byte{slotPID1C32: 0xa5, slotPID1C32 + 1: 0x03}, func(p Profile) bool { return eqPtr(p.PID1C, f(93.3)) }},
		"end":    {map[int]byte{slotEnd32: 2}, func(p Profile) bool { return p.End == "full power" }},
		"resize": {map[int]byte{slotResizeS32: 25}, func(p Profile) bool { return p.ResizeSBar == 2.5 }},
	} {
		img := backuptest.Image32()
		backuptest.SetSlot32(img, 4, "TEST A", tc.raw)
		m, err := layout32T(t).Machine(img)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		s := m.Slots[3]
		if s.Empty || !tc.check(s.Profile) || s.Label != "TEST A" {
			t.Errorf("%s: slot = %+v", name, s)
		}
	}
	img := backuptest.Image32()
	backuptest.SetSlot32(img, 4, "TEST A", map[int]byte{slotEnd32: 3})
	if _, err := layout32T(t).Machine(img); err == nil || !strings.Contains(err.Error(), "profile slot 4: end reads 0x03") {
		t.Errorf("err = %v", err)
	}
}

func TestMachineEmptySlots(t *testing.T) {
	img := backuptest.Image32()
	backuptest.SetSlot32(img, 3, "", nil) // cleared: nine spaces
	m, err := layout32T(t).Machine(img)
	if err != nil {
		t.Fatal(err)
	}
	for i, s := range m.Slots {
		if !s.Empty || s.Label != "" || s.Profile.Fields() != (Profile{}).Fields() {
			t.Errorf("slot %d = %+v", i+1, s)
		}
	}
}

func TestMachineReserved(t *testing.T) {
	if len(slotReserved32) != 14 {
		t.Fatalf("%d reserved offsets", len(slotReserved32))
	}
	for _, off := range slotReserved32 {
		img := backuptest.Image32()
		base := profileBase32 + 2*profileSize32 // slot 3
		img[base+off] ^= 1
		got := img[base+off]
		_, err := layout32T(t).Machine(img)
		var re *ReservedError
		if !errors.As(err, &re) {
			t.Errorf("offset 0x%02x: err = %v", off, err)
			continue
		}
		if re.Slot != 3 || re.InSlot != off || re.Got != got || re.Want != got^1 {
			t.Errorf("offset 0x%02x: %+v", off, *re)
		}
	}
}

func TestReservedErrorText(t *testing.T) {
	e := &ReservedError{Slot: 2, InSlot: 0x5f, Got: 1, Want: 0}
	want := "profile slot 2: reserved byte 0x5f reads 0x01, want 0x00; a setting medewi does not know is in use"
	if e.Error() != want {
		t.Errorf("got %q", e.Error())
	}
}

func TestMachineShared(t *testing.T) {
	img := backuptest.Image32()
	img[0x04F6] = 9
	img[0x04F8] = 16
	img[0x04FA] = 0
	img[0x04FB] = 1
	img[0x04FC] = 1
	img[0x04FD] = 5
	m, err := layout32T(t).Machine(img)
	if err != nil {
		t.Fatal(err)
	}
	want := Shared{ExecutePI: false, ExecuteShot: true, DropEndsPI: true, LimitG: 0.5, FloodBar: 0.9, FloodPumpDeg: 16}
	if m.Shared != want {
		t.Errorf("shared = %+v", m.Shared)
	}
	img = backuptest.Image32()
	m, err = layout32T(t).Machine(img)
	if err != nil {
		t.Fatal(err)
	}
	if !m.Shared.ExecutePI || !m.Shared.ExecuteShot || m.Shared.DropEndsPI {
		t.Errorf("shared = %+v", m.Shared)
	}
}

func TestMachineRefusals(t *testing.T) {
	short := layout32T(t)
	short.Firmware = "9.9"
	for _, tc := range []struct {
		name string
		l    Layout
		mod  func(img []byte) []byte
		want string
	}{
		{"execute PI", layout32T(t), func(i []byte) []byte { i[0x04FA] = 2; return i }, "Profiles: execute PI reads 0x02, want 0 or 1"},
		{"execute shot", layout32T(t), func(i []byte) []byte { i[0x04FB] = 2; return i }, "execute shot reads 0x02"},
		{"drop ends PI", layout32T(t), func(i []byte) []byte { i[0x04FC] = 2; return i }, "drop ends PI reads 0x02"},
		{"end", layout32T(t), func(i []byte) []byte {
			raw := map[int]byte{slotEnd32: 3}
			u16raw(raw, slotShot32, 5)
			backuptest.SetSlot32(i, 2, "TEST A", raw)
			return i
		}, "profile slot 2: end reads 0x03"},
		{"in use", layout32T(t), func(i []byte) []byte { i[0x04F9] = 5; return i }, "use reads 0x05"},
		{"pressure form", layout32T(t), func(i []byte) []byte {
			raw := map[int]byte{}
			u16raw(raw, slotShot32+4*2+2, 90)
			backuptest.SetSlot32(i, 1, "TEST A", raw)
			return i
		}, "profile slot 1: shot point 3 holds raw pressure 90, a form medewi does not decode"},
		{"short", layout32T(t), func(i []byte) []byte { return i[:100] }, "image has 100 bytes"},
		{"firmware", short, func(i []byte) []byte { return i }, "no profile layout for firmware 9.9"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.l.Machine(tc.mod(backuptest.Image32()))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestMachineNoStateBlock(t *testing.T) {
	img := backuptest.Image32()
	clear(img[0x0003:0x0083])
	m, err := layout32T(t).Machine(img)
	if err != nil {
		t.Fatal(err)
	}
	if m.SetpointC != nil {
		t.Errorf("SetpointC = %v", *m.SetpointC)
	}
}

// TestMachineStateBlockMoved: the firmware moves the state block within
// its region; the setpoint is found at another base.
func TestMachineStateBlockMoved(t *testing.T) {
	img := backuptest.Image32()
	clear(img[0x0003:0x0083])
	img[0x0021] = 1
	img[0x0023], img[0x0024] = 915&0xff, 915>>8
	m, err := layout32T(t).Machine(img)
	if err != nil {
		t.Fatal(err)
	}
	if !eqPtr(m.SetpointC, f(91.5)) {
		t.Errorf("SetpointC = %v", m.SetpointC)
	}
}

// TestProfileFieldsGolden pins the identity string. A change to it makes
// every slot a new profile: it needs a migration of profiles.fields.
func TestProfileFieldsGolden(t *testing.T) {
	p := Profile{
		PI:   []Point{{TimeS: f(0.5), Bar: f(1.5)}},
		Shot: []Point{{TimeS: f(1), Bar: f(6)}, {Bar: f(9)}}, PIRepeat: 2, PIWaitS: 4.4,
		ResizePIBar: 1.5, ResizeSBar: 2.5, End: "sustain", TrackFlowMLS: 3.5, TrackS: 4.5,
		CueS: 23, PID1C: f(93.3), PID2C: f(120),
	}
	for _, c := range []struct {
		p    Profile
		want string
	}{
		{p, `{"pi":[{"time_s":0.5,"bar":1.5}],"shot":[{"time_s":1,"bar":6},{"time_s":null,"bar":9}],` +
			`"pi_repeat":2,"pi_wait_s":4.4,"resize_pi_bar":1.5,"resize_s_bar":2.5,"end":"sustain",` +
			`"track_flow_ml_s":3.5,"track_s":4.5,"cue_s":23,"pid1_c":93.3,"pid2_c":120}`},
		{Profile{}, `{"pi":[],"shot":[],"pi_repeat":0,"pi_wait_s":0,"resize_pi_bar":0,"resize_s_bar":0,"end":"",` +
			`"track_flow_ml_s":0,"track_s":0,"cue_s":0,"pid1_c":null,"pid2_c":null}`},
	} {
		if got := c.p.Fields(); got != c.want {
			t.Errorf("Fields() =\n%s\nwant\n%s", got, c.want)
		}
	}
}

func baseProfile() Profile {
	return Profile{
		PI:   []Point{{TimeS: f(0), Bar: f(1.5)}},
		Shot: []Point{{TimeS: f(1), Bar: f(6)}}, PIRepeat: 2, PIWaitS: 4.4,
		ResizePIBar: 1.5, ResizeSBar: 2.5, End: "stop", TrackFlowMLS: 3.5, TrackS: 4.5,
		CueS: 23, PID1C: f(93.3), PID2C: f(120),
	}
}

func TestProfileFields(t *testing.T) {
	a, b := baseProfile(), baseProfile()
	if a.Fields() != b.Fields() {
		t.Error("equal profiles differ")
	}
	for name, mod := range map[string]func(p *Profile){
		"pi":         func(p *Profile) { p.PI = append(p.PI, Point{TimeS: f(2)}) },
		"shot":       func(p *Profile) { p.Shot[0].Bar = f(7) },
		"pi_repeat":  func(p *Profile) { p.PIRepeat = 3 },
		"pi_wait":    func(p *Profile) { p.PIWaitS = 4.5 },
		"resize_pi":  func(p *Profile) { p.ResizePIBar = 1.6 },
		"resize_s":   func(p *Profile) { p.ResizeSBar = 2.6 },
		"end":        func(p *Profile) { p.End = "sustain" },
		"track_flow": func(p *Profile) { p.TrackFlowMLS = 3.6 },
		"track_s":    func(p *Profile) { p.TrackS = 4.6 },
		"cue":        func(p *Profile) { p.CueS = 24 },
		"pid1":       func(p *Profile) { p.PID1C = nil },
		"pid2":       func(p *Profile) { p.PID2C = f(120.1) },
	} {
		p := baseProfile()
		mod(&p)
		if p.Fields() == baseProfile().Fields() {
			t.Errorf("%s: no change in Fields", name)
		}
	}
	if got := (Profile{}).Fields(); !strings.Contains(got, `"pi":[]`) || !strings.Contains(got, `"shot":[]`) {
		t.Errorf("empty profile: %s", got)
	}
}

func TestMachineLabelLatin1(t *testing.T) {
	img := backuptest.Image32()
	backuptest.SetSlot32(img, 1, "\xb0C", nil)
	m, err := layout32T(t).Machine(img)
	if err != nil {
		t.Fatal(err)
	}
	if m.Slots[0].Label != "°C" {
		t.Errorf("label %q", m.Slots[0].Label)
	}
}
