package daemon

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
)

// handler is a JSON handler: it returns the reply, answered with 200, or
// an error. It writes nothing itself, so every error is answered in one
// place (serve).
type handler func(w http.ResponseWriter, r *http.Request) (any, error)

// serve adapts h to net/http.
func serve(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		out, err := h(w, r)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// refusal is an error answered with its own status and message.
type refusal struct {
	code int
	msg  string
}

func (e *refusal) Error() string { return e.msg }

// refuse returns a refusal with status code and the formatted message.
func refuse(code int, format string, a ...any) error {
	return &refusal{code, fmt.Sprintf(format, a...)}
}

// fieldError is a 400 that names the JSON field.
func fieldError(field, msg string) error {
	return refuse(http.StatusBadRequest, "%s: %s", field, msg)
}

// storeError is the refusal for a store error: 404 naming the record
// (what), 409 with dup (a generic message if ""), or a logged 500 that
// keeps the cause out of the reply.
func storeError(what, dup string, err error) error {
	switch code := storeStatus(err); code {
	case http.StatusNotFound:
		return refuse(code, "no such %s", what)
	case http.StatusConflict:
		if dup == "" {
			dup = what + " exists already"
		}
		return refuse(code, "%s", dup)
	default:
		slog.Warn("api: "+what, "err", err)
		return refuse(code, "store error")
	}
}

// writeError answers err: a refusal with its status and message, any
// other error with its status from statusFor and its own text.
func writeError(w http.ResponseWriter, err error) {
	var r *refusal
	if errors.As(err, &r) {
		writeErr(w, r.code, errors.New(r.msg))
		return
	}
	writeErr(w, statusFor(err), err)
}
