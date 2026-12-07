package backup

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Point is one point of a profile. A nil field is "not set" (raw 0).
type Point struct {
	TimeS *float64 `json:"time_s"`
	Bar   *float64 `json:"bar"`
}

// Profile is the content of one slot without its label. Zero numbers
// are "not set"; the menu shows "-". Its JSON (Fields) is the identity
// of a stored profile: a renamed tag, a reordered or an added field
// needs a migration of profiles.fields (TestProfileFieldsGolden).
type Profile struct {
	PI           []Point  `json:"pi"`   // up to 9, without trailing unset points
	Shot         []Point  `json:"shot"` // up to 9, without trailing unset points
	PIRepeat     int      `json:"pi_repeat"`
	PIWaitS      float64  `json:"pi_wait_s"`
	ResizePIBar  float64  `json:"resize_pi_bar"`
	ResizeSBar   float64  `json:"resize_s_bar"`
	End          string   `json:"end"` // "stop", "sustain", "full power"
	TrackFlowMLS float64  `json:"track_flow_ml_s"`
	TrackS       float64  `json:"track_s"`
	CueS         int      `json:"cue_s"`
	PID1C        *float64 `json:"pid1_c"` // nil: the profile has no own setpoint
	PID2C        *float64 `json:"pid2_c"`
}

// Slot is one of the machine's profile slots. Empty: no point is set in
// either list and every other field is zero; Profile is then the zero
// value. A slot with other fields set but no points is not empty.
type Slot struct {
	Label   string // trimmed, UTF-8; "" for a never-used or cleared name
	Empty   bool
	Profile Profile
}

// Dose is one of the machine's doses.
type Dose struct {
	Name     string  `json:"name"`
	VolumeML float64 `json:"volume_ml"`
	InG      float64 `json:"in_g"`
	OutG     float64 `json:"out_g"`
	Ratio    float64 `json:"ratio"`
}

// Shared holds the profile settings of the whole machine.
type Shared struct {
	ExecutePI    bool    `json:"execute_pi"`
	ExecuteShot  bool    `json:"execute_shot"`
	DropEndsPI   bool    `json:"drop_ends_pi"`
	LimitG       float64 `json:"limit_g"`
	FloodBar     float64 `json:"flood_bar"`      // 0: not set
	FloodPumpDeg int     `json:"flood_pump_deg"` // 0: not set
}

// Machine is what one image says about profiles, doses and the setpoint.
type Machine struct {
	Slots     [4]Slot
	Shared    Shared
	InUse     int      // 1-4; 0 when the byte reads 0
	Doses     []Dose   // eleven, in menu order
	SetpointC *float64 // PID 1; nil when the state block is not found
}

// ReservedError says a reserved byte of a slot holds another value.
type ReservedError struct {
	Slot, InSlot int // slot 1-4, offset in the slot
	Got, Want    byte
}

func (e *ReservedError) Error() string {
	return fmt.Sprintf("profile slot %d: reserved byte 0x%02x reads 0x%02x, want 0x%02x; a setting medewi does not know is in use",
		e.Slot, e.InSlot, e.Got, e.Want)
}

// Fields is the canonical JSON of p, the identity of a profile. Empty
// lists marshal as [], not null.
func (p Profile) Fields() string {
	if p.PI == nil {
		p.PI = []Point{}
	}
	if p.Shot == nil {
		p.Shot = []Point{}
	}
	b, err := json.Marshal(p)
	if err != nil {
		panic(err) // plain numbers and strings cannot fail
	}
	return string(b)
}

// Label converts a label's ISO 8859-1 bytes to UTF-8 and trims zero
// bytes and spaces. The report stream's label is converted the same way.
func Label(b []byte) string {
	r := make([]rune, len(b))
	for i, c := range b {
		r[i] = rune(c)
	}
	return strings.Trim(string(r), "\x00 ")
}

func u16(img []byte, off int) int { return int(img[off]) | int(img[off+1])<<8 }

// tenth returns raw/10 as a float, so that decimals stay exact.
func tenth(raw int) float64 { return float64(raw) / 10 }

