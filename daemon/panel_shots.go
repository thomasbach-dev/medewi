package daemon

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/thomasbach-dev/medewi/apijson"
	"github.com/thomasbach-dev/medewi/brew"
	"github.com/thomasbach-dev/medewi/store"
)

func (a *api) panelShotRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /panel/shots", a.panelShots)
	mux.HandleFunc("GET /panel/shots/older", a.panelOlder) // the literal wins over {id}
	mux.HandleFunc("GET /panel/shots/{id}", a.panelShotPage)
	mux.HandleFunc("POST /panel/shots/{id}", a.panelShotSave)
	mux.HandleFunc("POST /panel/shots/{id}/move", a.panelShotMove)
	mux.HandleFunc("POST /panel/shots/{id}/leave", a.panelShotLeave)
}

// shotCard is one shot with everything the barista can do to it. Said is
// what the last action did, Msg why it was refused.
type shotCard struct {
	apijson.Brew
	At        time.Time // the start, in the daemon's zone
	Deviation string    // see ranWith
	// CanAdjust: the shot is linked to a recipe of an open batch, so a new
	// version can be added from here.
	CanAdjust bool
	Targets   []moveTarget // the open recipes the shot can be moved to
	Said, Msg string
	Chart     chartData
	// CoffeeID is the coffee of the shot's recipe, 0 when not linked;
	// PreviousID the shot before it of that coffee, 0 for none.
	CoffeeID, PreviousID int64
	// With is the shot picked to be drawn behind (?with=), 0 for the
	// default. The card's forms send it back, so that their answer keeps it.
	With int64
}

// moveTarget is an open recipe in a shot's "Move to…" list.
type moveTarget struct {
	ID            int64
	Drink, Coffee string
}

// shotLine is one brew in "Earlier today".
type shotLine struct {
	ID            int64
	At            time.Time
	Kind          string
	Drink, Coffee string // "" when not linked
	DurationS     float64
	Flush         bool // a flush cannot be opened
}

// lineOf is the line of a closed brew, its time in loc.
func lineOf(b store.Brew, loc *time.Location) shotLine {
	return shotLine{
		ID: b.ID, At: b.StartedAt.In(loc), Kind: b.Kind, Drink: b.DrinkName, Coffee: b.CoffeeName,
		DurationS: b.DurationS, Flush: b.Kind == string(brew.Flush),
	}
}

// runningCard is the card of the brew that is open.
type runningCard struct {
	Recipe *store.Recipe // what the shot would count for now; nil for none
	Link   string        // "next" or "default"; "" without a recipe
	Chart  chartData     // Open true
}

// shotsData is the barista's shots part: the running shot or the last
// shot, and today's others.
type shotsData struct {
	BrewOpen bool
	Running  *runningCard
	Last     *shotCard
	Earlier  []shotLine
}

// runningOf is the card of the open brew b: its recipe is the choice's
// next while that holds, else the default.
func (a *api) runningOf(ctx context.Context, b store.Brew, now time.Time) (*runningCard, error) {
	st := a.d.Store()
	c, err := st.Choice(ctx, now)
	if err != nil {
		return nil, err
	}
	rc := &runningCard{Chart: chartData{BrewID: b.ID, Open: true, Points: true}}
	id := c.NextRecipeID
	if id != nil {
		rc.Link = "next"
	} else if id = c.DefaultRecipeID; id != nil {
		rc.Link = "default"
	} else {
		return rc, nil
	}
	r, err := st.Recipe(ctx, *id)
	if err != nil {
		return nil, err
	}
	rc.Recipe = &r
	prev, err := st.PreviousShot(ctx, r.CoffeeID, b.StartedAt)
	if err != nil {
		return nil, err
	}
	rc.Chart.Behind = a.behindOf(prev)
	return rc, nil
}

// shotView builds shot cards for one request.
type shotView struct {
	a       *api
	ctx     context.Context
	brews   *brewView
	targets []moveTarget
	loc     *time.Location
}

func (a *api) newShotView(ctx context.Context) (*shotView, error) {
	open, err := a.d.Store().Recipes(ctx, false)
	if err != nil {
		return nil, err
	}
	v := &shotView{a: a, ctx: ctx, brews: newBrewView(ctx, a.d.Store()), loc: a.d.tn.now().Location()}
	for _, r := range open {
		v.targets = append(v.targets, moveTarget{r.ID, r.DrinkName, r.CoffeeName})
	}
	return v, nil
}

