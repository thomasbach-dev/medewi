package daemon

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/thomasbach-dev/medewi/store"
)

func (a *api) inventoryRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/roasters", a.listRoasters)
	mux.HandleFunc("POST /api/roasters", a.saveRoaster)
	mux.HandleFunc("PUT /api/roasters/{id}", a.saveRoaster)
	mux.HandleFunc("GET /api/coffees", a.listCoffees)
	mux.HandleFunc("POST /api/coffees", a.saveCoffee)
	mux.HandleFunc("PUT /api/coffees/{id}", a.saveCoffee)
	mux.HandleFunc("GET /api/drinks", a.listDrinks)
	mux.HandleFunc("POST /api/drinks", a.saveDrink)
	mux.HandleFunc("PUT /api/drinks/{id}", a.saveDrink)
	a.batchRoutes(mux)
	a.recipeRoutes(mux)
}

// pathID reads the {id} of a PUT route. For a POST route (no id) it
// returns 0 and ok. A value that is not a positive number is answered
// with a 400 and ok is false.
func pathID(w http.ResponseWriter, r *http.Request) (id int64, ok bool) {
	s := r.PathValue("id")
	if s == "" {
		return 0, true
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, errors.New("id must be a positive number"))
		return 0, false
	}
	return id, true
}

// storeFail answers a store error: 404, 409 or a logged 500. what names
// the record for a 404, dup is the message of a 409 (a generic one if "").
func storeFail(w http.ResponseWriter, what, dup string, err error) {
	switch code := storeStatus(err); code {
	case http.StatusNotFound:
		writeErr(w, code, errors.New("no such "+what))
	case http.StatusConflict:
		if dup == "" {
			dup = what + " exists already"
		}
		writeErr(w, code, errors.New(dup))
	default:
		slog.Warn("api: "+what, "err", err)
		writeErr(w, code, errors.New("store error"))
	}
}

// fieldErr answers a 400 that names the JSON field.
func fieldErr(w http.ResponseWriter, field, msg string) {
	writeErr(w, http.StatusBadRequest, fmt.Errorf("%s: %s", field, msg))
}

// textField trims s and checks it as free text of at most maxText bytes.
func textField(w http.ResponseWriter, field, s string) (string, bool) {
	s = strings.TrimSpace(s)
	if !validText(s, maxText) {
		fieldErr(w, field, "at most 200 bytes of text on one line, without control characters")
		return "", false
	}
	return s, true
}

// nameField checks a name through cleanName.
func nameField(w http.ResponseWriter, s string) (string, bool) {
	n, ok := cleanName(s)
	if !ok {
		fieldErr(w, "name", "required, at most 100 bytes of text on one line, without control characters")
	}
	return n, ok
}

// dateField parses an optional date; a null stays nil.
func dateField(w http.ResponseWriter, field string, s *string) (*store.Date, bool) {
	if s == nil {
		return nil, true
	}
	d, err := store.ParseDate(*s)
	if err != nil {
		fieldErr(w, field, "want YYYY-MM-DD")
		return nil, false
	}
	return &d, true
}

func dupMsg(what, name string) string {
	return fmt.Sprintf("%s %q exists already", what, name)
}

type roasterJSON struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Location string `json:"location"`
	Website  string `json:"website"`
	Notes    string `json:"notes"`
}

