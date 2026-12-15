package backup

import (
	"fmt"
	"sort"
)

var layout32 = Layout{Firmware: "3.2", Entries: sorted(
	[]Entry{
		{0x0087, "u8", 1, 0, "settings checksum (XOR)", "", false, "confirmed", "its change equals the XOR of the changed settings bytes in 16 backup pairs"},
		{0x0132, "u16", 0.1, 0, "PID 1 steam beep setpoint (°)", "PID 1/Steam beep/Setpoint", true, "likely", "equals MCu, unchanged"},
		{0x0134, "u16", 0.1, 0, "PID 1 eco setpoint (°)", "PID 1/Eco", true, "confirmed", "set by an apply, MCu showed the new value"},
		{0x0136, "u16", 0.1, 0, "PID 1 reset setpoint (°)", "PID 1/Reset", true, "likely", "equals MCu, unchanged"},
		{0x0138, "u16", 0.1, 0, "PID 1 user setpoint 1 (°)", "PID 1/SP User 1", true, "confirmed", "- -> 92.2 -> -"},
		{0x013A, "u16", 0.1, 0, "PID 1 user setpoint 2 (°)", "PID 1/SP User 2", true, "likely", "next to user setpoint 1, unset"},
		{0x013C, "u16", 0.1, 0, "PID 1 user setpoint 3 (°)", "PID 1/SP User 3", true, "likely", "next to user setpoint 2, unset"},
		{0x013E, "u16", 0.1, 0, "PID 1 safety limit (°)", "PID 1/Safety", true, "likely", "equals MCu, unchanged"},
		{0x0173, "u16", 0.1, 0, "PID 1 Kc (%/°)", "PID 1/Kc", true, "confirmed", "matches MCu 8.9 -> 8.8"},
		{0x0175, "u16", 0.1, 0, "PID 1 Ti (s)", "PID 1/Ti", true, "confirmed", "67.2 -> 72.3"},
		{0x0177, "u16", 0.1, 0, "PID 1 Td (s)", "PID 1/Td", true, "confirmed", "16.8 -> 18.1"},
		{0x0179, "u16", 0.1, 0, "PID 1 windup limit (%)", "PID 1/WU limit", true, "likely", "200 = MCu 20.0 %, unchanged"},
		{floodPressure32, "u8", 0.1, 0, "Profiles: flood pressure (bar)", "Profiles/Flood/Pressure", true, "confirmed", "0.7 -> 0.9 -> 0.7; 0 is -"},
		// The MCu shows the flow of this phase angle, not the angle.
		{floodPumpPwr32, "u8", 1, 0, "Profiles: flood pump power (°)", "Profiles/Flood/PumpPwr", false, "confirmed", "- -> 16 -> -"},
		{inUse32, "u8", 1, 0, "Profiles: Use (slot)", "Profiles/Use", false, "likely", "1 -> 3, MCu SOAK 1.0b -> DARK"},
		// The MCu shows / and - for these switches, not a number (switches32).
		{executePI32, "u8", 1, 0, "Profiles: execute PI (0 off, 1 on)", "Profiles/Execute PI", false, "confirmed", "on -> off -> on"},
		{executeShot32, "u8", 1, 0, "Profiles: execute shot (0 off, 1 on)", "Profiles/Execute shot", false, "confirmed", "on -> off -> on"},
		{dropEndsPI32, "u8", 1, 0, "Profiles: drop ends PI (0 off, 1 on)", "Profiles/Drop ends PI", false, "confirmed", "off -> on -> off"},
		{limit32, "u8", 0.1, 0, "Profiles: limit (g)", "Profiles/Limit", true, "confirmed", "0.2 -> 0.5 -> 0.2"},
		{0x08AA, "u16", 1, 0, "Eco: time to eco (min)", "Eco/Eco", true, "confirmed", "45 -> 46 -> 45"},
		{0x08AC, "u16", 1, 0, "Eco: time to standby (min)", "Eco/Standby", true, "confirmed", "90 -> 91 -> 90"},
		{flowFlag32, "u8", 1, 0, "flow test has data (0 no, 1 yes)", "", false, "confirmed", "0 -> 1 with the first flow test"},
		{pressureFlag32, "u8", 1, 0, "pressure test has data (0 no, 1 yes)", "", false, "confirmed", "0 -> 1 with the first pressure test"},
	},
	profileEntries32(),
	doseEntries32(),
	warmUpEntries32(),
), State: state32, Tables: tables32(), Checksum: checksum32, Ordered: ordered32, Ranges: ranges32(), Unset: unset32(), Words: words32, Switches: switches32}

