package daemon

import (
	"errors"
	"net/http"
	"time"

	"github.com/thomasbach-dev/medewi/store"
)

func (a *api) batchRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/batches", a.listBatches)
	mux.HandleFunc("POST /api/batches", a.addBatch)
	mux.HandleFunc("PUT /api/batches/{id}", a.updateBatch)
	mux.HandleFunc("POST /api/batches/{id}/portion", a.portionBatch)
	mux.HandleFunc("POST /api/batches/{id}/finish", a.finishBatch)
	mux.HandleFunc("POST /api/batches/{id}/reopen", a.reopenBatch)
}

const (
	minGrams, maxGrams  = 1, 40
	minDoses, maxDoses  = 1, 500
	maxCorrection       = 500
	msgNeedPortion      = "portion the batch first"
	msgPortionedNeeds   = "a portioned batch needs grams_in, doses_frozen and frozen_on"
	msgAlreadyPortioned = "the batch is already portioned"
	msgBatchFinished    = "the batch is finished"
	msgNoSuchCoffee     = "coffee_id: no such coffee"
)

type batchJSON struct {
	ID          int64       `json:"id"`
	CoffeeID    int64       `json:"coffee_id"`
	CoffeeName  string      `json:"coffee_name"`
	OpenedOn    store.Date  `json:"opened_on"`
	GramsIn     *float64    `json:"grams_in"`
	Basket      string      `json:"basket"`
	DosesFrozen *int        `json:"doses_frozen"`
	FrozenOn    *store.Date `json:"frozen_on"`
	PortionedAt *time.Time  `json:"portioned_at"`
	Correction  int         `json:"correction"`
	FinishedAt  *time.Time  `json:"finished_at"`
	DosesLeft   *int        `json:"doses_left"`
}

func toBatchJSON(b store.Batch) batchJSON {
	return batchJSON{
		b.ID, b.CoffeeID, b.CoffeeName, b.OpenedOn, b.GramsIn, b.Basket, b.DosesFrozen,
		b.FrozenOn, b.PortionedAt, b.Correction, b.FinishedAt, b.DosesLeft(),
	}
}

// requiredDate parses a date that must be given.
func requiredDate(w http.ResponseWriter, field string, s *string) (store.Date, bool) {
	if s == nil {
		fieldErr(w, field, "required, want YYYY-MM-DD")
		return "", false
	}
	d, ok := dateField(w, field, s)
	if !ok {
		return "", false
	}
	return *d, true
}

func gramsOK(w http.ResponseWriter, g float64) bool {
	if !inRange(g, minGrams, maxGrams) {
		fieldErr(w, "grams_in", "want 1 to 40")
		return false
	}
	return true
}

func dosesOK(w http.ResponseWriter, field string, n int) bool {
	if !inRange(float64(n), minDoses, maxDoses) {
		fieldErr(w, field, "want 1 to 500")
		return false
	}
	return true
}

// sendBatch answers with the stored batch id.
func (a *api) sendBatch(w http.ResponseWriter, r *http.Request, id int64) {
	b, err := a.d.Store().Batch(r.Context(), id)
	if err != nil {
		storeFail(w, "batch", "", err)
		return
	}
	writeJSON(w, http.StatusOK, toBatchJSON(b))
}

