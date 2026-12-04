package backup

import (
	"path/filepath"
	"testing"

	"github.com/thomasbach-dev/medewi/backup/backuptest"
)

func TestResolveFileArgsPairByStem(t *testing.T) {
	dir := t.TempDir()
	u := filepath.Join(dir, "2026-11-16T120000Z_3.2_x.mcu.txt")
	m := filepath.Join(dir, "2026-11-16T120000Z_3.2_x.mcm.hex")
	write(t, u, backuptest.ValidMCu())
	write(t, m, backuptest.ValidMCm())
	bks, notes, err := Resolve([]string{m, u})
	if err != nil || len(bks) != 1 || len(notes) != 0 {
		t.Fatalf("got %d backups, notes %v, err %v", len(bks), notes, err)
	}
	if bks[0].MCuPath != u || bks[0].MCmPath != m {
		t.Errorf("not paired: %+v", bks[0])
	}
}

func TestResolveFileArgsPairByTime(t *testing.T) {
	dir := t.TempDir()
	u := filepath.Join(dir, "2026-11-16T120000Z_3.2_a.mcu.txt")
	m := filepath.Join(dir, "2026-11-16T120200Z_3.2_b.mcm.hex")
	write(t, u, backuptest.ValidMCu())
	write(t, m, backuptest.ValidMCm())
	bks, notes, err := Resolve([]string{u, m})
	if err != nil || len(bks) != 1 || len(notes) != 0 {
		t.Fatalf("got %d backups, notes %v, err %v", len(bks), notes, err)
	}
	if bks[0].MCuPath != u || bks[0].MCmPath != m {
		t.Errorf("not paired: %+v", bks[0])
	}
}

func TestResolveFileArgsLoneAndAcrossDirs(t *testing.T) {
	d1, d2 := t.TempDir(), t.TempDir()
	lone := filepath.Join(d1, "2026-11-16T120000Z_3.2.mcu.txt")
	write(t, lone, backuptest.ValidMCu())
	bks, notes, err := Resolve([]string{lone})
	if err != nil || len(bks) != 1 || len(notes) != 1 {
		t.Fatalf("got %d backups, notes %v, err %v", len(bks), notes, err)
	}

	m := filepath.Join(d2, "2026-11-16T120000Z_3.2.mcm.hex")
	write(t, m, backuptest.ValidMCm())
	bks, notes, err = Resolve([]string{lone, m})
	if err != nil || len(bks) != 2 || len(notes) != 2 {
		t.Fatalf("different dirs: got %d backups, notes %v, err %v", len(bks), notes, err)
	}
}

func TestResolveFileArgsOrder(t *testing.T) {
	dir := t.TempDir()
	other := filepath.Join(dir, "2026-11-16T090000Z_3.2.mcu.txt")
	u := filepath.Join(dir, "2026-11-16T120000Z_3.2.mcu.txt")
	m := filepath.Join(dir, "2026-11-16T120000Z_3.2.mcm.hex")
	for _, p := range []string{other, u} {
		write(t, p, backuptest.ValidMCu())
	}
	write(t, m, backuptest.ValidMCm())
	bks, _, err := Resolve([]string{m, other, u})
	if err != nil || len(bks) != 2 {
		t.Fatalf("got %d backups, err %v", len(bks), err)
	}
	if bks[0].MCmPath != m || bks[1].MCuPath != other {
		t.Errorf("order: %+v, %+v", bks[0], bks[1])
	}
}

func TestPairSibling(t *testing.T) {
	dir := t.TempDir()
	writePair(t, dir, "2026-11-16T120000Z_3.2_x")
	u := filepath.Join(dir, "2026-11-16T120000Z_3.2_x.mcu.txt")
	m := filepath.Join(dir, "2026-11-16T120000Z_3.2_x.mcm.hex")
	for _, lone := range []Backup{{Src: m, MCmPath: m}, {Src: u, MCuPath: u}} {
		pb, sib, ok, err := PairSibling(lone)
		if err != nil || !ok || pb.MCuPath != u || pb.MCmPath != m || pb.Src != u || pb.Firmware != "3.2" {
			t.Errorf("%s: got %+v, sibling %q, ok %v, err %v", lone.Src, pb, sib, ok, err)
		}
	}

	alone := filepath.Join(dir, "2026-11-16T130000Z_3.2.mcm.hex")
	write(t, alone, backuptest.ValidMCm())
	if _, sib, ok, err := PairSibling(Backup{Src: alone, MCmPath: alone}); ok || sib != "" || err != nil {
		t.Errorf("no sibling: sibling %q, ok %v, err %v", sib, ok, err)
	}

	// Not backup names: the sibling is there, but the two do not pair.
	odd := filepath.Join(dir, "image.mcm.hex")
	write(t, odd, backuptest.ValidMCm())
	write(t, filepath.Join(dir, "image.mcu.txt"), backuptest.ValidMCu())
	if _, sib, ok, err := PairSibling(Backup{Src: odd, MCmPath: odd}); ok || sib != filepath.Join(dir, "image.mcu.txt") || err != nil {
		t.Errorf("odd names: sibling %q, ok %v, err %v", sib, ok, err)
	}
}

func TestAddSiblings(t *testing.T) {
	dir := t.TempDir()
	writePair(t, dir, "2026-11-16T120000Z_3.2_x")
	u := filepath.Join(dir, "2026-11-16T120000Z_3.2_x.mcu.txt")
	m := filepath.Join(dir, "2026-11-16T120000Z_3.2_x.mcm.hex")
	other := t.TempDir()
	lone := filepath.Join(other, "2026-11-16T130000Z_3.2.mcu.txt")
	write(t, lone, backuptest.ValidMCu())
	bks, notes, err := Resolve([]string{m, lone})
	if err != nil || len(bks) != 2 || len(notes) != 2 {
		t.Fatalf("resolve: %d backups, notes %v, err %v", len(bks), notes, err)
	}
	bks, notes, err = AddSiblings(bks, notes)
	if err != nil || len(bks) != 2 {
		t.Fatalf("got %d backups, err %v", len(bks), err)
	}
	if bks[0].MCuPath != u || bks[0].MCmPath != m || bks[1].MCuPath != lone || bks[1].MCmPath != "" {
		t.Errorf("backups %+v", bks)
	}
	if len(notes) != 1 || notes[0] != "unpaired mcu file "+lone {
		t.Errorf("notes %q", notes)
	}

	// A sibling another backup already holds stays there.
	bks, notes, err = Resolve([]string{dir, m})
	if err != nil {
		t.Fatal(err)
	}
	n := len(bks)
	bks, _, err = AddSiblings(bks, notes)
	if err != nil || len(bks) != n || bks[n-1].MCuPath != "" {
		t.Errorf("held sibling: %+v, err %v", bks, err)
	}
}
