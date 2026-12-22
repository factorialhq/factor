package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/factorialhq/factor/auth"
	"github.com/factorialhq/factor/auth/login"
	"github.com/factorialhq/factor/errs"
	"github.com/factorialhq/factor/web"
	"scaffold/internal/model"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

/*
The API, under API_PREFIX: routes internal/api describes, mounted by the registerApi it generates (registers.go, `go
run ./cmd/routegen`), each a pkg/web standard handler over a data function (notes_api.go). It's for programs, such as
cmd/scaffoldctl: a request signs in with an API key as its bearer token, never the session cookie, so another site can't
call it in a signed-in browser's name.

A key is a user's in one org (schema/app/memberships.sql): it signs in as them, there, with their role there, and goes
when they leave. Row level security only finds a key once the transaction's org is set, so the token names its org:
API_KEY_PREFIX, the org's id, an underscore, then the secret (NewApiKey).
*/

const (
	API_PREFIX = model.API_PREFIX
	// API_KEY_PREFIX starts every API key's token
	API_KEY_PREFIX = "sc_"
	// API_BODY_MAX bounds an API request's body, in bytes
	API_BODY_MAX = 4 << 20
	// API_BODY_TIMEOUT is how long an API request's body may take to arrive
	API_BODY_TIMEOUT = 30 * time.Second
)

// NewApiKey adds the session's user a key in its org, described by description, and returns its token: shown once, as
// only its hash is stored. The user must be a member there: without an org it's an errs.ValidationError.
func NewApiKey(s Session, description string) (string, error) {
	if s.User.Id == uuid.Nil || s.OrgId == uuid.Nil {
		return "", errs.NewValidationError("You need to be in an org to make an API key.")
	}
	token, err := auth.NewApiKeyToken(API_KEY_PREFIX + s.OrgId.String() + "_")
	if err != nil {
		return "", err
	}
	_, err = auth.PostgresAccess{}.UserApiKeysCreate(s, []auth.UserApiKeyCreate{{UserId: s.User.Id, Token: token, Description: description}})
	return token, err
}

// apiKeyOrg is the org token names, false when it's no token NewApiKey made
func apiKeyOrg(token string) (uuid.UUID, bool) {
	rest, ok := strings.CutPrefix(token, API_KEY_PREFIX)
	if !ok || len(rest) < 37 || rest[36] != '_' {
		return uuid.Nil, false
	}
	org, err := uuid.Parse(rest[:36])
	return org, err == nil && org != uuid.Nil
}

// resolveApiKey puts the scope of the request's bearer API key in its context: its user, in its org. None when the
// request has no valid key, which the API's middlewares refuse.
func (a *App) resolveApiKey(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := login.Credentials{}.Bearer(r)
		org, ok := apiKeyOrg(token)
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		scope, err := Tx(WithScope(r.Context(), OrgScope{OrgId: org}), a.Pool, true, func(s Session) (OrgScope, error) {
			return apiKeyScope(s, token)
		})
		if err != nil {
			log.Printf("reading the API key's user: %v", err)
			a.writeError(w, r, true, http.StatusInternalServerError, "Something went wrong, please try again")
			return
		}
		next.ServeHTTP(w, r.WithContext(WithScope(r.Context(), scope)))
	})
}

// apiKeyScope is the scope token signs in as, in s's org: the zero OrgScope when it's no valid key there, or its user is
// inactive. It records the key's use, so s's transaction must commit.
func apiKeyScope(s Session, token string) (OrgScope, error) {
	holder, err := auth.PostgresAccess{}.UserApiKeySignIn(s, token)
	if errors.Is(err, auth.ErrApiKeyNotFound) {
		return OrgScope{}, nil
	}
	if err != nil {
		return OrgScope{}, err
	}
	users, err := auth.Postgres{}.UsersGet(s, []uuid.UUID{holder.UserId})
	if err != nil || len(users) != 1 {
		return OrgScope{}, errors.Join(err, errors.New("an API key's user is missing"))
	}
	return OrgScope{User: users[0], OrgId: s.OrgId}, nil
}