func (a *api) listBatches(w http.ResponseWriter, r *http.Request) {
	bs, err := a.d.Store().Batches(r.Context(), r.URL.Query().Get("all") == "1")
	if err != nil {
		storeFail(w, "batch", "", err)
		return
	}
	out := make([]batchJSON, 0, len(bs))
	for _, b := range bs {
		out = append(out, toBatchJSON(b))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *api) addBatch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		CoffeeID int64   `json:"coffee_id"`
		OpenedOn *string `json:"opened_on"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.CoffeeID <= 0 {
		fieldErr(w, "coffee_id", "required")
		return
	}
	opened, ok := requiredDate(w, "opened_on", body.OpenedOn)
	if !ok {
		return
	}
	ctx, st := r.Context(), a.d.Store()
	cs, err := st.Coffees(ctx)
	if err != nil {
		storeFail(w, "coffee", "", err)
		return
	}
	found := false
	for _, c := range cs {
		found = found || c.ID == body.CoffeeID
	}
	if !found {
		writeErr(w, http.StatusNotFound, errors.New(msgNoSuchCoffee))
		return
	}
	id, err := st.AddBatch(ctx, body.CoffeeID, opened)
	if err != nil {
		storeFail(w, "batch", "", err)
		return
	}
	a.sendBatch(w, r, id)
}

func (a *api) updateBatch(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		OpenedOn    *string  `json:"opened_on"`
		GramsIn     *float64 `json:"grams_in"`
		Basket      string   `json:"basket"`
		Correction  int      `json:"correction"`
		DosesFrozen *int     `json:"doses_frozen"`
		FrozenOn    *string  `json:"frozen_on"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	rec := store.Batch{ID: id, GramsIn: body.GramsIn, DosesFrozen: body.DosesFrozen, Correction: body.Correction}
	if rec.OpenedOn, ok = requiredDate(w, "opened_on", body.OpenedOn); !ok {
		return
	}
	if rec.GramsIn != nil && !gramsOK(w, *rec.GramsIn) {
		return
	}
	if rec.DosesFrozen != nil && !dosesOK(w, "doses_frozen", *rec.DosesFrozen) {
		return
	}
	if !inRange(float64(rec.Correction), -maxCorrection, maxCorrection) {
		fieldErr(w, "correction", "want -500 to 500")
		return
	}
	if rec.Basket, ok = textField(w, "basket", body.Basket); !ok {
		return
	}
	if rec.FrozenOn, ok = dateField(w, "frozen_on", body.FrozenOn); !ok {
		return
	}
	ctx, st := r.Context(), a.d.Store()
	if err := st.UpdateBatch(ctx, rec); err != nil {
		msg := ""
		if errors.Is(err, store.ErrConflict) {
			msg = msgNeedPortion
			if cur, gerr := st.Batch(ctx, id); gerr == nil && cur.PortionedAt != nil {
				msg = msgPortionedNeeds
			}
		}
		storeFail(w, "batch", msg, err)
		return
	}
	a.sendBatch(w, r, id)
}

func (a *api) portionBatch(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		GramsIn  float64 `json:"grams_in"`
		Basket   string  `json:"basket"`
		Doses    int     `json:"doses"`
		FrozenOn *string `json:"frozen_on"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	p := store.Portion{GramsIn: body.GramsIn, Doses: body.Doses}
	if !gramsOK(w, p.GramsIn) || !dosesOK(w, "doses", p.Doses) {
		return
	}
	if p.Basket, ok = textField(w, "basket", body.Basket); !ok {
		return
	}
	if p.FrozenOn, ok = requiredDate(w, "frozen_on", body.FrozenOn); !ok {
		return
	}
	ctx, st := r.Context(), a.d.Store()
	if cur, err := st.Batch(ctx, id); err == nil {
		cs, cerr := st.Coffees(ctx)
		if cerr != nil {
			storeFail(w, "coffee", "", cerr)
			return
		}
		for _, c := range cs {
			if c.ID == cur.CoffeeID && c.RoastedOn != nil && p.FrozenOn < *c.RoastedOn {
				writeErr(w, http.StatusBadRequest, errors.New("frozen_on is before the coffee's roast date"))
				return
			}
		}
	}
	if err := st.PortionBatch(ctx, id, p, a.d.tn.now()); err != nil {
		msg := ""
		if errors.Is(err, store.ErrConflict) {
			msg = msgAlreadyPortioned
			if cur, gerr := st.Batch(ctx, id); gerr == nil && cur.PortionedAt == nil {
				msg = msgBatchFinished
			}
		}
		storeFail(w, "batch", msg, err)
		return
	}
	a.sendBatch(w, r, id)
}

func (a *api) finishBatch(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	cleared, err := a.d.Store().FinishBatch(r.Context(), id, a.d.tn.now())
	if err != nil {
		storeFail(w, "batch", "", err)
		return
	}
	b, err := a.d.Store().Batch(r.Context(), id)
	if err != nil {
		storeFail(w, "batch", "", err)
		return
	}
	type clearedJSON struct {
		Default bool `json:"default"`
		Next    bool `json:"next"`
	}
	writeJSON(w, http.StatusOK, struct {
		batchJSON
		Cleared clearedJSON `json:"cleared"`
	}{toBatchJSON(b), clearedJSON(cleared)})
}

func (a *api) reopenBatch(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := a.d.Store().ReopenBatch(r.Context(), id); err != nil {
		storeFail(w, "batch", "", err)
		return
	}
	a.sendBatch(w, r, id)
}