// Machine decodes the four profile slots, the profile settings of the
// whole machine, the doses and the PID 1 setpoint from img.
func (l Layout) Machine(img []byte) (Machine, error) {
	var m Machine
	if l.Firmware != "3.2" {
		return m, fmt.Errorf("no profile layout for firmware %s", l.Firmware)
	}
	need := doseBase32 + (len(doseNames32)-1)*doseSize32 + 10
	if len(img) < need {
		return m, fmt.Errorf("image has %d bytes, a profile read needs %d", len(img), need)
	}
	for i := range m.Slots {
		s, err := decodeSlot32(img, i+1)
		if err != nil {
			return Machine{}, err
		}
		m.Slots[i] = s
	}
	flag := func(off int, name string) (bool, error) {
		if img[off] > 1 {
			return false, fmt.Errorf("Profiles: %s reads 0x%02x, want 0 or 1", name, img[off]) //nolint:staticcheck // "Profiles" is the menu's name
		}
		return img[off] == 1, nil
	}
	var err error
	if m.Shared.ExecutePI, err = flag(executePI32, "execute PI"); err != nil {
		return Machine{}, err
	}
	if m.Shared.ExecuteShot, err = flag(executeShot32, "execute shot"); err != nil {
		return Machine{}, err
	}
	if m.Shared.DropEndsPI, err = flag(dropEndsPI32, "drop ends PI"); err != nil {
		return Machine{}, err
	}
	m.Shared.LimitG = tenth(int(img[limit32]))
	m.Shared.FloodBar = tenth(int(img[floodPressure32]))
	m.Shared.FloodPumpDeg = int(img[floodPumpPwr32])
	if img[inUse32] > profileSlots {
		return Machine{}, fmt.Errorf("Profiles: use reads 0x%02x, want 0 to %d", img[inUse32], profileSlots) //nolint:staticcheck // "Profiles" is the menu's name
	}
	m.InUse = int(img[inUse32])
	for i, name := range doseNames32 {
		base := doseBase32 + i*doseSize32
		m.Doses = append(m.Doses, Dose{
			Name:     name,
			VolumeML: float64(u16(img, base+2)),
			InG:      tenth(u16(img, base+4)),
			OutG:     tenth(u16(img, base+6)),
			Ratio:    tenth(u16(img, base+8)),
		})
	}
	if base, ok := l.State.Find(img); ok {
		for _, e := range l.State.Entries {
			if e.MCuPath == "PID 1/Setpoint" {
				v := tenth(u16(img, base+e.Offset))
				m.SetpointC = &v
				break
			}
		}
	}
	return m, nil
}

func decodeSlot32(img []byte, slot int) (Slot, error) {
	base := profileBase32 + (slot-1)*profileSize32
	for _, off := range slotReserved32 {
		want := slotReservedWant32[off]
		if got := img[base+off]; got != want {
			return Slot{}, &ReservedError{Slot: slot, InSlot: off, Got: got, Want: want}
		}
	}
	var s Slot
	s.Label = Label(img[base+slotLabel32 : base+slotLabel32+slotLabelLen32])

	var p Profile
	var err error
	if p.PI, err = decodePoints32(img, slot, "PI", base+slotPI32); err != nil {
		return Slot{}, err
	}
	if p.Shot, err = decodePoints32(img, slot, "shot", base+slotShot32); err != nil {
		return Slot{}, err
	}
	p.PIRepeat = int(img[base+slotPIRepeat32])
	p.PIWaitS = tenth(int(img[base+slotPIWait32]))
	p.ResizePIBar = tenth(int(img[base+slotResizePI32]))
	p.ResizeSBar = tenth(int(img[base+slotResizeS32]))
	switch img[base+slotEnd32] {
	case 0:
		p.End = "stop"
	case 1:
		p.End = "sustain"
	case 2:
		p.End = "full power"
	default:
		return Slot{}, fmt.Errorf("profile slot %d: end reads 0x%02x, want 0 to 2", slot, img[base+slotEnd32])
	}
	p.TrackFlowMLS = tenth(int(img[base+slotTrackFlow32]))
	p.TrackS = tenth(int(img[base+slotTrackS32]))
	p.CueS = int(img[base+slotCue32])
	p.PID1C = optTenth(u16(img, base+slotPID1C32))
	p.PID2C = optTenth(u16(img, base+slotPID2C32))
	if len(p.PI) == 0 && len(p.Shot) == 0 && p.PIRepeat == 0 && p.PIWaitS == 0 &&
		p.ResizePIBar == 0 && p.ResizeSBar == 0 && p.End == "stop" && p.TrackFlowMLS == 0 &&
		p.TrackS == 0 && p.CueS == 0 && p.PID1C == nil && p.PID2C == nil {
		s.Empty = true
		return s, nil
	}
	s.Profile = p
	return s, nil
}

// optTenth is raw/10, or nil for raw 0.
func optTenth(raw int) *float64 {
	if raw == 0 {
		return nil
	}
	v := tenth(raw)
	return &v
}

// decodePoints32 reads the nine points at off and cuts the list after the
// last point with a field set.
func decodePoints32(img []byte, slot int, kind string, off int) ([]Point, error) {
	var pts []Point
	last := 0
	for i := 0; i < profilePoints; i++ {
		var pt Point
		if t := u16(img, off+4*i); t != 0 {
			v := tenth(t - 1)
			pt.TimeS = &v
		}
		if b := u16(img, off+4*i+2); b != 0 {
			if b <= 180 {
				return nil, fmt.Errorf("profile slot %d: %s point %d holds raw pressure %d, a form medewi does not decode", slot, kind, i+1, b)
			}
			v := tenth(b - 181)
			pt.Bar = &v
		}
		if pt.TimeS != nil || pt.Bar != nil {
			last = i + 1
		}
		pts = append(pts, pt)
	}
	return pts[:last:last], nil
}
