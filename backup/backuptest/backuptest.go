// Package backuptest holds shared synthetic fixtures for backup tests.
// All menu labels are invented.
package backuptest

import (
	"fmt"
	"math"
	"strings"
)

// Rec returns an Intel HEX data record (type 00) for data at addr, with
// its checksum.
func Rec(addr int, data []byte) string {
	b := []byte{byte(len(data)), byte(addr >> 8), byte(addr), 0}
	b = append(b, data...)
	var sum byte
	for _, c := range b {
		sum += c
	}
	return fmt.Sprintf(":%X%02X", b, -sum)
}

// ValidMCm returns a small invented MCm dump: two 16-byte records from
// 0x0000 and the firmware-form end record.
func ValidMCm() []string {
	a := make([]byte, 16)
	b := make([]byte, 16)
	for i := range a {
		a[i], b[i] = byte(i+1), byte(0x80+i)
	}
	return []string{Rec(0, a), Rec(16, b), ":00000001F"}
}

// Cell returns "| " x depth + s right-padded to 15 bytes.
func Cell(depth int, s string) string {
	for len(s) < 15 {
		s += " "
	}
	return strings.Repeat("| ", depth) + s
}

// ValidMCu returns a small invented MCu dump that passes every check. It
// ends with Cancel and contains a Latin-1 degree sign (0xB0).
func ValidMCu() []string {
	return []string{
		Cell(0, "Alpha..."),
		Cell(1, "Gain     1.0%\xb0"),
		Cell(1, "Ratio 1 :   5.0"),
		Cell(1, "Duration00m:03s"),
		Cell(1, "Beta..."),
		Cell(2, "Reset"),
		Cell(2, "Reset"),
		Cell(0, "Gamma        -"),
		Cell(0, "Cancel"),
	}
}

// Places of the test tables in the leva! 3.2 EEPROM image (issue #73):
// a flag byte per test (1 once it ran) and a table of u16 little-endian.
const (
	FlowFlag32      = 0x0F54
	PressureFlag32  = 0x0F55
	FlowTable32     = 0x0F56
	PressureTable32 = 0x0FA0
)

// FlowCurve returns an invented flow-test curve: 37 values in ml/min for
// 0°-180° every 5°, falling with the angle and 0 from 110° on.
func FlowCurve() []uint16 {
	c := make([]uint16, 37)
	for i := range c {
		if i < 22 {
			c[i] = uint16(400 - i*i/2 - i)
		}
	}
	return c
}

// PressureCurve returns an invented pressure-test curve: 46 values in
// centibar in the test's order (120°-50° every 2°, then 45°-0° every 5°),
// rising as the angle falls.
func PressureCurve() []uint16 {
	c := make([]uint16, 46)
	for i := range c {
		c[i] = uint16(150 + 20*i)
	}
	return c
}

// SetTables32 writes the curves little-endian into img at the 3.2 places
// and sets their flags to 1. A nil curve leaves that table and its flag
// alone.
func SetTables32(img []byte, flow, pressure []uint16) {
	put := func(flag, base int, c []uint16) {
		if c == nil {
			return
		}
		img[flag] = 1
		for i, v := range c {
			img[base+2*i], img[base+2*i+1] = byte(v), byte(v>>8)
		}
	}
	put(FlowFlag32, FlowTable32, flow)
	put(PressureFlag32, PressureTable32, pressure)
}

// Image32 returns a synthetic 3.2 image of 4096 bytes: the reserved bytes
// of all four slots set, both Execute bytes on, slot 1 in use, and the
// state block at 0x0003 with a PID 1 setpoint of 93.0°. Names and values
// are invented.
func Image32() []byte {
	img := make([]byte, 4096)
	for slot := 0; slot < 4; slot++ {
		base := 0x04FF + slot*0x6B
		copy(img[base+0x09:], []byte{0x01, 0x00, 0xb4, 0x00})
		copy(img[base+0x31:], []byte{0x01, 0x00, 0x00, 0x00})
	}
	img[0x04F9] = 1
	img[0x04FA] = 1
	img[0x04FB] = 1
	// The state block: a non-zero first byte, then the setpoint 930 at
	// block offset 2.
	img[0x0003] = 1
	img[0x0005], img[0x0006] = 930&0xff, 930>>8
	return img
}

// SetSlot32 writes label, right-aligned in nine bytes and padded with
// spaces, and the bytes of raw (offset in the slot to value) into slot
// 1-4 of img.
func SetSlot32(img []byte, slot int, label string, raw map[int]byte) {
	base := 0x04FF + (slot-1)*0x6B
	for i := 0; i < 9; i++ {
		img[base+i] = ' '
	}
	copy(img[base+9-len(label):], label)
	for off, v := range raw {
		img[base+off] = v
	}
}

// SetShotPoint32 sets shot point 1-9 of slot 1-4 in img to timeS seconds
// and bar, little-endian: time raw = tenths of a second + 1, pressure
// raw = tenths of a bar + 181.
func SetShotPoint32(img []byte, slot, point int, timeS, bar float64) {
	off := 0x04FF + (slot-1)*0x6B + 0x35 + (point-1)*4
	t := int(math.Round(timeS*10)) + 1
	p := int(math.Round(bar*10)) + 181
	img[off], img[off+1] = byte(t), byte(t>>8)
	img[off+2], img[off+3] = byte(p), byte(p>>8)
}
