package sim

import (
	"bytes"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
)

// testImage returns 4096 bytes: byte(i) ^ seed.
func testImage(seed byte) []byte {
	img := make([]byte, imageSize)
	for i := range img {
		img[i] = byte(i) ^ seed
	}
	return img
}

// hexText is the dump of img as a sender gives it: CR LF line ends.
func hexText(img []byte) []byte {
	return bytes.ReplaceAll(backup.EncodeMCm(img, false), []byte("\n"), []byte("\r\n"))
}

func erased() []byte { return bytes.Repeat([]byte{0xFF}, imageSize) }

func TestHexStreamWhole(t *testing.T) {
	a, img := testImage(0x5A), erased()
	var h hexStream
	if !h.feed(hexText(a), img) {
		t.Error("feed reported no write")
	}
	if !bytes.Equal(img, a) {
		t.Error("image differs")
	}
	if !h.sawEnd() {
		t.Error("end record not seen")
	}
}

func TestHexStreamPieces(t *testing.T) {
	a, img := testImage(0x5A), erased()
	text := hexText(a)
	for len(text)%128 != 0 {
		text = append(text, 0x1A)
	}
	var h hexStream
	for i := 0; i < len(text); i += 128 {
		h.feed(text[i:i+128], img)
	}
	if !bytes.Equal(img, a) {
		t.Error("image differs")
	}
	if !h.sawEnd() {
		t.Error("end record not seen")
	}
}

func TestHexStreamPartial(t *testing.T) {
	a, b := testImage(0x5A), testImage(0x33)
	lines := bytes.SplitAfter(hexText(a), []byte("\n"))
	var h hexStream
	img := append([]byte(nil), b...)
	h.feed(bytes.Join(lines[:30], nil), img)
	want := append(append([]byte(nil), a[:480]...), b[480:]...)
	if !bytes.Equal(img, want) {
		t.Error("image is not 480 bytes of a, then b")
	}
	if h.sawEnd() {
		t.Error("end record seen")
	}
}

func TestHexStreamLF(t *testing.T) {
	a, img := testImage(0x5A), erased()
	text := bytes.TrimSuffix(backup.EncodeMCm(a, true), []byte("\n"))
	if !bytes.HasSuffix(text, []byte(":00000001FF")) {
		t.Fatal("test text has no standard end record")
	}
	var h hexStream
	h.feed(append(text, '\n'), img)
	if !bytes.Equal(img, a) {
		t.Error("image differs")
	}
	if !h.sawEnd() {
		t.Error("end record not seen")
	}
}

// A last line without a line end is never taken: an end record followed
// only by the 0x1A padding is not seen.
func TestHexStreamNoFinalLineEnd(t *testing.T) {
	a, img := testImage(0x5A), erased()
	text := bytes.TrimSuffix(hexText(a), []byte("\r\n"))
	if !bytes.HasSuffix(text, []byte(":00000001F")) {
		t.Fatal("test text does not end in the end record")
	}
	for len(text)%128 != 0 {
		text = append(text, 0x1A)
	}
	var h hexStream
	h.feed(text, img)
	if !bytes.Equal(img, a) {
		t.Error("image differs")
	}
	if h.sawEnd() {
		t.Error("end record seen")
	}
}

func TestHexStreamRubbish(t *testing.T) {
	a := testImage(0x5A)
	good := strings.SplitAfter(string(backup.EncodeMCm(a, false)), "\n")[0]
	bad := []byte(":10000000" + strings.Repeat("00", 16) + "00\r\n")  // checksum is 0, record is not
	past := []byte(":10FFF800" + strings.Repeat("00", 16) + "F9\r\n") // checksum is right, range is not
	long := append(bytes.Repeat([]byte("A"), 700), '\n')
	ctl := make([]byte, 0x20)
	for i := range ctl {
		ctl[i] = byte(i)
	}
	ctl = append(ctl, '\n')

	img := erased()
	var h hexStream
	for _, p := range [][]byte{bad, past, long, ctl} {
		if h.feed(p, img) {
			t.Errorf("feed wrote for %q", p[:min(len(p), 20)])
		}
	}
	if !bytes.Equal(img, erased()) {
		t.Error("image changed")
	}
	// A long line without LF, fed in pieces, is dropped up to its LF.
	h = hexStream{}
	for range 7 {
		h.feed(bytes.Repeat([]byte("B"), 100), img)
	}
	if !h.feed([]byte("BB\r\n"+good), img) {
		t.Error("good record after rubbish not written")
	}
	if !bytes.Equal(img[:16], a[:16]) {
		t.Error("good record has wrong bytes")
	}
}

func TestImageFromFixture(t *testing.T) {
	a := testImage(0x5A)
	lines := mcmLines(a)
	s := New(Config{Responses: map[string][]string{"MCm": lines}})
	if !bytes.Equal(s.Image(), a) {
		t.Error("image differs")
	}
}

