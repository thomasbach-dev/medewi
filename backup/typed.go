package backup

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Typed entries: a Type that is more than a width. Its raw value has a
// text form of its own, the one the MCu prints, unit included:
//
//	mmss16    u16, tenths of a second; "03m:30s" (Scale 0.1, the value
//	          in seconds). The MCu cuts tenths off: 2.5 s shows as
//	          "00m:02s"; Format shows them ("00m:02.5s"), and
//	          Encode takes that form too.
//	target16  u16, a Ramp & Soak target (Scale 1, the value is raw):
//	          0 "-", 1 "PID", 2-102 a heat output of 0-100 % ("40%"),
//	          103 and up a setpoint in tenths of a degree above 0
//	          ("110.0°" is 1203).
//	angle8    u8, a pump power as a phase angle in degrees ("88°").
//	          After a flow test the MCu shows it as a flow rate
//	          ("4.7ML/S"), so it is never compared; a flow rate is
//	          refused as a value.

// mmssMax is the longest time the menu takes, 99m:59s, in seconds.
const mmssMax = 99*60 + 59

// typedWidth is the width of a typed entry, 0 for any other type.
func typedWidth(typ string) int {
	switch typ {
	case "mmss16", "target16":
		return 2
	case "angle8":
		return 1
	}
	return 0
}

// OwnUnit reports whether Format prints the value with its unit, as the
// MCu does: true for the typed entries.
func (e Entry) OwnUnit() bool { return typedWidth(e.Type) > 0 }

// formatTyped is Format for a typed entry; ok is false for any other.
func (e Entry) formatTyped(value float64) (s string, ok bool) {
	switch e.Type {
	case "mmss16":
		return formatMMSS(int(math.Round(value * 10))), true
	case "target16":
		return formatTarget(uint32(math.Round(value))), true
	case "angle8":
		return strconv.Itoa(int(math.Round(value))) + "°", true
	}
	return "", false
}

// formatMMSS prints tenths of a second as the MCu does, with the tenths
// when there are any.
func formatMMSS(tenths int) string {
	s := tenths / 10
	out := fmt.Sprintf("%02dm:%02d", s/60, s%60)
	if t := tenths % 10; t != 0 {
		out += fmt.Sprintf(".%d", t)
	}
	return out + "s"
}

func formatTarget(raw uint32) string {
	switch {
	case raw == 0:
		return "-"
	case raw == 1:
		return "PID"
	case raw <= 102:
		return fmt.Sprintf("%d%%", raw-2)
	}
	return fmt.Sprintf("%.1f°", float64(raw-103)/10)
}

// encodeTyped is Encode for a typed entry; ok is false for any other.
func (e Entry) encodeTyped(value string) (raw uint32, ok bool, err error) {
	value = strings.TrimSpace(value)
	switch e.Type {
	case "mmss16":
		raw, err = encodeMMSS(value)
	case "target16":
		raw, err = encodeTarget(value)
	case "angle8":
		raw, err = encodeAngle(value)
	default:
		return 0, false, nil
	}
	return raw, true, err
}

// encodeMMSS takes "03m:30s" or "3:30" (whole seconds, as the menu),
// minutes and seconds with one digit of tenths as Format prints them
// ("00m:02.5s", "0:2.5") or a number of seconds, "2.5s" or "2.5", in
// tenths.
func encodeMMSS(value string) (uint32, error) {
	bad := fmt.Errorf(`%q is no time: want minutes and seconds ("03m:30s", "3:30", "00m:02.5s") or seconds ("2.5s")`, value)
	var tenths int
	if mm, ss, found := strings.Cut(value, ":"); found {
		ss = strings.TrimSuffix(ss, "s")
		t := 0
		if whole, tenth, dotted := strings.Cut(ss, "."); dotted {
			// Tenths: digits, a dot, one digit.
			if !allDigits(whole) || len(tenth) != 1 || !allDigits(tenth) {
				return 0, bad
			}
			ss, t = whole, int(tenth[0]-'0')
		}
		m, err1 := strconv.Atoi(strings.TrimSuffix(mm, "m"))
		s, err2 := strconv.Atoi(ss)
		if err1 != nil || err2 != nil || m < 0 || s < 0 {
			return 0, bad
		}
		if m > 99 || s > 59 {
			return 0, fmt.Errorf("%q: the menu takes 00m:00s to 99m:59s", value)
		}
		tenths = (m*60+s)*10 + t
	} else {
		f, err := strconv.ParseFloat(strings.TrimSuffix(value, "s"), 64)
		if err != nil || f < 0 {
			return 0, bad
		}
		tenths = int(math.Round(f * 10))
		if math.Abs(float64(tenths)-f*10) > 1e-6 {
			return 0, fmt.Errorf("%q is not a multiple of 0.1 s", value)
		}
	}
	if tenths > mmssMax*10 {
		return 0, fmt.Errorf("%q is longer than the menu's 99m:59s", value)
	}
	return uint32(tenths), nil
}

