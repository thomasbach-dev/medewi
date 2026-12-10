package daemon

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/thomasbach-dev/medewi/store"
)

// serve answers a handler's reply with 200 and its error with the status
// and message it stands for.
func TestServe(t *testing.T) {
	for name, c := range map[string]struct {
		out  any
		err  error
		code int
		body string
	}{
		"reply":         {out: map[string]int{"n": 1}, code: 200, body: `{"n":1}`},
		"refusal":       {err: refuse(http.StatusBadRequest, "name: %s", "empty"), code: 400, body: `{"error":"name: empty","ok":false}`},
		"field":         {err: fieldError("notes", "too long"), code: 400, body: `{"error":"notes: too long","ok":false}`},
		"wrapped":       {err: fmt.Errorf("saving: %w", refuse(http.StatusNotFound, "no such drink")), code: 404, body: `{"error":"no such drink","ok":false}`},
		"daemon error":  {err: ErrBrewOpen, code: 409, body: `{"error":"` + ErrBrewOpen.Error() + `","ok":false}`},
		"store missing": {err: storeError("coffee", "", store.ErrNotFound), code: 404, body: `{"error":"no such coffee","ok":false}`},
		"store dup":     {err: storeError("drink", `drink "x" exists already`, store.ErrConflict), code: 409, body: `{"error":"drink \"x\" exists already","ok":false}`},
		"store generic": {err: storeError("drink", "", store.ErrConflict), code: 409, body: `{"error":"drink exists already","ok":false}`},
		"store broken":  {err: storeError("drink", "", errors.New("disk full")), code: 500, body: `{"error":"store error","ok":false}`},
	} {
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			serve(func(http.ResponseWriter, *http.Request) (any, error) { return c.out, c.err })(w, httptest.NewRequest("GET", "/", nil))
			if w.Code != c.code || w.Body.String() != c.body+"\n" {
				t.Errorf("got %d %q, want %d %q", w.Code, w.Body.String(), c.code, c.body+"\n")
			}
		})
	}
}
