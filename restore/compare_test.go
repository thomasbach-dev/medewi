package restore

import (
	"bytes"
	"reflect"
	"strconv"
	"testing"

	"github.com/thomasbach-dev/medewi/backup"
)

// image is an invented 4096-byte EEPROM image.
func image() []byte {
	img := make([]byte, 4096)
	for i := range img {
		img[i] = byte(i*7 + i>>8)
	}
	return img
}

// stateImage is image() with firmware 3.2's state block at base: the
// rest of the block's region is zero, and the block's bytes are 1, 2, ...
func stateImage(base int) []byte {
	img := image()
	clear(img[0x0003:0x0083])
	for i := range 0x1E {
		img[base+i] = byte(i + 1)
	}
	return img
}

// kc is PID 1 Kc of img as the layout prints it, with d added to its
// low byte.
func kc(img []byte, d int) string {
	v := int(img[0x0173]+byte(d)) | int(img[0x0174])<<8
	return strconv.FormatFloat(float64(v)/10, 'f', 1, 64)
}

func TestCompare(t *testing.T) {
	sent := stateImage(0x0021)
	cases := []struct {
		name, firmware string
		change         func(img []byte)
		want           Comparison
	}{
		{
			"identical", "3.2",
			func([]byte) {},
			Comparison{Identical: true},
		},
		{
			"counters only", "3.2",
			func(img []byte) { img[0x0033]++; img[0x0037]++ },
			Comparison{OnlyCounters: true, Rows: []Row{
				{Key: "0x0033", Label: "flow-meter ticks, resettable? (likely); a counter in the state block", Sent: "5139", Read: "5140", Counter: true},
				{Key: "0x0037", Label: "shot counter? (guess); a counter in the state block", Sent: "23", Read: "24", Counter: true},
			}},
		},
		{
			"a settings byte", "3.2",
			func(img []byte) { img[0x0173]-- },
			Comparison{Rows: []Row{
				{Key: "0x0173", Label: "PID 1 Kc (%/°) (confirmed)", Sent: kc(sent, 0), Read: kc(sent, -1)},
			}},
		},
		{
			"a setpoint of the state block and more", "3.2",
			func(img []byte) { img[0x0023]++; img[0x0037]++; img[0x0039]++; img[0x0800] ^= 0xFF },
			Comparison{Rows: []Row{
				{Key: "0x0023", Label: "PID 1 setpoint (°) (likely); a setpoint in the state block", Sent: "102.7", Read: "102.8"},
				{Key: "0x0037", Label: "shot counter? (guess); a counter in the state block", Sent: "23", Read: "24", Counter: true},
				{Key: "0x0039", Label: "(no known entry) in the state block", Sent: "19", Read: "1a"},
				{Key: "0x0800", Label: "(no known entry)", Sent: "08", Read: "f7"},
			}},
		},
		{
			"only a setpoint of the state block", "3.2",
			func(img []byte) { img[0x0023]++ },
			Comparison{Rows: []Row{
				{Key: "0x0023", Label: "PID 1 setpoint (°) (likely); a setpoint in the state block", Sent: "102.7", Read: "102.8"},
			}},
		},
		{
			"no layout", "3.1",
			func(img []byte) { img[0x0037]++ },
			Comparison{Rows: []Row{
				{Key: "0x0037", Label: "(no known entry)", Sent: "17", Read: "18"},
			}},
		},
		{
			"the state block moved", "3.2",
			func(img []byte) { copy(img, stateImage(0x003F)) },
			Comparison{Rows: []Row{
				{Key: "0x003F", Label: "(the state block moved)", Sent: "0x0021", Read: "0x003F"},
			}},
		},
		{
			"an unknown byte run", "3.2",
			func(img []byte) { img[0x0800] ^= 0xFF; img[0x0801] ^= 0xFF },
			Comparison{Rows: []Row{
				{Key: "0x0800", Label: "(no known entry)", Sent: "080f", Read: "f7f0"},
			}},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := bytes.Clone(sent)
			c.change(got)
			sentCopy := bytes.Clone(sent)
			cmp := Compare(sent, got, c.firmware)
			if !reflect.DeepEqual(cmp, c.want) {
				t.Errorf("got\n%+v\nwant\n%+v", cmp, c.want)
			}
			if !bytes.Equal(sent, sentCopy) {
				t.Error("Compare changed the image sent")
			}
		})
	}
}

// A guard: images of unequal length are never "only counters". (backup.Diff
// gives them "only in A" rows today, so this held before the "at least
// one row" rule too; it keeps the rule's intent tested.)
func TestCompareUnequalLength(t *testing.T) {
	sent := stateImage(0x0021)
	got := Compare(sent, sent[:2048], "3.2")
	if got.Identical || got.OnlyCounters {
		t.Errorf("got %+v, want neither identical nor only counters", got)
	}
}

// compareLayout is an invented layout: one entry at 0x10, a state block
// of 4 bytes in [0x100, 0x120) whose first two bytes are a counter.
var compareLayout = backup.Layout{
	Firmware: "9.9",
	Entries: []backup.Entry{
		{Offset: 0x10, Type: "u8", Scale: 1, Name: "level", MCuPath: "A/Level", Compare: true, Confidence: "confirmed"},
	},
	State: backup.Block{From: 0x100, To: 0x120, Size: 4, Entries: []backup.Entry{
		{Offset: 0, Type: "u16", Scale: 1, Name: "counter", Confidence: "likely"},
	}},
}

func TestCompareLayout(t *testing.T) {
	sent := make([]byte, 4096)
	sent[0x10] = 3
	copy(sent[0x108:], []byte{0x2A, 0x01, 0x05, 0x09})
	cases := []struct {
		name       string
		change     func(img []byte)
		haveLayout bool
		want       Comparison
	}{
		{"identical", func([]byte) {}, true, Comparison{Identical: true}},
		{
			"the counter", func(img []byte) { img[0x108]++ }, true,
			Comparison{OnlyCounters: true, Rows: []Row{
				{Key: "0x0108", Label: "counter (likely); a counter in the state block", Sent: "298", Read: "299", Counter: true},
			}},
		},
		{
			"a setting", func(img []byte) { img[0x10] = 4 }, true,
			Comparison{Rows: []Row{{Key: "0x0010", Label: "level (confirmed)", Sent: "3", Read: "4"}}},
		},
		{
			"no layout", func(img []byte) { img[0x108]++ }, false,
			Comparison{Rows: []Row{{Key: "0x0108", Label: "(no known entry)", Sent: "2a", Read: "2b"}}},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := bytes.Clone(sent)
			c.change(got)
			cmp := CompareLayout(sent, got, compareLayout, c.haveLayout)
			if !reflect.DeepEqual(cmp, c.want) {
				t.Errorf("got\n%+v\nwant\n%+v", cmp, c.want)
			}
		})
	}
}
