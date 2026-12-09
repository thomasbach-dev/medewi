package daemon

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/thomasbach-dev/medewi/store"
)

func (a *api) panelAdjustRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /panel/recipes/{id}/adjust", a.panelAdjustPage)
	mux.HandleFunc("POST /panel/recipes/{id}/adjust/preview", a.panelAdjustPreview)
	mux.HandleFunc("POST /panel/recipes/{id}/adjust", a.panelAdjustSave)
}

const (
	msgNothingChanged = "Nothing changed."
	msgStale          = "The recipe was changed meanwhile. Open the form again."
)

// adjustRecipe reads the path's recipe; a 400 or 404 is answered when
// there is none.
func (a *api) adjustRecipe(w http.ResponseWriter, r *http.Request) (store.Recipe, bool) {
	id, ok := formID(r.PathValue("id"))
	if !ok {
		http.Error(w, "want a recipe's id", http.StatusBadRequest)
		return store.Recipe{}, false
	}
	rec, err := a.d.Store().Recipe(r.Context(), id)
	if err != nil {
		panelFail(w, err)
		return rec, false
	}
	return rec, true
}

// panelAdjustPage is the form, opened on the recipe's current version.
func (a *api) panelAdjustPage(w http.ResponseWriter, r *http.Request) {
	rec, ok := a.adjustRecipe(w, r)
	if !ok {
		return
	}
	v := adjustView{
		Recipe: rec, BaseSeq: rec.Current.Seq, NewSeq: rec.Current.Seq + 1,
		Grind: rec.Current.Grind, TargetOut: trimNum(rec.Current.TargetOutG),
		Finished: rec.BatchFinished,
	}
	if rec.BatchFinished {
		v.Msg = msgFinished
	}
	v.ShotID, _ = formID(r.URL.Query().Get("shot"))
	a.render(w, "adjustpage", struct {
		Top    topData
		Adjust adjustView
	}{a.top(panelView(r), a.d.Status()), v})
}

// adjustTyped reads the form into a view of rec and the version a save
// would store. v.Msg names the first field that cannot be stored; without
// one, v.CanSave says whether anything changed. A 400 is answered (ok
// false) for a form without the version it was opened on.
func (a *api) adjustTyped(w http.ResponseWriter, r *http.Request, rec store.Recipe) (v adjustView, next store.RecipeVersion, ok bool) {
	if !panelForm(w, r) {
		return v, next, false
	}
	f := r.PostForm
	base, err := strconv.Atoi(f.Get("base_seq"))
	if err != nil || base <= 0 {
		http.Error(w, "base_seq: want the version the form was opened on", http.StatusBadRequest)
		return v, next, false
	}
	v = adjustView{
		Recipe: rec, BaseSeq: base, NewSeq: base + 1, Typed: true,
		Grind: strings.TrimSpace(f.Get("grind")), TargetOut: strings.TrimSpace(f.Get("target_out_g")),
		Note: strings.TrimSpace(f.Get("note")),
	}
	v.ShotID, _ = formID(f.Get("shot"))
	next = rec.Current // everything the form does not offer stays
	out, given, nerr := formNumber(v.TargetOut)
	_, grindOK := cleanName(v.Grind)
	switch {
	case rec.Current.Seq != base:
		// The form shows another version's values: say so before anything
		// is compared with the wrong one. The store checks again at the save.
		v.Msg = msgStale
	case !grindOK:
		v.Msg = "The grind setting cannot be empty, and is at most 100 characters on one line."
	case !given || nerr != nil || !inRange(out, 1, 200):
		v.Msg = "Target out must be a number from 1 to 200 g."
	case !validText(v.Note, maxText):
		v.Msg = "The note is one line of at most 200 characters."
	default:
		next.Grind, next.TargetOutG, next.Note = v.Grind, out, v.Note
		v.Changes = adjustChanges(rec.Current, v.Grind, out)
		v.CanSave = len(v.Changes) > 0
	}
	return v, next, true
}

// panelAdjustPreview answers a change of a field with the summary and the
// buttons; the fields themselves are never replaced.
func (a *api) panelAdjustPreview(w http.ResponseWriter, r *http.Request) {
	rec, ok := a.adjustRecipe(w, r)
	if !ok {
		return
	}
	v, _, ok := a.adjustTyped(w, r, rec)
	if !ok {
		return
	}
	a.render(w, "adjust-summary", v)
}

// panelAdjustSave adds the version. It is refused, with the form and a
// message, when a field cannot be stored, when nothing changed, when
// another version was added since the form was opened, or when the batch
// was finished.
func (a *api) panelAdjustSave(w http.ResponseWriter, r *http.Request) {
	rec, ok := a.adjustRecipe(w, r)
	if !ok {
		return
	}
	v, next, ok := a.adjustTyped(w, r, rec)
	if !ok {
		return
	}
	switch {
	case v.Msg != "":
	case !v.CanSave:
		v.Msg = msgNothingChanged
	default:
		stored, err := a.d.Store().AddRecipeVersionIf(r.Context(), rec.ID, v.BaseSeq, next, a.d.tn.now())
		switch {
		case errors.Is(err, store.ErrStale):
			v.Msg, v.CanSave = msgStale, false
		case errors.Is(err, store.ErrConflict):
			v.Msg, v.CanSave = msgFinished, false
		case err != nil:
			panelFail(w, err)
			return
		default:
			v.Saved = fmt.Sprintf("Saved version %d: %s.", stored.Seq, strings.Join(v.Changes, ", "))
		}
	}
	a.render(w, "adjust", v)
}
