package daemon

import (
	"errors"
	"net/http"

	"github.com/thomasbach-dev/medewi/apijson"
	"github.com/thomasbach-dev/medewi/store"
)

func (a *api) batchRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/batches", serve(a.listBatches))
	mux.HandleFunc("POST /api/batches", serve(a.addBatch))
	mux.HandleFunc("PUT /api/batches/{id}", serve(a.updateBatch))
	mux.HandleFunc("POST /api/batches/{id}/portion", serve(a.portionBatch))
	mux.HandleFunc("POST /api/batches/{id}/finish", serve(a.finishBatch))
	mux.HandleFunc("POST /api/batches/{id}/reopen", serve(a.reopenBatch))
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

func toBatchJSON(b store.Batch) apijson.Batch {
	return apijson.Batch{
		ID: b.ID, CoffeeID: b.CoffeeID, CoffeeName: b.CoffeeName, OpenedOn: string(b.OpenedOn),
		GramsIn: b.GramsIn, Basket: b.Basket, DosesFrozen: b.DosesFrozen,
		FrozenOn: dateString(b.FrozenOn), PortionedAt: b.PortionedAt, Correction: b.Correction,
		FinishedAt: b.FinishedAt, DosesLeft: b.DosesLeft(),
	}
}

// dateString is a store date as the API sends it; nil stays nil.
func dateString(d *store.Date) *string {
	if d == nil {
		return nil
	}
	s := string(*d)
	return &s
}

// requiredDate parses a date that must be given.
func requiredDate(field string, s *string) (store.Date, error) {
	if s == nil {
		return "", fieldError(field, "required, want YYYY-MM-DD")
	}
	d, err := dateField(field, s)
	if err != nil {
		return "", err
	}
	return *d, nil
}

func checkGrams(g float64) error {
	if !inRange(g, minGrams, maxGrams) {
		return fieldError("grams_in", "want 1 to 40")
	}
	return nil
}

func checkDoses(field string, n int) error {
	if !inRange(float64(n), minDoses, maxDoses) {
		return fieldError(field, "want 1 to 500")
	}
	return nil
}

// batch is the stored batch id, as the API sends it.
func (a *api) batch(r *http.Request, id int64) (any, error) {
	b, err := a.d.Store().Batch(r.Context(), id)
	if err != nil {
		return nil, storeError("batch", "", err)
	}
	return toBatchJSON(b), nil
}

func (a *api) listBatches(_ http.ResponseWriter, r *http.Request) (any, error) {
	bs, err := a.d.Store().Batches(r.Context(), r.URL.Query().Get("all") == "1")
	if err != nil {
		return nil, storeError("batch", "", err)
	}
	out := make([]apijson.Batch, 0, len(bs))
	for _, b := range bs {
		out = append(out, toBatchJSON(b))
	}
	return out, nil
}

func (a *api) addBatch(w http.ResponseWriter, r *http.Request) (any, error) {
	var body struct {
		CoffeeID int64   `json:"coffee_id"`
		OpenedOn *string `json:"opened_on"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	if body.CoffeeID <= 0 {
		return nil, fieldError("coffee_id", "required")
	}
	opened, err := requiredDate("opened_on", body.OpenedOn)
	if err != nil {
		return nil, err
	}
	ctx, st := r.Context(), a.d.Store()
	cs, err := st.Coffees(ctx)
	if err != nil {
		return nil, storeError("coffee", "", err)
	}
	found := false
	for _, c := range cs {
		found = found || c.ID == body.CoffeeID
	}
	if !found {
		return nil, refuse(http.StatusNotFound, msgNoSuchCoffee)
	}
	id, err := st.AddBatch(ctx, body.CoffeeID, opened)
	if err != nil {
		return nil, storeError("batch", "", err)
	}
	return a.batch(r, id)
}

func (a *api) updateBatch(w http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var body struct {
		OpenedOn    *string  `json:"opened_on"`
		GramsIn     *float64 `json:"grams_in"`
		Basket      string   `json:"basket"`
		Correction  int      `json:"correction"`
		DosesFrozen *int     `json:"doses_frozen"`
		FrozenOn    *string  `json:"frozen_on"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	rec := store.Batch{ID: id, GramsIn: body.GramsIn, DosesFrozen: body.DosesFrozen, Correction: body.Correction}
	if rec.OpenedOn, err = requiredDate("opened_on", body.OpenedOn); err != nil {
		return nil, err
	}
	if rec.GramsIn != nil {
		if err := checkGrams(*rec.GramsIn); err != nil {
			return nil, err
		}
	}
	if rec.DosesFrozen != nil {
		if err := checkDoses("doses_frozen", *rec.DosesFrozen); err != nil {
			return nil, err
		}
	}
	if !inRange(float64(rec.Correction), -maxCorrection, maxCorrection) {
		return nil, fieldError("correction", "want -500 to 500")
	}
	if rec.Basket, err = textField("basket", body.Basket); err != nil {
		return nil, err
	}
	if rec.FrozenOn, err = dateField("frozen_on", body.FrozenOn); err != nil {
		return nil, err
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
		return nil, storeError("batch", msg, err)
	}
	return a.batch(r, id)
}

func (a *api) portionBatch(w http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var body struct {
		GramsIn  float64 `json:"grams_in"`
		Basket   string  `json:"basket"`
		Doses    int     `json:"doses"`
		FrozenOn *string `json:"frozen_on"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	p := store.Portion{GramsIn: body.GramsIn, Doses: body.Doses}
	if err := checkGrams(p.GramsIn); err != nil {
		return nil, err
	}
	if err := checkDoses("doses", p.Doses); err != nil {
		return nil, err
	}
	if p.Basket, err = textField("basket", body.Basket); err != nil {
		return nil, err
	}
	if p.FrozenOn, err = requiredDate("frozen_on", body.FrozenOn); err != nil {
		return nil, err
	}
	ctx, st := r.Context(), a.d.Store()
	if cur, err := st.Batch(ctx, id); err == nil {
		cs, cerr := st.Coffees(ctx)
		if cerr != nil {
			return nil, storeError("coffee", "", cerr)
		}
		for _, c := range cs {
			if c.ID == cur.CoffeeID && c.RoastedOn != nil && p.FrozenOn < *c.RoastedOn {
				return nil, refuse(http.StatusBadRequest, "frozen_on is before the coffee's roast date")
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
		return nil, storeError("batch", msg, err)
	}
	return a.batch(r, id)
}

func (a *api) finishBatch(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	cleared, err := a.d.Store().FinishBatch(r.Context(), id, a.d.tn.now())
	if err != nil {
		return nil, storeError("batch", "", err)
	}
	b, err := a.d.Store().Batch(r.Context(), id)
	if err != nil {
		return nil, storeError("batch", "", err)
	}
	type clearedJSON struct {
		Default bool `json:"default"`
		Next    bool `json:"next"`
	}
	return struct {
		apijson.Batch
		Cleared clearedJSON `json:"cleared"`
	}{toBatchJSON(b), clearedJSON(cleared)}, nil
}

func (a *api) reopenBatch(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	if err := a.d.Store().ReopenBatch(r.Context(), id); err != nil {
		return nil, storeError("batch", "", err)
	}
	return a.batch(r, id)
}
