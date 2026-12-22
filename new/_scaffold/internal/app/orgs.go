package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/factorialhq/factor/auth"
	"github.com/factorialhq/factor/auth/login"
	"github.com/factorialhq/factor/errs"
	"github.com/factorialhq/factor/pgtx"
	"github.com/factorialhq/factor/web"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	. "maragu.dev/gomponents"
)

/*
An org is a tenant. Every org-owned table has an org_id, defaulting to the transaction's org, and a row level security
policy comparing it with current_org_id(), the transaction's app.org_id setting (schema/app/notes.sql is the example).
The pool's connections switch to migrations.APP_ROLE, which the policies hold to them. A request's scope, its user and
org, goes from the login session into its context (resolveScope), and from there into each of its transactions
(NewSession): a transaction without an org sees and writes no org's rows.

Users, login sessions and magic links are global, as sign-in finds them before an org is known; one email is one user,
who belongs to orgs through memberships, with a role in each (Session.Can). So pkg/auth's sign-in works as is, but not
everything in its AccessStore: user_roles is gone (UserRoles*, UserHasPermission, UserPermissions, HeldPermissionsFrom),
permission names repeat per org (use EnsurePermissions, not PermissionsEnsure or SeedPermissions), and a bearer API key
is only found once the request's org is set.
*/

// Permissions a role can hold, besides Public and SignedIn: each org gets a permissions row for each (EnsurePermissions)
const (
	NotesRead Permission = "notes.read"
	// NotesWrite adds, edits and deletes notes. Permissions are flat, so a role that writes should also hold NotesRead:
	// a saved form goes back to the list, which needs it. Without it, a role still sees a note it has the link to, on
	// the page that edits it.
	NotesWrite Permission = "notes.write"
	// FilesRead downloads the org's files, FilesWrite uploads them (files.go)
	FilesRead  Permission = "files.read"
	FilesWrite Permission = "files.write"
)

// PERMISSIONS are every permission an org's roles can hold
var PERMISSIONS = []Permission{NotesRead, NotesWrite, FilesRead, FilesWrite}

// OrgScope is who a transaction works as, and in which org. A zero OrgId is none: the user has no membership.
type OrgScope struct {
	User  auth.User
	OrgId uuid.UUID
}

type scopeKey struct{}

// WithScope is ctx carrying scope, which the transactions NewSession starts on it work in
func WithScope(ctx context.Context, scope OrgScope) context.Context {
	return context.WithValue(ctx, scopeKey{}, scope)
}

// ScopeFrom is ctx's scope, the zero OrgScope when it has none
func ScopeFrom(ctx context.Context) OrgScope {
	scope, _ := ctx.Value(scopeKey{}).(OrgScope)
	return scope
}

/*
NewSession is a Session on tx in ctx's scope: it sets the transaction's app.user_id and app.org_id, local to it, which
row level security reads. Every transaction the app starts on org-owned tables gets its session here, through Tx or
web.Reads; pkg/auth/login's own transactions skip it, as they touch only the global users, login_sessions and
magic_links. pgtx's Acquired hook can't do it, as it runs before BEGIN, where SET LOCAL does nothing. It panics when
setting fails, as web.Reads' NewSession returns no error; Tx returns it instead.
*/
func NewSession(ctx context.Context, tx pgx.Tx) Session {
	s, err := newSession(ctx, tx)
	errs.AssertErrInternal(err, "setting the transaction's org")
	return s
}

func newSession(ctx context.Context, tx pgx.Tx) (Session, error) {
	scope := ScopeFrom(ctx)
	if scope.User.Id != uuid.Nil || scope.OrgId != uuid.Nil {
		_, err := tx.Exec(ctx, "select set_config('app.user_id', $1, true), set_config('app.org_id', $2, true)",
			idSetting(scope.User.Id), idSetting(scope.OrgId))
		if err != nil {
			return Session{}, err
		}
	}
	return Session{ctx: ctx, tx: tx, User: scope.User, OrgId: scope.OrgId}, nil
}

// idSetting is id as current_org_id() and current_app_user_id() read it: "" for none
func idSetting(id uuid.UUID) string {
	if id == uuid.Nil {
		return ""
	}
	return id.String()
}