// card is brew b's card; with is the ?with= value, see behind.
func (v *shotView) card(b store.Brew, said, msg, with string) (shotCard, error) {
	j, err := v.brews.brew(b)
	if err != nil {
		return shotCard{}, err
	}
	c := shotCard{
		Brew: j, At: b.StartedAt.In(v.loc), Deviation: ranWith(j),
		Targets: v.targets, Said: said, Msg: msg,
	}
	if c.Chart, err = v.chart(b, with); err != nil {
		return shotCard{}, err
	}
	if id, ok := formID(with); ok && c.Chart.Behind != nil && c.Chart.Behind.ID == id {
		c.With = id
	}
	if b.CoffeeID != nil {
		c.CoffeeID = *b.CoffeeID
		prev, err := v.a.d.Store().PreviousShot(v.ctx, c.CoffeeID, b.StartedAt)
		if err != nil {
			return shotCard{}, err
		}
		if prev != nil {
			c.PreviousID = prev.ID
		}
	}
	if j.Recipe != nil {
		r, err := v.brews.recipe(j.Recipe.RecipeID)
		if err != nil {
			return shotCard{}, err
		}
		c.CanAdjust = !r.BatchFinished
	}
	return c, nil
}

func (a *api) shotsPart(ctx context.Context) (shotsData, error) {
	st, now := a.d.Store(), a.d.tn.now()
	out := shotsData{BrewOpen: a.d.Status().BrewOpen}
	v, err := a.newShotView(ctx)
	if err != nil {
		return out, err
	}
	recent, err := st.Brews(ctx, maxBrewLimit)
	if err != nil {
		return out, err
	}
	last := lastShot(recent)
	if out.BrewOpen && len(recent) > 0 && recent[0].EndedAt == nil {
		if out.Running, err = a.runningOf(ctx, recent[0], now); err != nil {
			return out, err
		}
	}
	if last != nil && out.Running == nil {
		c, err := v.card(*last, "", "", "")
		if err != nil {
			return out, err
		}
		out.Last = &c
	}
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	today, err := st.BrewsBetween(ctx, &midnight, nil, maxBrewLimit)
	if err != nil {
		return out, err
	}
	for _, b := range today {
		if b.EndedAt == nil || (out.Last != nil && b.ID == last.ID) {
			continue // the running brew has its card; the last shot, when it has one, too
		}
		out.Earlier = append(out.Earlier, lineOf(b, v.loc))
	}
	return out, nil
}

func (a *api) panelShots(w http.ResponseWriter, r *http.Request) {
	p, err := a.shotsPart(r.Context())
	if err != nil {
		panelFail(w, err)
		return
	}
	a.render(w, "shots", p)
}

// shotID reads the path's brew id; a 400 is answered for a bad one.
func shotID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, ok := formID(r.PathValue("id"))
	if !ok {
		http.Error(w, "want a shot's id", http.StatusBadRequest)
	}
	return id, ok
}

// shotCardOf builds the card of brew id; with is the ?with= value.
func (a *api) shotCardOf(ctx context.Context, id int64, said, msg, with string) (shotCard, error) {
	b, err := a.d.Store().Brew(ctx, id)
	if err != nil {
		return shotCard{}, err
	}
	v, err := a.newShotView(ctx)
	if err != nil {
		return shotCard{}, err
	}
	return v.card(b, said, msg, with)
}

// renderShot answers an action on a shot with its card, the shot behind
// it as the form's with names.
func (a *api) renderShot(w http.ResponseWriter, r *http.Request, id int64, said, msg string) {
	c, err := a.shotCardOf(r.Context(), id, said, msg, r.FormValue("with"))
	if err != nil {
		panelFail(w, err)
		return
	}
	a.render(w, "shot", c)
}

