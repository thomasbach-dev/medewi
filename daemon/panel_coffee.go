package daemon

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/thomasbach-dev/medewi/store"
)

// coffeePageSize is how many shots a page of a coffee's shots holds.
const coffeePageSize = 50

func (a *api) panelCoffeeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /panel/coffees/{id}/shots", a.panelCoffeeShots)
}

// coffeeShot is one shot in the list of a coffee's shots. Change is the
// line above it, "" for none.
type coffeeShot struct {
	ID          int64
	Href        string // "" for the shot that is being picked for
	Day         string // "Today 07:51", else "Mon 2 Jan 15:04"
	Drink       string
	Seq         int
	Interrupted bool
	Stats       string
	Deviation   string
	Note        string
	Change      string
}

// coffeePage is the page of one coffee's shots. Pick is the shot the page
// picks another for, 0 when it is only a list.
type coffeePage struct {
	Top    topData
	Coffee store.Coffee
	Total  int
	Pick   int64
	Back   string
	Shots  []coffeeShot
	More   string // the link to the next page; "" for none
}

// Heading is the page's heading.
func (p coffeePage) Heading() string {
	if p.Pick != 0 {
		return "Pick the shot to draw behind"
	}
	n := "shots"
	if p.Total == 1 {
		n = "shot"
	}
	return fmt.Sprintf("%s · %d %s", p.Coffee.Name, p.Total, n)
}

// dayText is when a shot ran: only the time today, else the weekday, date
// and time. t and now are in the daemon's zone.
func dayText(t, now time.Time) string {
	ty, tm, td := t.Date()
	if ny, nm, nd := now.Date(); ty == ny && tm == nm && td == nd {
		return "Today " + t.Format("15:04")
	}
	return t.Format("Mon 2 Jan 15:04")
}

func (a *api) panelCoffeeShots(w http.ResponseWriter, r *http.Request) {
	id, ok := formID(r.PathValue("id"))
	if !ok {
		http.Error(w, "want a coffee's id", http.StatusBadRequest)
		return
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	offset = max(offset, 0)
	pick, _ := formID(r.URL.Query().Get("pick"))
	ctx, st, now := r.Context(), a.d.Store(), a.d.tn.now()
	coffee, err := st.Coffee(ctx, id)
	if err != nil {
		panelFail(w, err)
		return
	}
	shots, total, err := st.CoffeeShots(ctx, id, offset, coffeePageSize)
	if err != nil {
		panelFail(w, err)
		return
	}
	p := coffeePage{Top: a.top(panelView(r), a.d.Status()), Coffee: coffee, Total: total, Pick: pick, Back: "/"}
	if pick != 0 {
		p.Back = fmt.Sprintf("/panel/shots/%d", pick)
	}
	if offset+coffeePageSize < total {
		p.More = fmt.Sprintf("/panel/coffees/%d/shots?offset=%d", id, offset+coffeePageSize)
		if pick != 0 {
			p.More += fmt.Sprintf("&pick=%d", pick)
		}
	}
	v := newBrewView(ctx, st)
	recipes := map[int64]bool{}
	for _, b := range shots {
		recipes[*b.RecipeID] = true
	}
	loc := now.Location()
	for i, b := range shots {
		j, err := v.brew(b)
		if err != nil {
			panelFail(w, err)
			return
		}
		line := coffeeShot{
			ID: b.ID, Day: dayText(b.StartedAt.In(loc), now), Drink: b.DrinkName, Seq: b.VersionSeq,
			Interrupted: b.Kind != "shot", Deviation: ranWith(j), Note: b.Notes,
		}
		if b.ID != pick {
			line.Href = fmt.Sprintf("/panel/shots/%d", b.ID)
			if pick != 0 {
				line.Href = fmt.Sprintf("/panel/shots/%d?with=%d", pick, b.ID)
			}
		}
		ver, err := v.version(*b.RecipeID, *b.VersionID)
		if err != nil {
			panelFail(w, err)
			return
		}
		line.Stats = shotStats(b, ver)
		older, err := olderOf(ctx, st, shots[i+1:], b)
		if err != nil {
			panelFail(w, err)
			return
		}
		if older != nil && *older.VersionID != *b.VersionID {
			prev, err := v.version(*older.RecipeID, *older.VersionID)
			if err != nil {
				panelFail(w, err)
				return
			}
			if ch := versionChanges(prev, ver); len(ch) > 0 {
				line.Change = changeLine(b, len(recipes) > 1, ch)
			}
		}
		p.Shots = append(p.Shots, line)
	}
	a.render(w, "coffeepage", p)
}

// olderOf is the next older shot of b's recipe: the first in rest (the
// page's shots after b), else the store's beyond the page; nil for none.
func olderOf(ctx context.Context, st *store.Store, rest []store.Brew, b store.Brew) (*store.Brew, error) {
	for i := range rest {
		if *rest[i].RecipeID == *b.RecipeID {
			return &rest[i], nil
		}
	}
	return st.OlderRecipeShot(ctx, *b.RecipeID, b)
}

// shotStats is the grind setting, the grams, the time and the peak of a
// shot. Grams in are the shot's, else the batch's; grams out only when
// entered.
func shotStats(b store.Brew, ver store.RecipeVersion) string {
	s := "grinder " + ver.Grind
	in := b.GramsInG
	if in == nil {
		in = b.BatchGramsInG
	}
	if in != nil {
		s += fmt.Sprintf(" · %.1f g in", *in)
		if b.GramsOutG != nil {
			s += fmt.Sprintf(" → %s g out", trimNum(*b.GramsOutG))
		}
	} else if b.GramsOutG != nil {
		s += fmt.Sprintf(" · %s g out", trimNum(*b.GramsOutG))
	}
	return s + fmt.Sprintf(" · %.1f s · peak %.1f bar", b.DurationS, b.PeakBar)
}

// changeLine says what version b ran with changed; the drink is named
// when the page holds shots of more than one recipe.
func changeLine(b store.Brew, named bool, changes []string) string {
	s := fmt.Sprintf("version %d: ", b.VersionSeq)
	if named {
		s = b.DrinkName + ", " + s
	}
	for i, c := range changes {
		if i > 0 {
			s += ", "
		}
		s += c
	}
	return s
}

// olderDay is the lines of one day of the older shots.
type olderDay struct {
	Heading string // "Mon 2 Jan"
	Lines   []shotLine
}

// olderPage is the plain list of older brews, grouped by day. More is the
// link to the next page, "" for none.
type olderPage struct {
	Top  topData
	Days []olderDay
	More string
}

func (a *api) panelOlder(w http.ResponseWriter, r *http.Request) {
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	offset = max(offset, 0)
	brews, err := a.d.Store().BrewsPage(r.Context(), offset, coffeePageSize)
	if err != nil {
		panelFail(w, err)
		return
	}
	loc := a.d.tn.now().Location()
	p := olderPage{Top: a.top(panelView(r), a.d.Status())}
	for _, b := range brews {
		l := lineOf(b, loc)
		h := l.At.Format("Mon 2 Jan")
		if n := len(p.Days); n == 0 || p.Days[n-1].Heading != h {
			p.Days = append(p.Days, olderDay{Heading: h})
		}
		d := &p.Days[len(p.Days)-1]
		d.Lines = append(d.Lines, l)
	}
	if len(brews) == coffeePageSize {
		p.More = fmt.Sprintf("/panel/shots/older?offset=%d", offset+coffeePageSize)
	}
	a.render(w, "olderpage", p)
}
