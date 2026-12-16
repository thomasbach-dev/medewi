package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/thomasbach-dev/medewi/brew"
	"github.com/thomasbach-dev/medewi/store"
)

// chartData is the element that asks for a chart. Behind is the shot
// drawn behind; nil for none.
type chartData struct {
	BrewID int64
	Open   bool
	Points bool // false: nothing stored, the card says so
	Behind *behindShot
}

// behindShot is the shot drawn behind the chart.
type behindShot struct {
	ID        int64
	At        time.Time // in the daemon's zone
	DurationS float64
}

// chart is the chart element of brew b's card; with is the ?with= value
// (see behind).
func (v *shotView) chart(b store.Brew, with string) (chartData, error) {
	has, err := v.a.d.Store().HasPoints(v.ctx, b.ID)
	if err != nil {
		return chartData{}, err
	}
	c := chartData{BrewID: b.ID, Open: b.EndedAt == nil, Points: has}
	if has {
		if c.Behind, err = v.a.behind(v.ctx, b, with); err != nil {
			return chartData{}, err
		}
	}
	return c, nil
}

// behind is the shot drawn behind brew b's chart; nil when b is not
// linked or has no earlier shot of its coffee. with is the ?with= value:
// a closed brew, not b, not a flush, linked to a recipe of b's coffee,
// is drawn instead of the previous shot. Any other value is ignored.
func (a *api) behind(ctx context.Context, b store.Brew, with string) (*behindShot, error) {
	if b.CoffeeID == nil {
		return nil, nil
	}
	st := a.d.Store()
	var shot *store.Brew
	if id, ok := formID(with); ok && id != b.ID {
		w, err := st.Brew(ctx, id)
		switch {
		case errors.Is(err, store.ErrNotFound):
		case err != nil:
			return nil, err
		case w.EndedAt != nil && w.Kind != string(brew.Flush) && w.CoffeeID != nil && *w.CoffeeID == *b.CoffeeID:
			shot = &w
		}
	}
	if shot == nil {
		var err error
		if shot, err = st.PreviousShot(ctx, *b.CoffeeID, b.StartedAt); err != nil {
			return nil, err
		}
	}
	return a.behindOf(shot), nil
}

// behindOf is shot as the shot drawn behind a chart; nil for nil.
func (a *api) behindOf(shot *store.Brew) *behindShot {
	if shot == nil {
		return nil
	}
	return &behindShot{ID: shot.ID, At: shot.StartedAt.In(a.d.tn.now().Location()), DurationS: shot.DurationS}
}

func (a *api) panelChartRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /panel/shots/{id}/points", a.panelPoints)
}

// pointColumns are the points of a brew by columns, as the chart reads
// them. Every column has one entry per point; a missing value is null.
type pointColumns struct {
	Open       bool       `json:"open"` // the brew has not ended
	TMs        []int64    `json:"t_ms"`
	Temp       []*float64 `json:"temp"`
	Setpoint   []*float64 `json:"setpoint"`
	Pressure   []*float64 `json:"pressure"`
	Flow       []*float64 `json:"flow"`
	Heat       []*float64 `json:"heat"`
	PressureSP []*float64 `json:"pressure_setpoint"`
	Volume     []*float64 `json:"volume"`
	Ticks      []*int64   `json:"ticks"`
}

// panelPoints answers the points of a shot without the first N (query
// from, default 0) as JSON by columns.
func (a *api) panelPoints(w http.ResponseWriter, r *http.Request) {
	id, ok := shotID(w, r)
	if !ok {
		return
	}
	from := 0
	if s := r.URL.Query().Get("from"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 {
			http.Error(w, "want from as a number of points, 0 or more", http.StatusBadRequest)
			return
		}
		from = n
	}
	st := a.d.Store()
	b, err := st.Brew(r.Context(), id)
	if err != nil {
		panelFail(w, err)
		return
	}
	pts, err := st.PointsFrom(r.Context(), id, from)
	if err != nil {
		panelFail(w, err)
		return
	}
	c := pointColumns{
		Open: b.EndedAt == nil,
		TMs:  []int64{}, Temp: []*float64{}, Setpoint: []*float64{}, Pressure: []*float64{},
		Flow: []*float64{}, Heat: []*float64{}, PressureSP: []*float64{}, Volume: []*float64{},
		Ticks: []*int64{},
	}
	for _, p := range pts {
		c.TMs = append(c.TMs, p.TMs)
		c.Temp = append(c.Temp, p.Temp)
		c.Setpoint = append(c.Setpoint, p.Setpoint)
		c.Pressure = append(c.Pressure, p.Pressure)
		c.Flow = append(c.Flow, p.Flow)
		c.Heat = append(c.Heat, p.Heat)
		c.PressureSP = append(c.PressureSP, p.PressureSP)
		c.Volume = append(c.Volume, p.Volume)
		c.Ticks = append(c.Ticks, p.Ticks)
	}
	body, err := json.Marshal(c)
	if err != nil {
		panelFail(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(append(body, '\n'))
}
