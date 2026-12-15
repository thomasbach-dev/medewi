package backup

import (
	"testing"

	"github.com/thomasbach-dev/medewi/backup/backuptest"
)

func TestOutOfRange(t *testing.T) {
	l, _ := LayoutFor("3.2")
	img := backuptest.Image32()
	img[limit32] = 5         // 0.5 g: inside
	img[floodPressure32] = 0 // the range's "off": inside
	img[limit32] = 15        // 1.5 g: outside 0.2-1.0
	got := l.OutOfRange(img)
	if len(got) != 1 || got[0].Path != "Profiles/Limit" || got[0].Value != 1.5 {
		t.Fatalf("got %v", got)
	}
	if want := "Profiles/Limit: 1.5 g is outside 0.2–1.0 g (menu, 2026-12-07)"; got[0].Error() != want {
		t.Errorf("got %q, want %q", got[0].Error(), want)
	}
	img[limit32] = 5 // 0.5 g
	if got := l.OutOfRange(img); len(got) != 0 {
		t.Errorf("in range: %v", got)
	}
	img[inUse32] = 7 // not a slot: 1-4
	if got := l.OutOfRange(img); len(got) != 1 || got[0].Path != "Profiles/Use" {
		t.Errorf("use 7: %v", got)
	}
}
