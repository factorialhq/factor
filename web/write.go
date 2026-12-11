package web

import (
	"context"
	"errors"
	"net/http"

	"github.com/factorialhq/factor/errs"
)

// WriteAuth is who a write lets in, and how it answers everyone else. P is the app's permission type.
type WriteAuth[P any] struct {
	Permission P
	// an API client: also accepts a bearer token, and answers a failed login or permission check with a JSON error
	API bool
}

// Writes are the write middlewares for an app with session S, permission P and actor A. The app's own parts (the
// write's transaction and session, the auth check, how errors answer) come in as hooks.
type Writes[S, P, A any] struct {
	LocalDev bool
	// RunWrite runs write on a new session in a transaction it commits, or rolls back when dryRun (and tells the session
	// so). It returns write's error, or the transaction's.
	RunWrite func(ctx context.Context, dryRun bool, write func(session *S) error) error
	// Authorize checks req's login and permission on session, which it updates. When either fails it returns false, and
	// either has already answered or returns failure, which answers once the write's connection is released: a browser
	// error response refreshes the page, which renders it in a transaction of its own.
	Authorize func(session *S, req *RequestContext[S], auth WriteAuth[P]) (ok bool, failure func())
	// Actor is who a session that passed Authorize writes as
	Actor func(S) A
	// Recoverer turns a panic in next into an error response, JSON when api
	Recoverer func(api bool, next http.HandlerFunc) http.HandlerFunc
	// WriteError answers with status and msg: an error toast, or a JSON error when api
	WriteError func(w http.ResponseWriter, r *http.Request, api bool, status int, msg string)
	// Refresh answers a successful browser write; its Headers name the dry run header too
	Refresh Refresher
	// NavCounts reads the nav counts patch for writer once its write has committed; nil sends none
	NavCounts func(ctx context.Context, writer A) []byte
	// Refusal is the message a write hook refused err with, ok false when err isn't a refusal
	Refusal func(err error) (msg string, ok bool)
}

// errWriteDenied is the write's error when the login or permission check failed, which rolls it back
var errWriteDenied = errors.New("write denied")

// writeCore is what every write middleware shares: it runs the write, builds the RequestContext, checks auth and RBAC,
// and runs next. A failed check ends the write with denied (nil commits it). It returns the deferred auth failure, if
// any, and the write's error.
func writeCore[S, P, A any](
	c Writes[S, P, A],
	w http.ResponseWriter,
	r *http.Request,
	dryRun bool,
	auth WriteAuth[P],
	denied error,
	next func(RequestContext[S]) error,
) (authFailure func(), err error) {
	err = c.RunWrite(r.Context(), dryRun, func(session *S) error {
		req := &RequestContext[S]{
			Session:        *session,
			ResponseWriter: w,
			Request:        r,
			Ctx:            r.Context(),
			LocalDev:       c.LocalDev,
		}
		ok, failure := c.Authorize(session, req, auth)
		authFailure = failure
		req.Session = *session
		if !ok {
			return denied
		}
		return next(*req)
	})
	return authFailure, err
}

// Write is a browser write answered with SSE: the refreshed page, the handler's patches and the nav counts.
func (c Writes[S, P, A]) Write(permission P, next WriteHandlerFunc[S]) http.HandlerFunc {
	return c.Recoverer(false, func(w http.ResponseWriter, r *http.Request) {
		var writer A
		var result WriteHandlerOutput
		authFailure, err := writeCore(c, w, r, false, WriteAuth[P]{Permission: permission}, errWriteDenied, func(req RequestContext[S]) error {
			writer = c.Actor(req.Session)
			result = next(req)
			return nil
		})
		if authFailure != nil {
			authFailure()
			return
		}
		// a hook refused the write, which rolled it back
		if refusal, ok := c.Refusal(err); ok {
			c.WriteError(w, r, false, http.StatusBadRequest, refusal)
			return
		}
		if err == nil {
			// A write sends the nav counts with its response, read once it has committed so they count it: marking
			// notifications read clears the badge now, not at the nav's next fetch, up to a minute later. Writes
			// that skip the page refresh skip this read with it.
			var navCounts func() []byte
			if c.NavCounts != nil && !SkipsRefresh(r) {
				navCounts = func() []byte { return c.NavCounts(r.Context(), writer) }
			}
			c.Refresh.WriteSuccessResponse(w, r, result, navCounts)
		}
	})
}

// BrowserJSONWrite is a browser write answered with JSON: 204 when it commits, a JSON error when it's refused.
func (c Writes[S, P, A]) BrowserJSONWrite(permission P, next BrowserJSONWriteHandlerFunc[S]) http.HandlerFunc {
	return c.Recoverer(true, func(w http.ResponseWriter, r *http.Request) {
		// a failed check commits the write, as it always has; authFailure answers it
		authFailure, err := writeCore(c, w, r, false, WriteAuth[P]{Permission: permission}, nil, next)
		if authFailure != nil {
			authFailure()
			return
		}
		if refusal, ok := c.Refusal(err); ok {
			c.WriteError(w, r, true, http.StatusBadRequest, refusal)
			return
		}
		// a refused write (validation, permission) answers with its message, so the editor stops and says why; anything
		// else goes to the recoverer, which logs it
		if err != nil {
			status, msg := errs.Status(err)
			if status == http.StatusInternalServerError {
				panic(err)
			}
			c.WriteError(w, r, true, status, msg)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

// JSONWrite is an API write, signed in with a bearer token or the session cookie, answered with JSON. The dry run
// header validates the write, then rolls it back.
func (c Writes[S, P, A]) JSONWrite(permission P, next ApiWriteHandlerFunc[S]) http.HandlerFunc {
	return c.Recoverer(true, func(w http.ResponseWriter, r *http.Request) {
		dryRun := r.Header.Get(c.Refresh.Headers.DryRun) == "true"
		var result ApiWriteHandlerOutput
		authFailure, err := writeCore(c, w, r, dryRun, WriteAuth[P]{Permission: permission, API: true}, errWriteDenied, func(req RequestContext[S]) error {
			result = next(req)
			return nil
		})
		if authFailure != nil {
			authFailure()
			return
		}
		if refusal, ok := c.Refusal(err); ok {
			c.WriteError(w, r, true, http.StatusBadRequest, refusal)
			return
		}
		if err == nil {
			WriteJSON(w, result.JSON)
		}
	})
}
