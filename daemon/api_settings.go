package daemon

import (
	"net/http"

	"github.com/thomasbach-dev/medewi/apijson"
)

// settings answers the machine's settings that an apply can set, read
// now (Daemon.Settings); the query path=PREFIX narrows them to a menu.
func (a *api) settings(_ http.ResponseWriter, r *http.Request) (any, error) {
	vals, notes, err := a.d.Settings(r.Context(), r.URL.Query().Get("path"))
	if err != nil {
		return nil, err
	}
	out := apijson.Settings{Settings: make([]apijson.Setting, len(vals)), Notes: append([]string{}, notes...)}
	for i, v := range vals {
		out.Settings[i] = apijson.Setting{Path: v.Path, Value: v.Value}
	}
	return out, nil
}