// unset32 are the entries whose 0 the menu shows as "-". The evidence,
// besides every backup showing "-" exactly where they hold 0:
//
//   - the flood pressure: its range's Off, mapped "0.7 -> 0.9 -> 0.7; 0
//     is -";
//   - a profile's PID 1 setpoint (0 is "no setpoint of its own", see
//     Profile.PID1C), PID 2 setpoint, Resize PI, Resize S, Track, Cue,
//     PI Wait and PI Repeat: mapped in slot 4, "- -> value -> -" (their
//     entries); the other slots have the same structure. Track is the
//     path of the flow and the time; Set writes the flow, so "-" sets
//     the flow to 0 and leaves the time;
//   - PID 1/SP User 1: mapped "- -> 92.2 -> -";
//   - PID 1/SP User 2 and 3: the backups only (never set);
//   - Warm-Up/Vent/Duration: the warm-up mapping of 2026-12-10 (0 is
//     "-" there, see its entry).
//
// Not here: Profiles/Flood/PumpPwr (mapped "- -> 16 -> -"), whose raw 0
// the MCu shows as a flow rate once a flow test ran, not as "-".
func unset32() map[string]bool {
	u := map[string]bool{
		"Profiles/Flood/Pressure": true,
		"PID 1/SP User 1":         true,
		"PID 1/SP User 2":         true,
		"PID 1/SP User 3":         true,
		"Warm-Up/Vent/Duration":   true,
	}
	for slot := 1; slot <= profileSlots; slot++ {
		for _, f := range []string{"PID 1", "PID 2", "Resize PI", "Resize S", "Track", "Cue", "Edit PI.../Wait", "Edit PI.../Repeat"} {
			u[fmt.Sprintf("Profiles/Edit/%d/%s", slot, f)] = true
		}
	}
	return u
}

// words32 are the menu's words of entries without a range; the words of
// a profile's End are its range's Names. Warm-Up/Signal: all three were
// seen in the mapping (warmUpEntries32); what 0 is is not known.
var words32 = map[string][]string{
	"Warm-Up/Signal": {"", "BUZZER", "LED", "BUZZ+LED"},
}

// switches32 are the entries the menu shows as a switch, 1 on and 0 off
// (confirmed). The mapping sessions: Execute PI and Execute shot
// "on -> off -> on", Drop ends PI "off -> on -> off", the warm-up Ramp &
// Soak Enabled "on -> off -> on" (their entries). In every backup the
// MCu dump shows "/" at raw 1 and "-" at raw 0, at all four. The menu
// row on the LCD ends in the check mark (CGRAM 0x05, see
// docs/machine-behaviour.md) for on and in "-" for off. Set takes "on"
// and "off", not "/".
var switches32 = map[string]bool{
	"Profiles/Execute PI":             true,
	"Profiles/Execute shot":           true,
	"Profiles/Drop ends PI":           true,
	"PID 1/Ramp&Soak/Warm-Up/Enabled": true,
}

// ranges32 are the ranges the menu offered in the mapping sessions of
// 2026-12-07 (issue #117). Profiles/Use also offers "off"; how it is
// stored is not mapped, so the range holds the slots only.
func ranges32() map[string]Range {
	const menu = "menu, 2026-12-07"
	r := map[string]Range{
		"Profiles/Limit":          {Min: 0.2, Max: 1.0, Unit: "g", Source: menu},
		"Profiles/Flood/Pressure": {Min: 0.1, Max: 1.0, Off: "-", Unit: "bar", Source: menu},
		"Profiles/Use":            {Min: 1, Max: profileSlots, Source: menu},
	}
	for slot := 1; slot <= profileSlots; slot++ {
		r[fmt.Sprintf("Profiles/Edit/%d/End", slot)] = Range{Names: []string{"STOP", "SUSTAIN", "FULL POWER"}, Source: menu}
	}
	return r
}