// mountApi mounts the API's routes, signed in by API key alone
func (a *App) mountApi(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(a.resolveApiKey, a.readBody(API_BODY_MAX, API_BODY_TIMEOUT))
		registerApi(r, a)
	})
}

/*
readBody reads a signed in request's body into memory, at most max bytes within timeout, or refuses it. The standard
handlers read it inside their transaction, where a client sending it slowly would hold one of the pool's connections. A
request no key signed in is refused without reading it.
*/
func (a *App) readBody(max int64, timeout time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, max)
			if ScopeFrom(r.Context()).User.Id == uuid.Nil {
				next.ServeHTTP(w, r)
				return
			}
			// a test's recorder has no deadline to set
			conn := http.NewResponseController(w)
			if err := conn.SetReadDeadline(time.Now().Add(timeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
				log.Printf("setting a request body's deadline: %v", err)
				a.writeError(w, r, true, http.StatusInternalServerError, "Something went wrong, please try again")
				return
			}
			body, err := io.ReadAll(r.Body)
			switch {
			case errors.Is(err, os.ErrDeadlineExceeded):
				a.writeError(w, r, true, http.StatusRequestTimeout, "The request body took too long to arrive")
				return
			case err != nil:
				a.writeError(w, r, true, http.StatusBadRequest, "Invalid request body: "+err.Error())
				return
			}
			// the deadline was the body's: left on, it would cancel a request still being answered
			_ = conn.SetReadDeadline(time.Time{})
			r.Body = io.NopCloser(bytes.NewReader(body))
			next.ServeHTTP(w, r)
		})
	}
}

/*
apiRead is an API read needing permission, answered with JSON. It relies on pkg/web's internals: JSONRead takes no
permission, and asks for AllUsers (meant as the one every signed-in user has), so a copy of the pages' reads with
AllUsers set to permission makes JSONRead ask for that. If JSONRead stops asking for AllUsers, this checks nothing.
*/
func (a *App) apiRead(permission Permission, next web.ApiReadHandlerFunc[Session]) http.HandlerFunc {
	reads := a.reads
	reads.AllUsers = permission
	return reads.JSONRead(next)
}

// apiWrite is an API write needing permission, in a transaction committed once next answers, answered with JSON
func (a *App) apiWrite(permission Permission, next web.ApiWriteHandlerFunc[Session]) http.HandlerFunc {
	return a.apiWrites.JSONWrite(permission, next)
}

// newApiWrites is the API's pkg/web write middlewares, checking permissions as the pages do (refusalFor)
func (a *App) newApiWrites() web.Writes[Session, Permission, struct{}] {
	return web.Writes[Session, Permission, struct{}]{
		LocalDev: a.Cfg.LocalDev,
		RunWrite: func(ctx context.Context, dryRun bool, write func(session *Session) error) error {
			var writeErr error
			_, err := Tx(ctx, a.Pool, !dryRun, func(s Session) (struct{}, error) {
				writeErr = write(&s)
				return struct{}{}, writeErr
			})
			// the write's own error, a refusal, rolled it back; any other is the transaction failing, a 500
			if err != nil && writeErr == nil {
				errs.AssertErrInternal(err, "writing")
			}
			return err
		},
		Authorize: func(s *Session, req *web.RequestContext[Session], auth web.WriteAuth[Permission]) (bool, func()) {
			refuse, err := a.refusalFor(*s, auth.Permission, auth.API, false)
			errs.AssertErrInternal(err, "checking a permission")
			if refuse == nil {
				return true, nil
			}
			return false, func() { refuse(req.ResponseWriter, req.Request) }
		},
		Actor:      func(Session) struct{} { return struct{}{} },
		Recoverer:  a.reads.Recoverer,
		WriteError: a.writeError,
		Refusal:    func(error) (string, bool) { return "", false },
	}
}
