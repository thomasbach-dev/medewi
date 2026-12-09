package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/leva"
	"github.com/thomasbach-dev/medewi/store"
)

// ReadRefusedError says a machine read was refused: no layout for the
// firmware, or the image does not decode (a reserved byte of a slot holds
// another value, a flag reads neither 0 nor 1). Its text is the reason.
type ReadRefusedError struct{ Err error }

func (e *ReadRefusedError) Error() string { return e.Err.Error() }
func (e *ReadRefusedError) Unwrap() error { return e.Err }

// recordRead decodes img, an MCm image of firmware, and stores what it
// holds as a machine read of origin. A *ReadRefusedError's text and time
// are kept as the last refusal; any other error is logged and leaves the
// refusal as it was; a stored read clears it. changed is false when the
// read equals the newest one.
func (d *Daemon) recordRead(img []byte, firmware, origin string) (store.MachineRead, bool, error) {
	now := d.tn.now()
	r, changed, err := d.storeRead(img, firmware, origin, now)
	if err != nil {
		var rr *ReadRefusedError
		if errors.As(err, &rr) {
			d.update(func(s *Status) { s.ReadRefusal = &ReadRefusal{At: now, Message: err.Error()} })
		} else {
			slog.Warn("machine read not stored", "origin", origin, "err", err)
		}
		return store.MachineRead{}, false, err
	}
	d.update(func(s *Status) {
		s.ReadRefusal = nil
		d.setReadLabels(r)
		d.markStale(s)
	})
	return r, changed, nil
}

// fieldSelectedProfile is the report field with the label of the
// profile the machine has selected.
const fieldSelectedProfile = "Selected profile"

// selectedLabel returns the selected profile label of a report, decoded
// as a read's label is (backup.Label); "" if the spec lacks the field,
// it is masked or it is empty.
func selectedLabel(rec leva.Record) string {
	f, ok := rec.Field(fieldSelectedProfile)
	if !ok {
		return ""
	}
	l := backup.Label([]byte(f.Raw))
	if strings.Trim(l, "?") == "" {
		return ""
	}
	return l
}

// setReadLabels keeps the slot labels of r and their profile ids. The
// caller holds d.mu.
func (d *Daemon) setReadLabels(r store.MachineRead) {
	d.readLabels, d.readProfiles = d.readLabels[:0:0], d.readProfiles[:0:0]
	for _, sl := range r.Slots {
		d.readLabels = append(d.readLabels, strings.TrimSpace(sl.Label))
		d.readProfiles = append(d.readProfiles, sl.ProfileID)
	}
	d.haveRead = true
}

// reported is what a report with the selected label sel and the setpoint
// sp says: the profile is that of the one slot of the last read that
// carries sel, and nil when there is no read, sel is empty, or no slot or
// more than one carries it (a stale read carries it in none).
func (d *Daemon) reported(sel string, sp *float64) store.Reported {
	rep := store.Reported{Label: sel, SetpointC: clonef(sp)}
	if sel == "" {
		return rep
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	n := 0
	for i, l := range d.readLabels {
		if l == sel {
			n++
			rep.ProfileID = d.readProfiles[i]
		}
	}
	if n != 1 {
		rep.ProfileID = nil
	}
	return rep
}

// SelectedReported is what the report stream says now: the selected
// profile's label with its profile from the last read, and the setpoint.
// It is what a shot starting now would record as reported.
func (d *Daemon) SelectedReported() store.Reported {
	d.mu.RLock()
	sel, sp := d.selected, clonef(d.st.Setpoint)
	d.mu.RUnlock()
	return d.reported(sel, sp)
}

// markStale sets or clears the stale mark of s: stale when a read
// exists, the stream names a label and no slot of the read has it. The
// caller holds d.mu.
func (d *Daemon) markStale(s *Status) {
	s.MachineReadStale, s.StaleLabel = false, ""
	if d.haveRead && d.selected != "" && !slices.Contains(d.readLabels, d.selected) {
		s.MachineReadStale, s.StaleLabel = true, d.selected
	}
}

// loadReadLabels loads the labels of the last stored read at start.
func (d *Daemon) loadReadLabels() {
	r, err := d.Store().LastMachineRead()
	if errors.Is(err, store.ErrNotFound) {
		return
	}
	if err != nil {
		slog.Error("loading the last machine read; no stale mark until the next read", "err", err)
		return
	}
	d.update(func(s *Status) {
		d.setReadLabels(r)
		d.markStale(s)
	})
}

func (d *Daemon) storeRead(img []byte, firmware, origin string, now time.Time) (store.MachineRead, bool, error) {
	l, ok := d.tn.layoutFor(firmware)
	if !ok {
		return store.MachineRead{}, false, &ReadRefusedError{fmt.Errorf("no layout for firmware %s", firmware)}
	}
	m, err := l.Machine(img)
	if err != nil {
		return store.MachineRead{}, false, &ReadRefusedError{err}
	}
	r, changed, _, err := d.Store().AddMachineRead(m, firmware, origin, now)
	if err != nil {
		return store.MachineRead{}, false, fmt.Errorf("daemon: store the machine read: %w", err)
	}
	return r, changed, nil
}

// MachineRead takes the MCm dump and stores what it holds (origin
// "request"). It refuses as DumpMCm does; an image that does not decode
// gives a *ReadRefusedError.
func (d *Daemon) MachineRead(ctx context.Context) (store.MachineRead, bool, error) {
	dp, err := d.DumpMCm(ctx)
	if err != nil {
		return store.MachineRead{}, false, err
	}
	return d.recordRead(backup.ParseMCm(dp.Lines).Image, dp.Firmware, "request")
}

// readAfterBackup stores a read of the MCm backup dp. A refusal is only
// logged: the backup is answered whatever the read does.
func (d *Daemon) readAfterBackup(dp Dump) {
	if _, _, err := d.recordRead(backup.ParseMCm(dp.Lines).Image, dp.Firmware, "backup"); err != nil {
		slog.Warn("machine read of the MCm backup", "err", err)
	}
}

// readAfterApply stores a read of img, the apply's verified read-back,
// and adds the step that says what became of it. The apply's result does
// not depend on it.
func (d *Daemon) readAfterApply(a *applyRun, img []byte) {
	r, changed, err := d.recordRead(img, a.e.Firmware, "apply")
	switch {
	case err != nil:
		d.applyStep(a, "machine read: refused: "+err.Error())
	case changed:
		d.applyStep(a, fmt.Sprintf("machine read: stored as #%d", r.ID))
	default:
		d.applyStep(a, fmt.Sprintf("machine read: unchanged (#%d)", r.ID))
	}
}