// The warm-up program (menu Warm-Up) and its Ramp & Soak profile (menu
// PID 1/Ramp&Soak/Warm-Up), mapped on 2026-12-10: one round of menu
// edits read back in one backup, then restored. The firmware keeps both
// tables sorted (ordered32).
const (
	warmUpEnd32      = 0x06B9
	warmUpSignal32   = 0x06BB
	warmUpVentRead32 = 0x06C0
	warmUpVentDur32  = 0x06C2
	warmUpFlush32    = 0x06C4 // 16 records: u16 time, u16 duration, u8 phase angle
	warmUpFlushes    = 16
	warmUpFlushSize  = 5
	rsWarmUp32       = 0x01AF // the Ramp & Soak profile: Enabled, then the points
	rsPoints         = 8
	rsPointSize      = 4 // u16 time, u16 target
	rsFeedFwrd32     = 0x01D1
	rsSafety32       = 0x01DD
)

var ordered32 = []Ordered{
	{Name: "Warm-Up flush", Base: warmUpFlush32, Stride: warmUpFlushSize, Count: warmUpFlushes, Time: 0, Active: 2, Width: 2},
	{Name: "PID 1/Ramp&Soak/Warm-Up point", Base: rsWarmUp32 + 1, Stride: rsPointSize, Count: rsPoints, Time: 0, Active: 2, Width: 2},
}

func warmUpEntries32() []Entry {
	const probe = "set in the menu, read back at the predicted bytes (2026-12-10)"
	out := []Entry{
		{warmUpEnd32, "mmss16", 0.1, 0, "warm-up end", "Warm-Up/End", true, "confirmed", probe},
		{warmUpSignal32, "u8", 1, 0, "warm-up signal (1 BUZZER, 2 LED, 3 BUZZ+LED)", "Warm-Up/Signal", false, "confirmed", "all three seen"},
		{warmUpVentRead32, "u16", 0.1, 0, "warm-up vent reading (°)", "Warm-Up/Vent/Reading", true, "confirmed", probe},
		{warmUpVentDur32, "u16", 0.1, 0, "warm-up vent duration (s; 0 is -)", "Warm-Up/Vent/Duration", true, "confirmed", probe},
		{rsWarmUp32, "u8", 1, 0, "Ramp & Soak warm-up enabled (0 off, 1 on)", "PID 1/Ramp&Soak/Warm-Up/Enabled", false, "confirmed", "on -> off -> on"},
		{rsFeedFwrd32, "u8", 1, 0, "Ramp & Soak warm-up feed forward (%)", "PID 1/Ramp&Soak/Warm-Up/Feed Fwrd", true, "confirmed", probe},
		{rsSafety32, "u16", 0.1, 0, "Ramp & Soak warm-up safety (°)", "PID 1/Ramp&Soak/Warm-Up/Safety", true, "confirmed", probe},
	}
	// Flushes 1-13 and points 1-3 changed in the mapping backups; the
	// rest follow by the stride.
	conf := func(n, seen int) (string, string) {
		if n <= seen {
			return "confirmed", probe
		}
		return "likely", "same stride as the records before it"
	}
	for n := 1; n <= warmUpFlushes; n++ {
		base := warmUpFlush32 + (n-1)*warmUpFlushSize
		path := fmt.Sprintf("Warm-Up/%d/", n)
		c, ev := conf(n, 13)
		out = append(out,
			Entry{base, "mmss16", 0.1, 0, fmt.Sprintf("warm-up flush %d time", n), path + "Time", true, c, ev},
			Entry{base + 2, "mmss16", 0.1, 0, fmt.Sprintf("warm-up flush %d duration (0: off)", n), path + "Duration", true, c, ev},
			Entry{base + 4, "angle8", 1, 0, fmt.Sprintf("warm-up flush %d pump power (phase angle)", n), path + "PumpPwr", false, c, ev},
		)
	}
	for n := 1; n <= rsPoints; n++ {
		base := rsWarmUp32 + 1 + (n-1)*rsPointSize
		path := fmt.Sprintf("PID 1/Ramp&Soak/Warm-Up/%d/", n)
		c, ev := conf(n, 3)
		out = append(out,
			Entry{base, "mmss16", 0.1, 0, fmt.Sprintf("Ramp & Soak warm-up point %d time", n), path + "Time", true, c, ev},
			Entry{base + 2, "target16", 1, 0, fmt.Sprintf("Ramp & Soak warm-up point %d target", n), path + "Target", true, c, ev},
		)
	}
	return out
}

