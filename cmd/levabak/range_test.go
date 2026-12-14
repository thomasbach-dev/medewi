package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thomasbach-dev/medewi/backup"
)

func TestLayoutRange(t *testing.T) {
	code, out, _ := run0(t, "layout", "--format", "jsonl")
	if code != 0 {
		t.Fatal(code)
	}
	if got := keys(t, out); got != "firmware offset type scale name confidence evidence range range_source" {
		t.Errorf("keys %q", got)
	}
	byOffset := map[string]map[string]any{}
	for _, r := range jsonRows(t, out) {
		byOffset[r["offset"].(string)] = r
	}
	for off, want := range map[string]string{
		"0x04FD": "0.2–1.0 g",
		"0x04F6": "0 (-), 0.1–1.0 bar",
		"0x04F9": "1–4",
		"0x055F": "0 STOP, 1 SUSTAIN, 2 FULL POWER", // slot 1's End
	} {
		r := byOffset[off]
		if r["range"] != want || r["range_source"] != "menu, 2026-12-07" {
			t.Errorf("%s: range %v, source %v; want %q", off, r["range"], r["range_source"], want)
		}
	}
	if r := byOffset["0x08AA"]; r["range"] != nil || r["range_source"] != nil {
		t.Errorf("Eco/Eco has a range: %v", r)
	}

	_, out, _ = run0(t, "layout")
	if !strings.Contains(out, "0.2–1.0 g") || !strings.Contains(out, "range_source") {
		t.Errorf("text has no range:\n%s", out)
	}
}

// TestWriteRange: write and write --check refuse a value outside the
// range; --allow-out-of-range lets it through and marks it.
func TestWriteRange(t *testing.T) {
	d := t.TempDir()
	src, img := image32(t, d, "2026-11-10T094200Z_3.2.mcm.hex")
	out := filepath.Join(d, "o.mcm.hex")
	const msg = "Profiles/Limit: 1.5 g is outside 0.2–1.0 g (menu, 2026-12-07)"
	for _, mode := range [][]string{{"--out", out}, {"--check"}} {
		args := append(append([]string{"write"}, mode...), "--set", "Profiles/Limit=1.5", src)
		code, stdout, errs := run0(t, args...)
		if code != 1 || stdout != "" || !strings.Contains(errs, msg) || !strings.Contains(errs, "--allow-out-of-range") {
			t.Errorf("%v: code %d out %q err %q", mode, code, stdout, errs)
		}
		if _, err := os.Stat(out); err == nil {
			t.Errorf("%v: a file was written", mode)
		}
		// In range: through, also at the bounds.
		for _, v := range []string{"0.2", "1.0"} {
			args := append(append([]string{"write"}, mode...), "--set", "Profiles/Limit="+v, src)
			if code, _, errs := run0(t, args...); code != 0 {
				t.Errorf("%v %s: code %d err %q", mode, v, code, errs)
			}
			_ = os.Remove(out)
		}
	}

	// The override: written, the row marked, a warning on stderr.
	for _, mode := range [][]string{{"--out", out}, {"--check"}} {
		args := append(append([]string{"write", "--format", "jsonl", "--allow-out-of-range"}, mode...),
			"--set", "Profiles/Limit=1.5", "--set", "Eco/Eco=46", src)
		code, stdout, errs := run0(t, args...)
		if code != 0 {
			t.Fatalf("%v: code %d err %q", mode, code, errs)
		}
		if !strings.Contains(errs, "warning: "+msg) {
			t.Errorf("%v: err %q", mode, errs)
		}
		for _, r := range jsonRows(t, stdout) {
			note, _ := r["note"].(string)
			marked := strings.Contains(note, "OUT OF RANGE")
			if marked != (r["key"] == "0x04FD") {
				t.Errorf("%v: row %v", mode, r)
			}
		}
	}
	got := readImage(t, out)
	img[0x04FD], img[0x08AA] = 15, 46
	img[0x0087] ^= 15 ^ 45 ^ 46
	if string(got) != string(img) {
		t.Error("the image differs from the source in more than the two entries and the checksum")
	}

	// The override covers the range only.
	code, _, errs := run0(t, "write", "--check", "--allow-out-of-range", "--set", "Profiles/Limit=x", src)
	if code != 1 || !strings.Contains(errs, "not a number") {
		t.Errorf("bad value: code %d err %q", code, errs)
	}
	code, _, errs = run0(t, "write", "--check", "--allow-out-of-range", "--set", "Warm-Up/2/Duration=1s", src)
	if code != 1 || !strings.Contains(errs, "Warm-Up flush 2 is active") {
		t.Errorf("order: code %d err %q", code, errs)
	}
}

// TestWriteRangeUntouched: a value already outside its range in the
// source is no refusal when it is not set.
func TestWriteRangeUntouched(t *testing.T) {
	d := t.TempDir()
	img := make([]byte, 4096)
	img[0x04FD] = 30 // 3.0 g
	src := filepath.Join(d, "2026-11-10T094200Z_3.2.mcm.hex")
	if err := os.WriteFile(src, backup.EncodeMCm(img, false), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := run0(t, "write", "--check", "--set", "Eco/Eco=46", src); code != 0 {
		t.Errorf("code %d err %q", code, errs)
	}
}

// TestWriteRangeAlreadySet: setting the value the source already holds
// is no refusal, also outside the range.
func TestWriteRangeAlreadySet(t *testing.T) {
	d := t.TempDir()
	img := make([]byte, 4096)
	img[0x04FD] = 30 // 3.0 g
	src := filepath.Join(d, "2026-11-10T094200Z_3.2.mcm.hex")
	if err := os.WriteFile(src, backup.EncodeMCm(img, false), 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, errs := run0(t, "write", "--check", "--set", "Profiles/Limit=3.0", src)
	if code != 0 || stdout != "" || strings.Contains(errs, "OUT OF RANGE") || strings.Contains(errs, "outside") ||
		!strings.Contains(errs, "already in the image") {
		t.Errorf("same value: code %d out %q err %q", code, stdout, errs)
	}
	if code, _, errs := run0(t, "write", "--check", "--set", "Profiles/Limit=2.0", src); code != 1 || !strings.Contains(errs, "is outside") {
		t.Errorf("another value: code %d err %q", code, errs)
	}
}
