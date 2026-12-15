package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/rand/v2"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/backup/backuptest"
)

// editImages32 runs edit over every settable path of the 3.2 layout with
// each value of values, on synthetic images (Image32 and random fills of
// the checksum region), and hashes what decides the apply: whether the
// set is taken, the edited image and AlreadySet. Each set is planned on
// its own, out of range allowed.
func editImages32(t *testing.T, values []string) string {
	t.Helper()
	l, _ := backup.LayoutFor("3.2")
	h := sha256.New()
	u := backup.ParseMCu(nil)
	for seed := range uint64(2) {
		img := backuptest.Image32()
		if seed > 0 {
			r := rand.New(rand.NewPCG(seed, 170))
			for i := l.Checksum.From; i < l.Checksum.To; i++ {
				img[i] = byte(r.IntN(256))
			}
		}
		var paths []string
		for _, e := range l.At(img) {
			if e.MCuPath != "" && e.Confidence != "guess" && !slices.Contains(paths, e.MCuPath) {
				paths = append(paths, e.MCuPath)
			}
		}
		// One line per path, made in parallel, hashed in order.
		lines := make([]string, len(paths))
		var wg sync.WaitGroup
		next := make(chan int)
		for range runtime.GOMAXPROCS(0) {
			wg.Go(func() {
				for i := range next {
					lines[i] = editLine(l, u, img, paths[i], values)
				}
			})
		}
		for i := range paths {
			next <- i
		}
		close(next)
		wg.Wait()
		for _, line := range lines {
			_, _ = fmt.Fprintf(h, "%d|%s", seed, line)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// editLine is editImages32's record of one path: per value whether the
// set is taken, and then the bytes it changes and AlreadySet.
func editLine(l backup.Layout, u *backup.MCu, img []byte, path string, values []string) string {
	var b strings.Builder
	for _, v := range values {
		out, changes, err := edit(l, u, img, []ApplySet{{Path: path, Value: v}}, true)
		fmt.Fprintf(&b, "%s|%s|%v|", path, v, err == nil)
		if err == nil {
			// The image is the input with these bytes changed.
			for i := range out {
				if out[i] != img[i] {
					fmt.Fprintf(&b, "%x=%x,", i, out[i])
				}
			}
			fmt.Fprintf(&b, "%d|%v\n", len(out), changes[0].AlreadySet)
		}
	}
	return b.String()
}

// numberForms32 are values in the forms apply took before the menu's
// forms: numbers with and without units, times, targets, angles.
var numberForms32 = []string{
	"0", "1", "2", "3", "5", "9", "16", "45", "88", "180", "181", "255", "256", "1000",
	"0.0", "0.1", "0.5", "1.0", "1.5", "2.5", "3.3", "12.5", "92.2", "93.3", "110.0", "6553.5",
	"93.3°", "0.7b", "4.4s", "2.5s", "90s", "00m:02s", "3:30", "03m:30s", "99m:59s",
	"PID", "40%", "110.0°", "0°", "88°",
}

// TestEditImagesPinned pins the images (and AlreadySet) that the number
// forms give on the 3.2 layout. The hash was taken before the menu's
// forms reached the settings file and the plan: those changes add
// forms and display fields, and leave every byte an apply writes as it
// was.
func TestEditImagesPinned(t *testing.T) {
	t.Parallel()
	const want = "875b4efa31ca7b6a9f056e0affb43442f95425b20647bcdd555d17db9020c8d7"
	if got := editImages32(t, numberForms32); got != want {
		t.Errorf("hash %s, want %s", got, want)
	}
}