// The test tables (issue #73): after Run › Test flow and Run › Test
// pressure the firmware stores the curve it measured, the values MCf and
// MCb return. A flag byte per test turns 1 once it ran. Flags and tables
// lie outside the region the checksum is known to cover.
const (
	flowFlag32      = 0x0F54
	pressureFlag32  = 0x0F55
	flowTable32     = 0x0F56
	pressureTable32 = 0x0FA0
)

// tables32 lists the flow table (37 points, 0°-180° every 5°) and the
// pressure table (46 points in the test's own order: 120°-50° every 2°,
// then 45°-0° every 5°). Both hold u16 little-endian, like every entry.
func tables32() []Table {
	var flow, pressure []Entry
	for i := 0; i < 37; i++ {
		flow = append(flow, Entry{
			flowTable32 + 2*i, "u16", 1, 0, fmt.Sprintf("flow test at %d° (ml/min)", 5*i), "", false,
			"likely", "values equal MCf of the same day; the unit is inferred from the report's flow rate at full power",
		})
	}
	var angles []int
	for a := 120; a >= 50; a -= 2 {
		angles = append(angles, a)
	}
	for a := 45; a >= 0; a -= 5 {
		angles = append(angles, a)
	}
	for i, a := range angles {
		pressure = append(pressure, Entry{
			pressureTable32 + 2*i, "u16", 0.01, 0, fmt.Sprintf("pressure test at %d° (bar)", a), "", false,
			"confirmed", "values equal MCb of the same day; raw in centibar",
		})
	}
	return []Table{{Flag: flowFlag32, Entries: flow}, {Flag: pressureFlag32, Entries: pressure}}
}

// checksum32: in every one of 16 backup pairs the change of 0x0087
// equals the XOR of the changed settings bytes. The region is the span
// of the bytes seen changing; the real one is at least that wide.
var checksum32 = Checksum{Offset: 0x0087, From: 0x0128, To: 0x08AD}

// state32 is the block of counters and current setpoints. It was seen at
// 0x0021 (until 2026-11-21) and at 0x003F (2026-11-27), after its second
// byte had wrapped: it seems to move by its own length every 256 saves.
// The region runs from the image's three header bytes to the bytes before
// the checksum; where the block goes after 0x005D is not known.
var state32 = Block{From: 0x0003, To: 0x0083, Size: 0x1E, Entries: []Entry{
	{0x01, "u8", 1, 0, "run counter?", "", false, "guess", "+5 = runs 5-9; the block moved after it wrapped"},
	{0x02, "u16", 0.1, 0, "PID 1 setpoint (°)", "PID 1/Setpoint", true, "likely", "equals MCu in every backup, unchanged"},
	{0x04, "u16", 0.1, 0, "PID 2 setpoint (°)?", "PID 2/Setpoint", true, "likely", "equals MCu in every backup, unchanged"},
	{0x06, "u24", 1, 0, "flow-meter ticks, lifetime?", "", false, "likely", "+1006 = sum of field_31 over runs 5-9"},
	{0x0E, "u24", 1, 0, "flow-meter ticks, copy or trip", "", false, "likely", "same values as the lifetime ticks"},
	{0x12, "u16", 1, 0, "flow-meter ticks, resettable?", "", false, "likely", "+1006"},
	{0x16, "u8", 1, 0, "shot counter?", "", false, "guess", "+1 = one shot"},
}}