// allDigits reports whether s is one or more ASCII digits.
func allDigits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

// encodeTarget takes "-", "PID", a heat output ("40%") or a setpoint
// ("105.0°", "105.0°C", "105.0C"). A bare number is refused: it could
// be either.
func encodeTarget(value string) (uint32, error) {
	switch value {
	case "-":
		return 0, nil
	case "PID":
		return 1, nil
	}
	if n, ok := strings.CutSuffix(value, "%"); ok {
		p, err := strconv.Atoi(n)
		if err != nil || p < 0 || p > 100 {
			return 0, fmt.Errorf("%q: a heat output is a whole percentage from 0%% to 100%%", value)
		}
		return uint32(p + 2), nil
	}
	n := strings.TrimSuffix(value, "C")
	if n2, ok := strings.CutSuffix(n, "°"); ok || n != value {
		f, err := strconv.ParseFloat(n2, 64)
		tenths := math.Round(f * 10)
		switch {
		case err != nil || f < 0:
			return 0, fmt.Errorf("%q is no setpoint", value)
		case math.Abs(tenths-f*10) > 1e-6:
			return 0, fmt.Errorf("%q is not a multiple of 0.1°", value)
		case tenths+103 > math.MaxUint16:
			return 0, fmt.Errorf("%q does not fit the entry", value)
		}
		return uint32(tenths) + 103, nil
	}
	return 0, fmt.Errorf(`%q is no target: want "PID", "-", a heat output ("40%%") or a setpoint ("105.0°")`, value)
}

// encodeAngle takes a whole number of degrees from 0 to 180, with or
// without "°".
func encodeAngle(value string) (uint32, error) {
	a, err := strconv.Atoi(strings.TrimSuffix(value, "°"))
	if err != nil || a < 0 || a > 180 {
		return 0, fmt.Errorf("%q: the pump power is a phase angle, a whole number from 0° to 180°", value)
	}
	return uint32(a), nil
}

// matchesTyped compares the MCu's text for a typed entry with its value.
// known is false for a type it does not compare, or for a time the
// MCu text does not read as.
func (e Entry) matchesTyped(mcu string, value float64) (match, known bool) {
	mcu = strings.TrimSpace(mcu)
	switch e.Type {
	case "mmss16":
		raw, err := encodeMMSS(mcu)
		if err != nil || !strings.Contains(mcu, ":") {
			return false, false
		}
		// The MCu cuts the tenths off.
		return int(raw) == int(math.Round(value*10))/10*10, true
	case "target16":
		return mcu == formatTarget(uint32(math.Round(value))), true
	}
	return false, false
}

// Ordered is a table of records the firmware keeps sorted when the menu
// edits it: the active records first, by time, then the others. A
// record is active when its field at Active (Width bytes) is not zero;
// its time is the u16 at Time. Name and the record's number (from 1)
// name a record in an error.
type Ordered struct {
	Name                string
	Base, Stride, Count int
	Time, Active, Width int
}

// CheckOrder refuses an edit (old to img) that leaves a table of the
// layout in another order than the firmware's: an active record after
// an inactive one, or an active record not later than the one before.
// A table the edit does not change is not checked.
func (l Layout) CheckOrder(old, img []byte) error {
	var errs []error
	for _, o := range l.Ordered {
		end := o.Base + o.Stride*o.Count
		if end > len(img) || end > len(old) || bytes.Equal(old[o.Base:end], img[o.Base:end]) {
			continue
		}
		u := func(off, width int) int {
			v := 0
			for i := width - 1; i >= 0; i-- {
				v = v<<8 | int(img[off+i])
			}
			return v
		}
		inactive, prev, prevTime := 0, 0, 0
		for i := 1; i <= o.Count; i++ {
			rec := o.Base + (i-1)*o.Stride
			if u(rec+o.Active, o.Width) == 0 {
				if inactive == 0 {
					inactive = i
				}
				continue
			}
			t := u(rec+o.Time, 2)
			switch {
			case inactive > 0:
				errs = append(errs, fmt.Errorf("%s %d is active, but %s %d before it is not: the machine keeps the active ones first",
					o.Name, i, o.Name, inactive))
			case prev > 0 && t <= prevTime:
				errs = append(errs, fmt.Errorf("%s %d (at %s) is not later than %s %d (at %s): the machine keeps the active ones sorted by time",
					o.Name, i, formatMMSS(t), o.Name, prev, formatMMSS(prevTime)))
			}
			if inactive > 0 {
				break
			}
			prev, prevTime = i, t
		}
	}
	return errors.Join(errs...)
}
