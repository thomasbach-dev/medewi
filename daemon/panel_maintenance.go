package daemon

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/thomasbach-dev/medewi/maintenance"
)

func (a *api) panelMaintenanceRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /panel/maintenance", a.panelMaintenance)
}

// panelMaintenance is the maintenance part alone. It asks for itself once
// a minute, not every 2 s: entries come from medewictl, and the day only
// turns at midnight.
func (a *api) panelMaintenance(w http.ResponseWriter, r *http.Request) {
	m, err := a.maintenancePart(r.Context())
	if err != nil {
		panelFail(w, err)
		return
	}
	a.render(w, "maintenance", m)
}

// maintenanceRow is one kind of maintenance on the barista's view: when
// it was last done, as a day and how long ago; Day "" for never.
type maintenanceRow struct {
	Label, Day, Ago string
}

// maintenanceData is the barista's maintenance part (#42): the last time
// each kind was done, from the hand-kept log (medewictl maintenance). It
// is read only; entries are made with medewictl. It refreshes itself once
// a minute (panelMaintenance).
type maintenanceData struct {
	Rows []maintenanceRow
}

func (a *api) maintenancePart(ctx context.Context) (maintenanceData, error) {
	last, err := a.d.Store().MaintenanceLast(ctx)
	if err != nil {
		return maintenanceData{}, err
	}
	now := a.d.tn.now()
	var m maintenanceData
	for _, k := range maintenance.Kinds() {
		row := maintenanceRow{Label: k.Label()}
		if e, ok := last[k]; ok {
			done := e.DoneAt.In(now.Location())
			row.Day = done.Format(time.DateOnly)
			row.Ago = daysAgo(done, now)
		}
		m.Rows = append(m.Rows, row)
	}
	return m, nil
}

// daysAgo is how many calendar days lie between then and now, in now's
// location: "today", "yesterday", "N days ago"; "later" for a day after
// today (an entry made ahead).
func daysAgo(then, now time.Time) string {
	day := func(t time.Time) time.Time {
		y, m, d := t.Date()
		return time.Date(y, m, d, 12, 0, 0, 0, time.UTC) // noon: no DST edge
	}
	n := int(day(now).Sub(day(then.In(now.Location()))).Hours() / 24)
	switch {
	case n < 0:
		return "later"
	case n == 0:
		return "today"
	case n == 1:
		return "yesterday"
	default:
		return fmt.Sprintf("%d days ago", n)
	}
}