// Pressure profiles: four slots of profileSize32 bytes. A slot starts
// with its 9-character name (right-aligned, space-padded; a cleared name
// is nine spaces, a never-used one nine zero bytes).
const (
	profileBase32 = 0x04FF
	profileSize32 = 0x6B
	profileSlots  = 4
	profilePoints = 9
)

// Offsets within a slot.
const (
	slotLabel32     = 0x00 // 9 bytes
	slotLabelLen32  = 9
	slotPI32        = 0x0D // 9 points of u16 time, u16 pressure
	slotShot32      = 0x35 // same
	slotResizePI32  = 0x59
	slotResizeS32   = 0x5B
	slotPIRepeat32  = 0x5D
	slotPIWait32    = 0x5E
	slotEnd32       = 0x60
	slotTrackFlow32 = 0x62
	slotTrackS32    = 0x64
	slotCue32       = 0x66
	slotPID1C32     = 0x67
	slotPID2C32     = 0x69
)

// slotReserved32 are the bytes of a slot that no step of the mapping moved.
// They hold slotReservedWant32 in every slot of every backup seen.
var slotReserved32 = []int{
	0x09, 0x0A, 0x0B, 0x0C, 0x31, 0x32, 0x33, 0x34,
	0x5A, 0x5C, 0x5F, 0x61, 0x63, 0x65,
}

// slotReservedWant32 maps a reserved offset to its value.
var slotReservedWant32 = map[int]byte{
	0x09: 0x01, 0x0A: 0x00, 0x0B: 0xb4, 0x0C: 0x00,
	0x31: 0x01, 0x32: 0x00, 0x33: 0x00, 0x34: 0x00,
	0x5A: 0x00, 0x5C: 0x00, 0x5F: 0x00, 0x61: 0x00, 0x63: 0x00, 0x65: 0x00,
}

// The settings of the whole machine under Profiles.
const (
	floodPressure32 = 0x04F6
	floodPumpPwr32  = 0x04F8
	inUse32         = 0x04F9
	executePI32     = 0x04FA
	executeShot32   = 0x04FB
	dropEndsPI32    = 0x04FC
	limit32         = 0x04FD
)

