package daemon

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/thomasbach-dev/medewi/backup"
	"github.com/thomasbach-dev/medewi/leva"
)

// Settings reads the machine's settings as a plan does, with its
// refusals and its MCu and MCm dumps, and returns those an apply can set
// whose path starts with prefix, in the form apply takes
// (backup.Layout.ApplyForm), with the notes of entries it left out. It
// sends nothing but the dumps and keeps nothing: no plan, no backup, no
// machine read. A damaged backup is ErrIncompleteDump.
func (d *Daemon) Settings(ctx context.Context, prefix string) (vals []backup.FormValue, notes []string, err error) {
	var rerr error
	err = d.do(ctx, func(ctx context.Context, conn *leva.Conn) {
		_, l, _, _, b, err := d.planBackup(ctx, conn)
		if err != nil {
			rerr = err
			return
		}
		vals, notes = l.ApplyForm(b.MCu, b.MCm.Image, prefix)
	})
	if err == nil {
		err = rerr
	}
	if errors.Is(err, ErrApplyInvalid) {
		// takeBackup words a damaged backup for a plan.
		why := strings.TrimPrefix(err.Error(), ErrApplyInvalid.Error()+": ")
		return nil, nil, fmt.Errorf("%w: %s", ErrIncompleteDump, why)
	}
	if err != nil {
		return nil, nil, err
	}
	return vals, notes, nil
}
