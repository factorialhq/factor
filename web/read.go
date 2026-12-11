package web

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/factorialhq/factor/pgtx"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// How long a bounded snapshot page may take, its wait for a connection included. These pages read many rows from many
// queries (a unit's history, every active hold), so an unbounded one would hold a pool connection, and its snapshot, for
// as long as it runs. Past it the read is canceled and the page says so.
const SnapshotReadDeadline = 10 * time.Second

// ReadAuth is who a read lets in, and how it answers everyone else. P is the app's permission type.
type ReadAuth[P any] struct {
	Permission P
	// also accepts an API bearer token, not only the session cookie
	Bearer bool
	// answers a failed login or permission check with a JSON error, not a login redirect or an error page
	API bool
}

// Reads are the read middlewares for an app with session S and permission P. The app's own parts (the session, the auth
// check, how errors answer) come in as hooks.
type Reads[S, P any] struct {
	Pool     *pgxpool.Pool
	LocalDev bool
	// AllUsers is the permission every signed-in user has, which Read, the snapshot reads and the JSON reads ask for
	AllUsers P
	// NewSession starts a read's session on its transaction
	NewSession func(ctx context.Context, tx pgx.Tx) S
	// Authorize checks req's login and permission. When either fails it has already answered the request and returns false.
	Authorize func(req *RequestContext[S], auth ReadAuth[P]) bool
	// Recoverer turns a panic in next into an error response, JSON when api
	Recoverer func(api bool, next http.HandlerFunc) http.HandlerFunc
	// WriteError answers with status and msg: an error page, or a JSON error when api
	WriteError func(w http.ResponseWriter, r *http.Request, api bool, status int, msg string)
}

// errReadDenied is readCore's error when the login or permission check failed, which has already answered
var errReadDenied = errors.New("read denied")

// readCore is what every read middleware shares: it opens the read's transaction (never committed), builds the
// RequestContext, checks auth and RBAC, and runs next. A failed check has already answered the request and returns
// errReadDenied; any other error is the transaction's.
func readCore[S, P, T any](c Reads[S, P], w http.ResponseWriter, r *http.Request, auth ReadAuth[P], options pgx.TxOptions, next func(RequestContext[S]) T) (T, error) {
	started := time.Now()
	return pgtx.Run(r.Context(), c.Pool, false, func(tx pgx.Tx) (T, error) {
		var zero T
		req := &RequestContext[S]{
			Session:        c.NewSession(r.Context(), tx),
			ResponseWriter: w,
			Request:        r,
			Ctx:            r.Context(),
			LocalDev:       c.LocalDev,
			Started:        started,
		}
		if c.Authorize(req, auth) {
			return next(*req), nil
		}
		return zero, errReadDenied
	}, options)
}

func (c Reads[S, P]) Read(next ReadHandlerFunc[S]) http.HandlerFunc {
	return c.read(next, pgx.TxOptions{}, 0)
}

// SnapshotRead reads a page in one repeatable read snapshot, for a page assembled from many queries that must agree
// with each other: without it a write landing between two of them (a task completing, inventory moving) shows a record
// that never existed, like a build record whose task is done but whose work order isn't, or holds counts that don't
// match their rows. Read only, so it never fails on a serialization conflict.
//
// Not bounded, see BoundedSnapshotRead.
func (c Reads[S, P]) SnapshotRead(next ReadHandlerFunc[S]) http.HandlerFunc {
	return c.read(next, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, 0)
}

// BoundedSnapshotRead is SnapshotRead stopped past SnapshotReadDeadline, for a page whose size is up to its data (a
// unit's history, every active hold) rather than one screen's worth.
func (c Reads[S, P]) BoundedSnapshotRead(next ReadHandlerFunc[S]) http.HandlerFunc {
	return c.read(next, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, SnapshotReadDeadline)
}

// deadline 0 is none
func (c Reads[S, P]) read(next ReadHandlerFunc[S], options pgx.TxOptions, deadline time.Duration) http.HandlerFunc {
	return c.Recoverer(false, func(w http.ResponseWriter, r *http.Request) {
		written := false
		if deadline > 0 {
			ctx, cancel := context.WithTimeout(r.Context(), deadline)
			defer cancel()
			r = r.WithContext(ctx)
			timed_out := func() bool { return errors.Is(ctx.Err(), context.DeadlineExceeded) }
			// a query the deadline canceled fails wherever it ran, mostly as an internal assert: say why instead of
			// an internal error. Any other panic goes on to the Recoverer.
			defer func() {
				if written || !timed_out() {
					return
				}
				if rvr := recover(); rvr != nil {
					log.Printf("snapshot read past its %s deadline: %s: %v", deadline, r.URL.Path, rvr)
				}
				c.WriteError(w, r, false, http.StatusServiceUnavailable, fmt.Sprintf(
					"This page took longer than %d seconds to load, so it was stopped. Try again, or open a smaller part of it.", int(deadline.Seconds())))
			}()
		}
		result, err := readCore(c, w, r, ReadAuth[P]{Permission: c.AllUsers}, options, next)
		if errors.Is(err, errReadDenied) {
			// the login or permission check answered: a deadline passing now mustn't write a second response
			written = true
		} else if err == nil && result.Redirect != "" {
			http.Redirect(w, r, result.Redirect, http.StatusFound)
			written = true
		} else if err == nil {
			WriteHtml(w, result.HTML, result.DatastarPatchHeaders.ToMap())
			written = true
		}
	})
}

// TextRead reads a page whose handler writes its own response (markdown, a CSV template). api answers auth failures
// with JSON errors, not a login redirect; both accept a bearer token or the session cookie.
func (c Reads[S, P]) TextRead(permission P, api bool, next TextReadHandlerFunc[S]) http.HandlerFunc {
	return c.Recoverer(api, func(w http.ResponseWriter, r *http.Request) {
		readCore(c, w, r, ReadAuth[P]{Permission: permission, Bearer: true, API: api}, pgx.TxOptions{},
			func(req RequestContext[S]) struct{} {
				next(req)
				return struct{}{}
			})
	})
}

// BrowserJSONRead is Read answering with JSON instead of HTML. For browser reads whose response is a datastar signal
// patch rather than elements, so it authenticates with the session cookie, not a bearer token.
//
// Every failure answers with a non-2xx JSON error, never HTML or a redirect. These requests run in the background (the
// nav polls one on an interval), and datastar patches any 200 text/html response into the page, so an HTML error page
// or a followed login redirect would replace whatever the user is working on. The next page load or write sends an
// expired session to the login page, this only has to fail quietly.
func (c Reads[S, P]) BrowserJSONRead(next ApiReadHandlerFunc[S]) http.HandlerFunc {
	return c.jsonRead(false, next)
}

// JSONRead reads JSON for the API, or a browser, signed in with a bearer token or the session cookie
func (c Reads[S, P]) JSONRead(next ApiReadHandlerFunc[S]) http.HandlerFunc {
	return c.jsonRead(true, next)
}

func (c Reads[S, P]) jsonRead(bearer bool, next ApiReadHandlerFunc[S]) http.HandlerFunc {
	return c.Recoverer(true, func(w http.ResponseWriter, r *http.Request) {
		result, err := readCore(c, w, r, ReadAuth[P]{Permission: c.AllUsers, Bearer: bearer, API: true}, pgx.TxOptions{}, next)
		if err == nil {
			WriteJSON(w, result.JSON)
		}
	})
}