// profileEntries32 lists the entries of the four profile slots. Slot 4
// was edited on 2026-11-27 (confirmed); the other slots have the same
// structure and their values equal the MCu (likely).
func profileEntries32() []Entry {
	var out []Entry
	for slot := 1; slot <= profileSlots; slot++ {
		base := profileBase32 + (slot-1)*profileSize32
		path := fmt.Sprintf("Profiles/Edit/%d/", slot)
		name := fmt.Sprintf("Profile %d ", slot)
		conf := func(edited bool, evidence string) (string, string) {
			if slot == 4 && edited {
				return "confirmed", evidence
			}
			return "likely", "same structure as slot 4, equals MCu"
		}
		for _, part := range []struct {
			menu, label string
			off, edited int // edited: how many points were changed in slot 4
		}{{"Edit PI...", "PI", slotPI32, 1}, {"Edit shot...", "shot", slotShot32, 3}} {
			for pt := 1; pt <= profilePoints; pt++ {
				off := base + part.off + 4*(pt-1)
				c, ev := conf(pt <= part.edited, "- -> set -> -; raw = tenths of a second + 1")
				out = append(out, Entry{
					off, "u16", 0.1, 1, fmt.Sprintf("%s%s point %d time (s)", name, part.label, pt),
					fmt.Sprintf("%s%s/%d/Time", path, part.menu, pt), true, c, ev,
				})
				c, ev = conf(pt <= part.edited, "- -> set -> -; raw = tenths of a bar + 181")
				out = append(out, Entry{
					off + 2, "u16", 0.1, 181, fmt.Sprintf("%s%s point %d pressure (bar)", name, part.label, pt),
					fmt.Sprintf("%s%s/%d/Pump", path, part.menu, pt), true, c, ev,
				})
			}
		}
		c, ev := conf(true, "- -> 5 -> -")
		out = append(out, Entry{base + slotPIRepeat32, "u8", 1, 0, name + "PI repeat", path + "Edit PI.../Repeat", true, c, ev})
		c, ev = conf(true, "- -> 4.4 -> -")
		out = append(out, Entry{base + slotPIWait32, "u8", 0.1, 0, name + "PI wait (s)", path + "Edit PI.../Wait", true, c, ev})
		c, ev = conf(true, "- -> 1.5 -> - (0f)")
		out = append(out, Entry{base + slotResizePI32, "u8", 0.1, 0, name + "resize PI (bar)", path + "Resize PI", true, c, ev})
		c, ev = conf(true, "- -> 2.5 -> - (19)")
		out = append(out, Entry{base + slotResizeS32, "u8", 0.1, 0, name + "resize S (bar)", path + "Resize S", true, c, ev})
		c, ev = conf(true, "all three set")
		out = append(out, Entry{base + slotEnd32, "u8", 1, 0, name + "end (0 STOP, 1 SUSTAIN, 2 FULL POWER)", path + "End", false, c, ev})
		// The two Track entries share one MCu path, so neither is compared:
		// the cross-check finds an entry by its path.
		c, ev = conf(true, "- -> 3.5 -> - (23)")
		out = append(out, Entry{base + slotTrackFlow32, "u8", 0.1, 0, name + "track flow (ml/s)", path + "Track", false, c, ev})
		c, ev = conf(true, "- -> 4.5 -> - (2d)")
		out = append(out, Entry{base + slotTrackS32, "u8", 0.1, 0, name + "track time (s)", path + "Track", false, c, ev})
		c, ev = conf(true, "- -> 23 -> - (17)")
		out = append(out, Entry{base + slotCue32, "u8", 1, 0, name + "cue (s)", path + "Cue", true, c, ev})
		c, ev = conf(true, "- -> 93.3 -> -")
		out = append(out, Entry{base + slotPID1C32, "u16", 0.1, 0, name + "PID 1 setpoint (°)", path + "PID 1", true, c, ev})
		c, ev = conf(true, "- -> 120.0 -> - (b0 04)")
		out = append(out, Entry{base + slotPID2C32, "u16", 0.1, 0, name + "PID 2 setpoint (°)", path + "PID 2", true, c, ev})
	}
	return out
}

// Doses: eleven records of doseSize32 bytes in menu order. Which fields
// the MCu shows depends on the dose's method (Volume, or In/Out/Ratio).
const (
	doseBase32 = 0x079E
	doseSize32 = 0x11
)

// doseNames32 are the MCu labels; "Cococa" is the firmware's spelling.
var doseNames32 = []string{
	"Ristretto", "Espresso", "Lungo", "Dbl Ristretto", "Dbl Espresso", "Cafe Creme",
	"Allonge", "Cococa", "Tea", "Americano", "Americano XL",
}

func doseEntries32() []Entry {
	var out []Entry
	for i, dose := range doseNames32 {
		base := doseBase32 + i*doseSize32
		path := "Doses/" + dose + "/"
		conf, ev := "likely", "same structure as Lungo, equals MCu where the method shows it"
		switch dose {
		case "Lungo":
			conf, ev = "confirmed", "110 -> 123 -> 110"
		case "Dbl Espresso":
			conf, ev = "confirmed", "changed together with the MCu on 2026-11-21"
		}
		const byWeight = "equals MCu in every dose by weight"
		out = append(out,
			Entry{base + 2, "u16", 1, 0, dose + " volume (ml)", path + "Volume", true, conf, ev},
			Entry{base + 4, "u16", 0.1, 0, dose + " in (g)", path + "In", true, "likely", byWeight},
			Entry{base + 6, "u16", 0.1, 0, dose + " out (g)", path + "Out", true, "likely", byWeight},
			Entry{base + 8, "u16", 0.1, 0, dose + " ratio 1:x", path + "Ratio 1 :", true, "likely", byWeight},
		)
	}
	return out
}

// sorted joins entry lists and orders them by offset.
func sorted(lists ...[]Entry) []Entry {
	var out []Entry
	for _, l := range lists {
		out = append(out, l...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Offset < out[j].Offset })
	return out
}