// Tx runs fn in a transaction on pool, in ctx's scope, and commits it if commit is set and fn returns no error
func Tx[T any](ctx context.Context, pool *pgxpool.Pool, commit bool, fn func(Session) (T, error)) (T, error) {
	return pgtx.Run(ctx, pool, commit, func(tx pgx.Tx) (T, error) {
		s, err := newSession(ctx, tx)
		if err != nil {
			var zero T
			return zero, err
		}
		return fn(s)
	})
}

// resolveScope puts the scope of the request's login session in its context, none when it has no live one. Only on
// routes that read one: it queries the database first, which /health and sign-in must answer without.
func (a *App) resolveScope(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := login.SessionKey(r)
		if key == "" {
			next.ServeHTTP(w, r)
			return
		}
		scope, err := Tx(r.Context(), a.Pool, false, func(s Session) (OrgScope, error) {
			return loginSessionScope(s, key)
		})
		if err != nil {
			log.Printf("reading the login session's org: %v", err)
			a.writeError(w, r, false, http.StatusInternalServerError, "Something went wrong, please try again")
			return
		}
		next.ServeHTTP(w, r.WithContext(WithScope(r.Context(), scope)))
	})
}

/*
loginSessionScope is the scope login session key works in: its user, and the org the session picked while they're still
a member there, otherwise their oldest membership's. The zero OrgScope when key logs no one in. It sets the user on s's
transaction, so it can read their memberships across orgs.
*/
func loginSessionScope(s Session, key string) (OrgScope, error) {
	user, err := auth.Postgres{}.LoginSessionUser(s, key)
	if errors.Is(err, auth.ErrLoginSessionNotFound) {
		return OrgScope{}, nil
	}
	if err != nil {
		return OrgScope{}, err
	}
	if _, err := s.tx.Exec(s.ctx, "select set_config('app.user_id', $1, true)", user.Id.String()); err != nil {
		return OrgScope{}, err
	}
	scope := OrgScope{User: user}
	err = s.tx.QueryRow(s.ctx, `select m.org_id from memberships m
		left join login_sessions ls on ls.session_key = $2 and ls.org_id = m.org_id
		where m.user_id = $1
		order by ls.org_id is null, m.created_at, m.org_id
		limit 1`, user.Id, key).Scan(&scope.OrgId)
	if errors.Is(err, pgx.ErrNoRows) {
		return scope, nil
	}
	return scope, err
}

// Can is whether the session's user may do permission in its org: whether the role of their membership there, while
// active, holds it
func (s Session) Can(permission Permission) (bool, error) {
	if s.OrgId == uuid.Nil {
		return false, nil
	}
	var can bool
	err := s.tx.QueryRow(s.ctx, `select exists(select 1 from memberships m
		join roles r on r.id = m.role_id and r.org_id = m.org_id and r.active
		join role_permissions rp on rp.role_id = r.id
		join permissions p on p.id = rp.permission_id
		where m.org_id = current_org_id() and m.user_id = $1 and p.name = $2)`, s.User.Id, string(permission)).Scan(&can)
	return can, err
}

// IsOwner is whether the session's user owns its org: whether their membership there has its OWNER_ROLE, while active
func (s Session) IsOwner() (bool, error) {
	var owner bool
	err := s.tx.QueryRow(s.ctx, `select exists(select 1 from memberships m
		join roles r on r.id = m.role_id and r.org_id = m.org_id and r.active
		where m.org_id = current_org_id() and m.user_id = $1 and r.name = $2)`, s.User.Id, OWNER_ROLE).Scan(&owner)
	return owner, err
}

// EnsurePermissions adds the session's org a permissions row for each of PERMISSIONS that has none, for its roles to
// hold. pkg/auth's PermissionsEnsure can't: names repeat across orgs, so its on conflict (name) matches no constraint.
// Sign-up calls it, for a new org: SyncOwnerPermissions gives the others a permission added to PERMISSIONS later.
func EnsurePermissions(s Session) error {
	names := make([]string, len(PERMISSIONS))
	for i, permission := range PERMISSIONS {
		names[i] = string(permission)
	}
	_, err := s.tx.Exec(s.ctx, `insert into permissions(name) select unnest($1::text[])
		on conflict (org_id, name) do nothing`, names)
	return err
}

