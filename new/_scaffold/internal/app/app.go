/*
Package app is the app's HTTP side: its router, the request session the pkg/web middlewares hand handlers, and who a
request signs in as, and in which org (orgs.go: every org-owned table is held to the request's org by row level
security). Routes: /health, sign-in by magic link (login.go, and a local dev sign-in without email), signing up and
sign-in by password (password_login.go), password links that activate accounts and reset passwords (password_links.go),
signing up and in with Google when configured (google_login.go), the signed-in home page, the org's notes (notes.go:
listing, adding, editing and deleting them, the list live in every open page (notes_live.go), and their API for
programs signing in with an API key: api.go), making and revoking those keys (api_keys.go), and uploading and
downloading the org's files (files.go). Expired login sessions, magic links and password links are purged in the
background (purge.go).
*/
package app

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/factorialhq/factor/auth"
	"github.com/factorialhq/factor/auth/login"
	"github.com/factorialhq/factor/errs"
	"github.com/factorialhq/factor/mail"
	"github.com/factorialhq/factor/psql"
	"github.com/factorialhq/factor/storage"
	"github.com/factorialhq/factor/ui"
	"github.com/factorialhq/factor/web"
	"scaffold/internal/config"
	"scaffold/internal/migrations"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	R_HEALTH = "/health"
	R_HOME   = "/"
	R_LOGIN  = "/login"
	R_LOGOUT = "/logout"
	R_NOTES  = "/notes"
	// R_DEV_LOGIN signs in as the bootstrap user, mounted only in local dev on localhost
	R_DEV_LOGIN = "/login/dev"

	// HEALTH_DB_TIMEOUT bounds /health's database ping
	HEALTH_DB_TIMEOUT = 2 * time.Second
)

// Permission is what a route asks of a request: Public lets anyone in, SignedIn needs a login session, and any other, a
// permissions row's name, needs the role of the user's membership in the request's org to hold it (Session.Can)
type Permission string

const (
	Public   Permission = ""
	SignedIn Permission = "signed_in"
)

// Session is a transaction's: its context and transaction (a psql.Session), and its scope (NewSession): who it's
// signed in as, the zero User when nobody, and its org, which row level security keeps it to, uuid.Nil when none
type Session struct {
	ctx   context.Context
	tx    pgx.Tx
	User  auth.User
	OrgId uuid.UUID
}

func (s Session) Context() context.Context { return s.ctx }
func (s Session) Querier() psql.Querier    { return s.tx }

// App is what handlers share
type App struct {
	Cfg    config.Config
	Pool   *pgxpool.Pool
	Mailer mail.Mailer
	// Store keeps the org's files (files.go)
	Store    storage.Store
	sessions login.Sessions
	refusals login.Refusals
	reads    web.Reads[Session, Permission]
	// apiWrites are the API's write middlewares (api.go)
	apiWrites web.Writes[Session, Permission, struct{}]
}

// NewPool connects to cfg's database, each connection's search_path the app's schema
func NewPool(ctx context.Context, cfg config.Config) (*pgxpool.Pool, error) {
	poolConfig, err := pgxpool.ParseConfig(cfg.BootstrapDbUrl)
	if err != nil {
		return nil, err
	}
	poolConfig.ConnConfig.Database = cfg.AppDb
	poolConfig.ConnConfig.RuntimeParams["search_path"] = migrations.SCHEMA
	// whoever the URL signs in as, even the tables' owner or a superuser, row level security holds the app to its org
	poolConfig.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		_, err := conn.Exec(ctx, "set role "+pgx.Identifier{migrations.APP_ROLE}.Sanitize())
		return err
	}
	if cfg.DbPoolMaxConns > 0 {
		poolConfig.MaxConns = int32(cfg.DbPoolMaxConns)
	}
	return pgxpool.NewWithConfig(ctx, poolConfig)
}