// panelShotPage is a shot of "Earlier today", opened: a page with its card.
func (a *api) panelShotPage(w http.ResponseWriter, r *http.Request) {
	id, ok := shotID(w, r)
	if !ok {
		return
	}
	c, err := a.shotCardOf(r.Context(), id, "", "", r.URL.Query().Get("with"))
	if err != nil {
		panelFail(w, err)
		return
	}
	a.render(w, "shotpage", struct {
		Top  topData
		Shot shotCard
	}{a.top(panelView(r), a.d.Status()), c})
}

// conflictMsg says why MoveBrew or SetBrewWeights refused brew id.
func (a *api) conflictMsg(ctx context.Context, id int64) string {
	if b, err := a.d.Store().Brew(ctx, id); err == nil && b.EndedAt == nil {
		return "Not saved: the brew is still open."
	}
	return "Not saved: a flush belongs to no recipe."
}

// panelShotSave stores a shot's grams out, grams in (empty: the batch's
// again) and note. All three are checked before one is stored.
func (a *api) panelShotSave(w http.ResponseWriter, r *http.Request) {
	id, ok := shotID(w, r)
	if !ok || !panelForm(w, r) {
		return
	}
	ctx := r.Context()
	weight := func(field, name string, lo, hi float64) (*float64, string) {
		v, given, err := formNumber(r.PostForm.Get(field))
		switch {
		case !given:
			return nil, ""
		case err != nil || !inRange(v, lo, hi):
			return nil, "Not saved: " + name + " must be a number of grams in the usual range."
		}
		return &v, ""
	}
	out, msg := weight("grams_out_g", "grams out", minGramsOut, maxGramsOut)
	in, msgIn := weight("grams_in_g", "grams in", minGrams, maxGrams)
	note := strings.TrimSpace(r.PostForm.Get("note"))
	switch {
	case msg != "":
	case msgIn != "":
		msg = msgIn
	case !validNote(note):
		msg = "Not saved: the note is one line of at most 200 characters."
	}
	if msg != "" {
		a.renderShot(w, r, id, "", msg)
		return
	}
	st := a.d.Store()
	switch err := st.SetBrewWeights(ctx, id, in, out); {
	case errors.Is(err, store.ErrConflict):
		a.renderShot(w, r, id, "", a.conflictMsg(ctx, id))
		return
	case err != nil:
		panelFail(w, err)
		return
	}
	// The weights are stored: the status follows, whatever the note does.
	err := a.d.SetBrewNote(ctx, id, note)
	a.d.refreshLastBrew(ctx)
	if err != nil {
		panelFail(w, err)
		return
	}
	a.renderShot(w, r, id, "Saved.", "")
}

// panelShotMove links a shot to another recipe (form recipe_id: an id, or
// "none" to unlink) or to its suggestion (form suggested=1).
func (a *api) panelShotMove(w http.ResponseWriter, r *http.Request) {
	id, ok := shotID(w, r)
	if !ok || !panelForm(w, r) {
		return
	}
	ctx, st := r.Context(), a.d.Store()
	var target *int64
	switch raw := r.PostForm.Get("recipe_id"); {
	case r.PostForm.Get("suggested") == "1":
		b, err := st.Brew(ctx, id)
		if err != nil {
			panelFail(w, err)
			return
		}
		if b.SuggestedRecipeID == nil {
			a.renderShot(w, r, id, "", "This shot has no suggestion.")
			return
		}
		target = b.SuggestedRecipeID
	case raw == "none":
	default:
		rid, ok := formID(raw)
		if !ok {
			http.Error(w, "recipe_id: want a recipe's id or none", http.StatusBadRequest)
			return
		}
		target = &rid
	}
	switch err := st.MoveBrew(ctx, id, target); {
	case errors.Is(err, store.ErrConflict):
		a.renderShot(w, r, id, "", a.conflictMsg(ctx, id))
	case err != nil:
		panelFail(w, err)
	default:
		a.d.refreshLastBrew(ctx)
		a.renderShot(w, r, id, "", "")
	}
}

// panelShotLeave drops a shot's suggestion: it stays where it is.
func (a *api) panelShotLeave(w http.ResponseWriter, r *http.Request) {
	id, ok := shotID(w, r)
	if !ok {
		return
	}
	if err := a.d.Store().DropSuggestion(r.Context(), id); err != nil {
		panelFail(w, err)
		return
	}
	a.d.refreshLastBrew(r.Context())
	a.renderShot(w, r, id, "", "")
}
