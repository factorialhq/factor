package errs

import (
	"errors"
	"net/http"
	"runtime/debug"

	"github.com/go-chi/chi/v5/middleware"
)

// OnError writes the response for a recovered panic.
type OnError func(w http.ResponseWriter, r *http.Request, status int, msg string)

// Recoverer catches a panic in next, logs it with its stack (through chi's log entry when the request has one),
// and hands Status's mapping to onError. http.ErrAbortHandler and upgraded connections panic on.
func Recoverer(onError OnError, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			rvr := recover()
			if rvr == nil {
				return
			}
			if rvr == http.ErrAbortHandler {
				panic(rvr)
			}
			// Do not try to write a response for upgraded connections.
			if r.Header.Get("Connection") == "Upgrade" {
				panic(rvr)
			}
			if logEntry := middleware.GetLogEntry(r); logEntry != nil {
				logEntry.Panic(rvr, debug.Stack())
			} else {
				middleware.PrintPrettyStack(rvr)
			}
			status, msg := Status(rvr)
			onError(w, r, status, msg)
		}()
		next.ServeHTTP(w, r)
	}
}

// Status maps a recovered panic value to a status and a message safe to show: a PermissionError anywhere in its
// chain is 403 and a ValidationError 400, both with their message; anything else is 500 "Internal Server Error".
func Status(rvr any) (int, string) {
	err := AsError(rvr)
	var forbidden *PermissionError
	if errors.As(err, &forbidden) {
		return http.StatusForbidden, forbidden.Message
	}
	var badReq *ValidationError
	if errors.As(err, &badReq) {
		return http.StatusBadRequest, badReq.Message
	}
	return http.StatusInternalServerError, "Internal Server Error"
}