func TestImageDefault(t *testing.T) {
	raw, err := os.ReadFile("../testdata/fixtures/synthetic/responses.json")
	if err != nil {
		t.Fatal(err)
	}
	var resp map[string][]string
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp["MCm"]) == 0 {
		t.Fatal("synthetic fixture has no MCm")
	}
	for name, r := range map[string]map[string][]string{
		"synthetic": resp,
		"none":      nil,
	} {
		if got := New(Config{Responses: r}).Image(); !bytes.Equal(got, erased()) {
			t.Errorf("%s: image is not 4096 x 0xFF", name)
		}
	}
}

func TestMCmBeforeWrite(t *testing.T) {
	want := []string{"one", "two", "three"}
	s := start(t, Config{Responses: map[string][]string{"MCm": want}})
	c, r := dial(t, s)
	readLine(t, r, c)
	if _, err := c.Write([]byte("MCm\r\n")); err != nil {
		t.Fatal(err)
	}
	for _, w := range want {
		if got := readLine(t, r, c); got != w+"\r\n" {
			t.Fatalf("got %q, want %q", got, w)
		}
	}
}

func TestMCmImageHook(t *testing.T) {
	a, b := testImage(0x5A), testImage(0x33)
	seen := 0
	h, boot, main := bootAndMain(t, Config{
		Responses: imageResp(a),
		MCmImage: func(img []byte) []byte {
			seen++
			img[0x0200] ^= 0xFF
			return img
		},
	})
	enterWaiting(t, h, boot, main)
	if err := sendImage(t, h, boot, hexText(b)); err != nil {
		t.Fatalf("Send: %v", err)
	}
	expectBytes(t, main, promptText+"C"+acks(92))
	_ = boot.Close()
	h.waitFor(t, "firmware starting", lineIs(lineStarting))
	h.advance(t, 400*time.Millisecond)
	expectBytes(t, main, pongGreeting)
	sendBytes(t, main, "MCm\r\n")
	want := append([]byte(nil), b...)
	want[0x0200] ^= 0xFF
	expectBytes(t, main, string(hexText(want)))
	expectSilence(t, main)
	if seen != 1 {
		t.Fatalf("hook ran %d times, want 1", seen)
	}
	expectImage(t, h, b)
}

func TestMCuLinesHook(t *testing.T) {
	a := testImage(0x5A)
	seen := 0
	s := start(t, Config{
		Responses: map[string][]string{"MCu": {"old"}},
		MCuLines: func(img []byte) []string {
			seen++
			img[0] = 0 // a copy: the stored image stays
			return []string{"hook", strconv.Itoa(len(img))}
		},
	})
	c, r := dial(t, s)
	readLine(t, r, c)
	ask := func() {
		t.Helper()
		if _, err := c.Write([]byte("MCu\r\n")); err != nil {
			t.Fatal(err)
		}
		for _, w := range []string{"hook", "4096"} {
			if got := readLine(t, r, c); got != w+"\r\n" {
				t.Fatalf("got %q, want %q", got, w)
			}
		}
	}
	ask()
	s.writeImage(hexText(a), &hexStream{})
	ask()
	if seen != 2 {
		t.Fatalf("hook ran %d times, want 2", seen)
	}
	if !bytes.Equal(s.Image(), a) {
		t.Error("stored image changed")
	}
}

func TestMCmAfterWrite(t *testing.T) {
	a := testImage(0x5A)
	s := start(t, Config{Responses: map[string][]string{"MCm": {"old"}}})
	s.writeImage(hexText(a), &hexStream{})
	c, r := dial(t, s)
	readLine(t, r, c)
	if _, err := c.Write([]byte("MCm\r\n")); err != nil {
		t.Fatal(err)
	}
	want := mcmLines(a)
	if len(want) != 257 {
		t.Fatalf("want has %d lines", len(want))
	}
	for i, w := range want {
		if got := readLine(t, r, c); got != w+"\r\n" {
			t.Fatalf("line %d = %q, want %q", i, got, w)
		}
	}
}

// SetImage replaces the stored image; MCm answers from it as after a
// write, and later changes to the caller's slice do not reach it.
func TestSetImage(t *testing.T) {
	a, b := testImage(0x5A), testImage(0x33)
	seen := 0
	s := start(t, Config{
		Responses: map[string][]string{"MCm": mcmLines(a)},
		MCmImage: func(img []byte) []byte {
			seen++
			return img
		},
	})
	in := append([]byte(nil), b...)
	s.SetImage(in)
	in[0] ^= 0xFF
	if !bytes.Equal(s.Image(), b) {
		t.Fatal("Image() is not the image set")
	}
	c, r := dial(t, s)
	readLine(t, r, c)
	if _, err := c.Write([]byte("MCm\r\n")); err != nil {
		t.Fatal(err)
	}
	for i, w := range mcmLines(b) {
		if got := readLine(t, r, c); got != w+"\r\n" {
			t.Fatalf("line %d = %q, want %q", i, got, w)
		}
	}
	if seen != 1 {
		t.Errorf("MCmImage ran %d times, want 1", seen)
	}
}
