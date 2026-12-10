package daemon

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/thomasbach-dev/medewi/apijson"
	"github.com/thomasbach-dev/medewi/store"
)

func (a *api) inventoryRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/roasters", serve(a.listRoasters))
	mux.HandleFunc("POST /api/roasters", serve(a.saveRoaster))
	mux.HandleFunc("PUT /api/roasters/{id}", serve(a.saveRoaster))
	mux.HandleFunc("GET /api/coffees", serve(a.listCoffees))
	mux.HandleFunc("POST /api/coffees", serve(a.saveCoffee))
	mux.HandleFunc("PUT /api/coffees/{id}", serve(a.saveCoffee))
	mux.HandleFunc("GET /api/drinks", serve(a.listDrinks))
	mux.HandleFunc("POST /api/drinks", serve(a.saveDrink))
	mux.HandleFunc("PUT /api/drinks/{id}", serve(a.saveDrink))
	a.batchRoutes(mux)
	a.recipeRoutes(mux)
}

// pathID reads the {id} of a PUT route. For a POST route (no id) it
// returns 0. A value that is not a positive number is a 400.
func pathID(r *http.Request) (int64, error) {
	s := r.PathValue("id")
	if s == "" {
		return 0, nil
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		return 0, refuse(http.StatusBadRequest, "id must be a positive number")
	}
	return id, nil
}

// textField trims s and checks it as free text of at most maxText bytes.
func textField(field, s string) (string, error) {
	s = strings.TrimSpace(s)
	if !validText(s, maxText) {
		return "", fieldError(field, "at most 200 bytes of text on one line, without control characters")
	}
	return s, nil
}

// nameField checks a name through cleanName.
func nameField(s string) (string, error) {
	n, ok := cleanName(s)
	if !ok {
		return "", fieldError("name", "required, at most 100 bytes of text on one line, without control characters")
	}
	return n, nil
}

// dateField parses an optional date; a null stays nil.
func dateField(field string, s *string) (*store.Date, error) {
	if s == nil {
		return nil, nil
	}
	d, err := store.ParseDate(*s)
	if err != nil {
		return nil, fieldError(field, "want YYYY-MM-DD")
	}
	return &d, nil
}

func dupMsg(what, name string) string {
	return fmt.Sprintf("%s %q exists already", what, name)
}

func (a *api) listRoasters(_ http.ResponseWriter, r *http.Request) (any, error) {
	rs, err := a.d.Store().Roasters(r.Context())
	if err != nil {
		return nil, storeError("roaster", "", err)
	}
	out := make([]apijson.Roaster, 0, len(rs))
	for _, x := range rs {
		out = append(out, apijson.Roaster(x))
	}
	return out, nil
}

func (a *api) saveRoaster(w http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var body struct {
		Name     string `json:"name"`
		Location string `json:"location"`
		Website  string `json:"website"`
		Notes    string `json:"notes"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	var rec store.Roaster
	if rec.Name, err = nameField(body.Name); err != nil {
		return nil, err
	}
	if rec.Location, err = textField("location", body.Location); err != nil {
		return nil, err
	}
	if rec.Website, err = textField("website", body.Website); err != nil {
		return nil, err
	}
	if rec.Notes, err = textField("notes", body.Notes); err != nil {
		return nil, err
	}
	ctx, st := r.Context(), a.d.Store()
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
		return nil, storeError("roaster", dup, err)
	}
	return apijson.Roaster(rec), nil
}

func toCoffeeJSON(c store.Coffee) apijson.Coffee {
	return apijson.Coffee{
		ID: c.ID, Name: c.Name, RoasterID: c.RoasterID, RoasterName: c.RoasterName,
		RoastedOn: dateString(c.RoastedOn), FirstFrozenOn: dateString(c.FirstFrozenOn),
		AgeAtFreezing: c.AgeAtFreezingDays(), Notes: c.Notes,
	}
}

func (a *api) listCoffees(_ http.ResponseWriter, r *http.Request) (any, error) {
	cs, err := a.d.Store().Coffees(r.Context())
	if err != nil {
		return nil, storeError("coffee", "", err)
	}
	out := make([]apijson.Coffee, 0, len(cs))
	for _, c := range cs {
		out = append(out, toCoffeeJSON(c))
	}
	return out, nil
}

func (a *api) saveCoffee(w http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var body struct {
		Name          string  `json:"name"`
		RoasterID     *int64  `json:"roaster_id"`
		RoastedOn     *string `json:"roasted_on"`
		FirstFrozenOn *string `json:"first_frozen_on"`
		Notes         string  `json:"notes"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	rec := store.Coffee{ID: id, RoasterID: body.RoasterID}
	if rec.Name, err = nameField(body.Name); err != nil {
		return nil, err
	}
	if rec.Notes, err = textField("notes", body.Notes); err != nil {
		return nil, err
	}
	if rec.RoastedOn, err = dateField("roasted_on", body.RoastedOn); err != nil {
		return nil, err
	}
	if rec.FirstFrozenOn, err = dateField("first_frozen_on", body.FirstFrozenOn); err != nil {
		return nil, err
	}
	if rec.RoastedOn != nil && rec.FirstFrozenOn != nil && rec.RoastedOn.DaysUntil(*rec.FirstFrozenOn) < 0 {
		return nil, refuse(http.StatusBadRequest, "first_frozen_on is before roasted_on")
	}
	ctx, st := r.Context(), a.d.Store()
	if rec.RoasterID != nil {
		rs, err := st.Roasters(ctx)
		if err != nil {
			return nil, storeError("roaster", "", err)
		}
		found := false
		for _, x := range rs {
			found = found || x.ID == *rec.RoasterID
		}
		if !found {
			return nil, refuse(http.StatusNotFound, "roaster_id: no such roaster")
		}
	}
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
		return nil, storeError("coffee", dup, err)
	}
	cs, err := st.Coffees(ctx)
	if err != nil {
		return nil, storeError("coffee", "", err)
	}
	for _, c := range cs {
		if c.ID == id {
			return toCoffeeJSON(c), nil
		}
	}
	return nil, storeError("coffee", "", store.ErrNotFound)
}

func (a *api) listDrinks(_ http.ResponseWriter, r *http.Request) (any, error) {
	ds, err := a.d.Store().Drinks(r.Context())
	if err != nil {
		return nil, storeError("drink", "", err)
	}
	out := make([]apijson.Drink, 0, len(ds))
	for _, d := range ds {
		out = append(out, apijson.Drink(d))
	}
	return out, nil
}

func (a *api) saveDrink(w http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var body struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	name, err := nameField(body.Name)
	if err != nil {
		return nil, err
	}
	ctx, st := r.Context(), a.d.Store()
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
		return nil, storeError("drink", dup, err)
	}
	return apijson.Drink{ID: id, Name: name}, nil
}