func (a *api) listRoasters(w http.ResponseWriter, r *http.Request) {
	rs, err := a.d.Store().Roasters(r.Context())
	if err != nil {
		storeFail(w, "roaster", "", err)
		return
	}
	out := make([]roasterJSON, 0, len(rs))
	for _, x := range rs {
		out = append(out, roasterJSON(x))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *api) saveRoaster(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		Name     string `json:"name"`
		Location string `json:"location"`
		Website  string `json:"website"`
		Notes    string `json:"notes"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	var rec store.Roaster
	if rec.Name, ok = nameField(w, body.Name); !ok {
		return
	}
	if rec.Location, ok = textField(w, "location", body.Location); !ok {
		return
	}
	if rec.Website, ok = textField(w, "website", body.Website); !ok {
		return
	}
	if rec.Notes, ok = textField(w, "notes", body.Notes); !ok {
		return
	}
	ctx, st := r.Context(), a.d.Store()
	var err error
	if id == 0 {
		rec.ID, err = st.AddRoaster(ctx, rec)
	} else {
		rec.ID = id
		err = st.UpdateRoaster(ctx, rec)
	}
	if err != nil {
		dup := ""
		if rs, lerr := st.Roasters(ctx); lerr == nil {
			for _, x := range rs {
				if x.ID != id && strings.EqualFold(x.Name, rec.Name) {
					dup = dupMsg("roaster", x.Name)
				}
			}
		}
		storeFail(w, "roaster", dup, err)
		return
	}
	writeJSON(w, http.StatusOK, roasterJSON(rec))
}

type coffeeJSON struct {
	ID            int64       `json:"id"`
	Name          string      `json:"name"`
	RoasterID     *int64      `json:"roaster_id"`
	RoasterName   string      `json:"roaster_name"`
	RoastedOn     *store.Date `json:"roasted_on"`
	FirstFrozenOn *store.Date `json:"first_frozen_on"`
	AgeAtFreezing *int        `json:"age_at_freezing_days"`
	Notes         string      `json:"notes"`
}

func toCoffeeJSON(c store.Coffee) coffeeJSON {
	return coffeeJSON{
		c.ID, c.Name, c.RoasterID, c.RoasterName, c.RoastedOn, c.FirstFrozenOn,
		c.AgeAtFreezingDays(), c.Notes,
	}
}

func (a *api) listCoffees(w http.ResponseWriter, r *http.Request) {
	cs, err := a.d.Store().Coffees(r.Context())
	if err != nil {
		storeFail(w, "coffee", "", err)
		return
	}
	out := make([]coffeeJSON, 0, len(cs))
	for _, c := range cs {
		out = append(out, toCoffeeJSON(c))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *api) saveCoffee(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		Name          string  `json:"name"`
		RoasterID     *int64  `json:"roaster_id"`
		RoastedOn     *string `json:"roasted_on"`
		FirstFrozenOn *string `json:"first_frozen_on"`
		Notes         string  `json:"notes"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	rec := store.Coffee{ID: id, RoasterID: body.RoasterID}
	if rec.Name, ok = nameField(w, body.Name); !ok {
		return
	}
	if rec.Notes, ok = textField(w, "notes", body.Notes); !ok {
		return
	}
	if rec.RoastedOn, ok = dateField(w, "roasted_on", body.RoastedOn); !ok {
		return
	}
	if rec.FirstFrozenOn, ok = dateField(w, "first_frozen_on", body.FirstFrozenOn); !ok {
		return
	}
	if rec.RoastedOn != nil && rec.FirstFrozenOn != nil && rec.RoastedOn.DaysUntil(*rec.FirstFrozenOn) < 0 {
		writeErr(w, http.StatusBadRequest, errors.New("first_frozen_on is before roasted_on"))
		return
	}
	ctx, st := r.Context(), a.d.Store()
	if rec.RoasterID != nil {
		rs, err := st.Roasters(ctx)
		if err != nil {
			storeFail(w, "roaster", "", err)
			return
		}
		found := false
		for _, x := range rs {
			found = found || x.ID == *rec.RoasterID
		}
		if !found {
			writeErr(w, http.StatusNotFound, errors.New("roaster_id: no such roaster"))
			return
		}
	}
	var err error
	if id == 0 {
		id, err = st.AddCoffee(ctx, rec)
	} else {
		err = st.UpdateCoffee(ctx, rec)
	}
	if err != nil {
		dup := ""
		if cs, lerr := st.Coffees(ctx); lerr == nil {
			for _, c := range cs {
				same := (c.RoasterID == nil) == (rec.RoasterID == nil) &&
					(c.RoasterID == nil || *c.RoasterID == *rec.RoasterID)
				if c.ID != rec.ID && same && strings.EqualFold(c.Name, rec.Name) {
					dup = dupMsg("coffee", c.Name)
				}
			}
		}
		storeFail(w, "coffee", dup, err)
		return
	}
	cs, err := st.Coffees(ctx)
	if err != nil {
		storeFail(w, "coffee", "", err)
		return
	}
	for _, c := range cs {
		if c.ID == id {
			writeJSON(w, http.StatusOK, toCoffeeJSON(c))
			return
		}
	}
	storeFail(w, "coffee", "", store.ErrNotFound)
}

type drinkJSON struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func (a *api) listDrinks(w http.ResponseWriter, r *http.Request) {
	ds, err := a.d.Store().Drinks(r.Context())
	if err != nil {
		storeFail(w, "drink", "", err)
		return
	}
	out := make([]drinkJSON, 0, len(ds))
	for _, d := range ds {
		out = append(out, drinkJSON(d))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *api) saveDrink(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	name, ok := nameField(w, body.Name)
	if !ok {
		return
	}
	ctx, st := r.Context(), a.d.Store()
	var err error
	if id == 0 {
		id, err = st.AddDrink(ctx, name)
	} else {
		err = st.RenameDrink(ctx, id, name)
	}
	if err != nil {
		dup := ""
		if ds, lerr := st.Drinks(ctx); lerr == nil {
			for _, d := range ds {
				if d.ID != id && strings.EqualFold(d.Name, name) {
					dup = dupMsg("drink", d.Name)
				}
			}
		}
		storeFail(w, "drink", dup, err)
		return
	}
	writeJSON(w, http.StatusOK, drinkJSON{id, name})
}