/*
SyncOwnerPermissions gives every org a permissions row for each of PERMISSIONS, and its OWNER_ROLE all of them. Signing
up does so for a new org; this is for the orgs made before a permission was added to PERMISSIONS, whose owners would be
refused it. It runs at each start, after the migrations and in their transaction: as the tables' owner, whom row level
security lets see every org. Other roles are left as they are.
*/
func SyncOwnerPermissions(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `insert into permissions(org_id, name)
		select orgs.id, permission from orgs cross join unnest($1::text[]) permission
		on conflict (org_id, name) do nothing`, PERMISSIONS); err != nil {
		return fmt.Errorf("adding orgs' permissions: %w", err)
	}
	if _, err := tx.Exec(ctx, `insert into role_permissions(org_id, role_id, permission_id)
		select r.org_id, r.id, p.id from roles r join permissions p on p.org_id = r.org_id
		where r.name = $1 and p.name = any($2::text[])
		on conflict (permission_id, role_id) do nothing`, OWNER_ROLE, PERMISSIONS); err != nil {
		return fmt.Errorf("giving owners their permissions: %w", err)
	}
	return nil
}

// readWith is web.Reads' Read for a page that needs permission, not only a login session. Like Read's, the page is sent
// once its transaction ended, so a slow client holds no connection, and no browser stores it.
func (a *App) readWith(permission Permission, next web.ReadHandlerFunc[Session]) http.HandlerFunc {
	reads := a.reads
	reads.AllUsers = permission
	return reads.Read(next)
}

// renderRead is a read's output rendering n
func renderRead(n Node) web.ReadHandlerOutput {
	var b strings.Builder
	errs.AssertErrInternalNoMsg(n.Render(&b))
	return web.ReadHandlerOutput{HTML: b.String()}
}

// errNotFound is a page or write whose record isn't there, or is another org's, which row level security hides alike. A
// read panics with it and a write returns it: either is answered 404 (MESSAGE_NOT_FOUND).
var errNotFound = errors.New("not found")

const MESSAGE_NOT_FOUND = "Not found: it may have been deleted."

// writeOutput is how a write answers once its transaction has ended: a redirect (303) to Redirect, or else Page, with
// Status (200 when 0)
type writeOutput struct {
	Redirect string
	Status   int
	Page     Node
}

// errWriteDenied rolls back a write refused by refusalFor, answered once its transaction has ended
var errWriteDenied = errors.New("write denied")

/*
writeWith is a form post that needs permission, readWith's write. The app's pages post plain forms, so it answers with a
redirect or a page, where pkg/web's Writes answers datastar with SSE. A form posted from another origin, or past maxForm
bytes, is refused before anything else (postedForm). Then next runs in a transaction, which commits unless next returns
an error; errNotFound answers 404, any other error 500. Like readWith's, the answer is sent once the transaction has
ended, so a slow client holds no connection.
*/
func (a *App) writeWith(permission Permission, maxForm int64, next func(req web.RequestContext[Session]) (writeOutput, error)) http.HandlerFunc {
	return a.reads.Recoverer(false, func(w http.ResponseWriter, r *http.Request) {
		if !a.postedForm(w, r, maxForm) {
			return
		}
		var refuse refusal
		out, err := Tx(r.Context(), a.Pool, true, func(s Session) (writeOutput, error) {
			var err error
			if refuse, err = a.refusalFor(s, permission, false, false); err != nil {
				return writeOutput{}, err
			}
			if refuse != nil {
				return writeOutput{}, errWriteDenied
			}
			return next(web.RequestContext[Session]{ResponseWriter: w, Request: r, Ctx: r.Context(), Session: s, LocalDev: a.Cfg.LocalDev})
		})
		switch {
		case refuse != nil:
			refuse(w, r)
		case errors.Is(err, errNotFound):
			a.writeError(w, r, false, http.StatusNotFound, MESSAGE_NOT_FOUND)
		case err != nil:
			errs.AssertErrInternal(err, "writing")
		case out.Redirect != "":
			http.Redirect(w, r, out.Redirect, http.StatusSeeOther)
		default:
			errs.AssertInternal(out.Page != nil, "a write answered with neither a redirect nor a page")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(cmp.Or(out.Status, http.StatusOK))
			errs.Check(out.Page.Render(w))
		}
	})
}