/*
Router is the app's routes on pool, sending mail through mailer and keeping files in store. Its live pages' streams and
loops end once stopping closes: close it when the server starts shutting down (http.Server's RegisterOnShutdown), or
every stop waits out the grace for them.
*/
func Router(cfg config.Config, pool *pgxpool.Pool, mailer mail.Mailer, store storage.Store,
	stopping <-chan struct{}) http.Handler {
	a := &App{Cfg: cfg, Pool: pool, Mailer: mailer, Store: store}
	a.sessions = login.Sessions{Pool: pool, Store: auth.Postgres{}, Timeout: cfg.SessionTimeout, LoginPath: R_LOGIN, LocalDev: cfg.LocalDev}
	a.refusals = login.Refusals{LoginPath: R_LOGIN, WriteError: func(w http.ResponseWriter, r *http.Request, api bool, read bool, status int, msg string) {
		a.writeError(w, r, api, status, msg)
	}}
	a.reads = web.Reads[Session, Permission]{
		Pool:       pool,
		LocalDev:   cfg.LocalDev,
		AllUsers:   SignedIn,
		NewSession: NewSession,
		Authorize:  a.authorize,
		Recoverer: func(api bool, next http.HandlerFunc) http.HandlerFunc {
			return errs.Recoverer(func(w http.ResponseWriter, r *http.Request, status int, msg string) {
				a.writeError(w, r, api, status, msg)
			}, func(w http.ResponseWriter, r *http.Request) {
				// a page whose record isn't there: answered here, so it's no logged panic
				defer func() {
					if rvr := recover(); rvr != nil {
						if err, ok := rvr.(error); !ok || !errors.Is(err, errNotFound) {
							panic(rvr)
						}
						a.writeError(w, r, api, http.StatusNotFound, MESSAGE_NOT_FOUND)
					}
				}()
				next(w, r)
			})
		},
		WriteError: a.writeError,
	}
	a.apiWrites = a.newApiWrites()

	liveServer := a.startLive(stopping)

	r := chi.NewRouter()
	r.Use(middleware.Logger)
	r.Get(R_HEALTH, a.health)
	// the pages' stylesheet and scripts, embedded in the binary
	ui.MountAssets(r)
	r.Group(func(r chi.Router) {
		r.Use(a.resolveScope)
		r.Get(R_HOME, a.reads.Read(home))
		a.mountNotes(r)
		a.mountNotesLive(r, liveServer)
		a.mountFiles(r)
		a.mountApiKeys(r)
	})
	a.mountLogin(r)
	a.mountApi(r)
	return r
}

// authorize lets req in when its session cookie signed it in (resolveScope) and, for a permission, its role in the
// request's org holds it, or answers it and returns false
func (a *App) authorize(req *web.RequestContext[Session], need web.ReadAuth[Permission]) bool {
	refuse, err := a.refusalFor(req.Session, need.Permission, need.API, true)
	errs.AssertErrInternal(err, "checking a permission")
	if refuse != nil {
		refuse(req.ResponseWriter, req.Request)
	}
	return refuse == nil
}

// refusal answers a request that may not do what it asked
type refusal func(w http.ResponseWriter, r *http.Request)

/*
refusalFor is nil when s may do permission, otherwise how to refuse it: Public lets anyone, SignedIn anyone signed in, and
any other permission needs their role to hold it (Session.Can). A refusal answers an API client for api, otherwise a
browser, sent on to sign in when signed out; read is whether it refuses a read rather than a write. Reads (authorize) and
writes (writeWith) both check here, so they agree.
*/
func (a *App) refusalFor(s Session, permission Permission, api bool, read bool) (refusal, error) {
	if permission == Public {
		return nil, nil
	}
	if s.User.Id == uuid.Nil {
		if api {
			return a.refusals.ApiInvalidCredentials, nil
		}
		return a.refusals.BrowserInvalidCredentials, nil
	}
	if permission == SignedIn {
		return nil, nil
	}
	can, err := s.Can(permission)
	if err != nil || can {
		return nil, err
	}
	if api {
		return func(w http.ResponseWriter, r *http.Request) {
			a.refusals.ApiInvalidPermissions(w, r, string(permission))
		}, nil
	}
	return func(w http.ResponseWriter, r *http.Request) {
		a.refusals.BrowserInvalidPermissions(w, r, string(permission), read)
	}, nil
}

// writeError answers with status and msg: JSON for api, otherwise a page
func (a *App) writeError(w http.ResponseWriter, r *http.Request, api bool, status int, msg string) {
	if api {
		body, _ := json.Marshal(map[string]string{"error": msg})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(body)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	errs.Check(errorPage(r, msg).Render(w))
}

/*
health is readiness, not liveness: ok once the database answers a ping within HEALTH_DB_TIMEOUT, otherwise 503, so a
load balancer sends nothing to an instance that can't serve. A deploy that restarts on a failing check would restart
this app while its database is down: point such checks at a liveness route.
*/
func (a *App) health(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(r.Context(), HEALTH_DB_TIMEOUT)
	defer cancel()
	if err := a.Pool.Ping(ctx); err != nil {
		log.Printf("health: database ping failed: %v", err)
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("database unavailable"))
		return
	}
	_, _ = w.Write([]byte("ok"))
}
