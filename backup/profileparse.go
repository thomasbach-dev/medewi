package backup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
)

// ParseProfile reads a profile's fields from JSON, as Fields writes them,
// and checks that the slot's EEPROM encoding (firmware 3.2) can hold each
// value. The result is in the form a machine read gives: values in
// tenths, point lists without trailing unset points; so its Fields is the
// identity a read of the same slot would have. Missing keys are zero or
// unset, except end; unknown keys and an empty profile are refused.
func ParseProfile(data []byte) (Profile, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var p Profile
	if err := dec.Decode(&p); err != nil {
		return Profile{}, fmt.Errorf("profile fields: not a JSON object of fields: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Profile{}, errors.New("profile fields: want one JSON object, found more after it")
	}
	var errs []error
	check := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}
	var err error
	p.PI, err = parsePoints("pi", p.PI)
	check(err)
	p.Shot, err = parsePoints("shot", p.Shot)
	check(err)
	check(intIn("pi_repeat", p.PIRepeat, 255))
	check(intIn("cue_s", p.CueS, 255))
	for _, v := range []struct {
		key string
		v   *float64
	}{
		{"pi_wait_s", &p.PIWaitS},
		{"resize_pi_bar", &p.ResizePIBar},
		{"resize_s_bar", &p.ResizeSBar},
		{"track_flow_ml_s", &p.TrackFlowMLS},
		{"track_s", &p.TrackS},
	} {
		*v.v, err = tenthIn(v.key, *v.v, 0, 255)
		check(err)
	}
	for _, v := range []struct {
		key string
		v   **float64
	}{{"pid1_c", &p.PID1C}, {"pid2_c", &p.PID2C}} {
		if *v.v != nil {
			x, err := tenthIn(v.key, **v.v, 1, 65535)
			if err != nil {
				err = fmt.Errorf("%w (null for none of its own)", err)
			}
			check(err)
			*v.v = &x
		}
	}
	switch p.End {
	case "stop", "sustain", "full power":
	default:
		check(fmt.Errorf(`end: %q, want "stop", "sustain" or "full power"`, p.End))
	}
	if len(errs) > 0 {
		return Profile{}, fmt.Errorf("profile fields: %w", joinErrs(errs))
	}
	if (Profile{End: "stop"}).Fields() == p.Fields() {
		return Profile{}, errors.New("profile fields: empty: no point and no other field set (an empty slot is no profile)")
	}
	return p, nil
}

// parsePoints checks a point list and cuts it after the last point with
// a field set, as decodePoints32 does.
func parsePoints(kind string, pts []Point) ([]Point, error) {
	if len(pts) > profilePoints {
		return nil, fmt.Errorf("%s: %d points, the slot holds %d", kind, len(pts), profilePoints)
	}
	var errs []error
	last := 0
	out := make([]Point, len(pts))
	for i, pt := range pts {
		if pt.TimeS != nil {
			v, err := tenthIn("time_s", *pt.TimeS, 0, 65534) // raw - 1
			if err != nil {
				errs = append(errs, fmt.Errorf("%s point %d: %w", kind, i+1, err))
			}
			out[i].TimeS = &v
		}
		if pt.Bar != nil {
			v, err := tenthIn("bar", *pt.Bar, 0, 65535-181) // raw - 181
			if err != nil {
				errs = append(errs, fmt.Errorf("%s point %d: %w", kind, i+1, err))
			}
			out[i].Bar = &v
		}
		if pt.TimeS != nil || pt.Bar != nil {
			last = i + 1
		}
	}
	if len(errs) > 0 {
		return nil, joinErrs(errs)
	}
	return out[:last:last], nil
}

// tenthIn checks that v is a whole number of tenths from lo/10 to hi/10
// and returns it as tenth gives it.
func tenthIn(key string, v float64, lo, hi int) (float64, error) {
	r := math.Round(v * 10)
	if math.Abs(v*10-r) > 1e-6 || r < float64(lo) || r > float64(hi) {
		return 0, fmt.Errorf("%s: %s, want %s to %s in steps of 0.1", key,
			strconv.FormatFloat(v, 'f', -1, 64), num1(lo), num1(hi))
	}
	return tenth(int(r)), nil
}

func intIn(key string, v, hi int) error {
	if v < 0 || v > hi {
		return fmt.Errorf("%s: %d, want 0 to %d", key, v, hi)
	}
	return nil
}

// num1 is raw/10 with one decimal.
func num1(raw int) string { return strconv.FormatFloat(tenth(raw), 'f', 1, 64) }

// CheckLabel trims s as Label does and checks that a slot's label field
// can hold it: at most slotLabelLen32 characters, each printable ISO
// 8859-1 (the label's encoding). "" is a slot without a name.
func CheckLabel(s string) (string, error) {
	s = strings.Trim(s, " ")
	n := 0
	for _, r := range s {
		n++
		if r < 0x20 || (r >= 0x7f && r < 0xa0) || r > 0xff {
			return "", fmt.Errorf("label: %q holds %q, want printable ISO 8859-1 characters", s, r)
		}
	}
	if n > slotLabelLen32 {
		return "", fmt.Errorf("label: %q has %d characters, the slot holds %d", s, n, slotLabelLen32)
	}
	return s, nil
}

// joinErrs joins errs on one line, "; " between them.
func joinErrs(errs []error) error {
	msgs := make([]string, len(errs))
	for i, e := range errs {
		msgs[i] = e.Error()
	}
	return errors.New(strings.Join(msgs, "; "))
}
