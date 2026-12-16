/*
Package login is a browser's sign-in on top of auth.Store: the session cookie, starting a login session (replacing the
browser's last one) and logging out, where to go once signed in (same-origin paths only), the cookie a failed sign-in
leaves for the sign-in page, the OIDC flow, and magic links (MagicLinks: request and sign in once; MagicLinkSender: send through mail). The
app keeps its sign-in page, which emails it blocks, where it records failed sign-ins, and its email templates, through
fields and hooks. Also what any request signs in with (Credentials: a bearer API key or the session cookie), the 401
and 403 answers to one that isn't signed in or lacks a permission (Refusals), and the write creating an API key
(CreateApiKey), with the app's error writer and key reveal as hooks.
*/
package login

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"github.com/factorialhq/factor/auth"
	"github.com/factorialhq/factor/errs"
	"github.com/factorialhq/factor/pgtx"
	"github.com/factorialhq/factor/psql"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// SESSION_COOKIE holds a signed-in browser's login session key.
const SESSION_COOKIE = "session_key"

// SESSION_COOKIE_LIFETIME deliberately outlives any login session: expires_at in the database is the real expiry,
// and it slides forward while live pages are open (see live.Sessions), which a cookie set at login can't follow.
const SESSION_COOKIE_LIFETIME = 400 * 24 * time.Hour // browsers cap cookie lifetime at 400 days

// ErrEmailBlocked is a sign-in Sessions.Blocked refused, whatever the provider said.
var ErrEmailBlocked = errors.New("email domain is blocked")

// Sessions starts and ends browsers' login sessions in Store.
type Sessions struct {
	Pool  *pgxpool.Pool
	Store auth.Store
	// Timeout is how long a new login session lasts; it must be positive
	Timeout time.Duration
	// LoginPath is the sign-in page: logout and failed sign-ins land there, and the login-error cookie is scoped to it
	LoginPath string
	// LocalDev sets cookies without Secure, for a dev server on plain http
	LocalDev bool
	// Blocked says whether email may never sign in, whatever the provider said (the app's blocked domains). nil
	// blocks none.
	Blocked func(email string) bool
}

// txSession runs Store's queries in a transaction of the package's own.
type txSession struct {
	ctx context.Context
	tx  pgx.Tx
}

func (s txSession) Context() context.Context { return s.ctx }
func (s txSession) Querier() psql.Querier    { return s.tx }

// NewKey is a random 32 byte token, base64url: session keys, OIDC state, SAML relay state.
func NewKey() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// SessionKey is r's session cookie, "" for none.
func SessionKey(r *http.Request) string {
	cookie, err := r.Cookie(SESSION_COOKIE)
	if err != nil {
		return ""
	}
	return cookie.Value
}

func (s Sessions) cookie(name string, value string, path string) *http.Cookie {
	return &http.Cookie{Name: name, Value: value, Path: path, HttpOnly: true, Secure: !s.LocalDev, SameSite: http.SameSiteLaxMode}
}

// clearCookie expires name, set on path.
func (s Sessions) clearCookie(w http.ResponseWriter, name string, path string) {
	c := s.cookie(name, "", path)
	c.MaxAge = -1
	http.SetCookie(w, c)
}

// SetSessionCookie signs the browser in with key, a session Start or Replace created.
func (s Sessions) SetSessionCookie(w http.ResponseWriter, key string) {
	c := s.cookie(SESSION_COOKIE, key, "/")
	c.Expires = time.Now().Add(SESSION_COOKIE_LIFETIME)
	http.SetCookie(w, c)
}

// Start creates key's login session for email in a transaction of its own, see Replace.
func (s Sessions) Start(ctx context.Context, r *http.Request, key string, email string) error {
	_, err := pgtx.Run(ctx, s.Pool, true, func(tx pgx.Tx) (struct{}, error) {
		return struct{}{}, s.Replace(txSession{ctx, tx}, r, key, email)
	})
	return err
}

// Replace creates key's login session for email in session. It replaces this browser's previous session, if the
// cookie came along (not on a cross-site SAML post), so logging in again doesn't leave the old key valid. Refuses
// an email Blocked says no to with ErrEmailBlocked, one Store can't log in with auth.ErrNoUserWithEmail or
// auth.ErrUserInactive.
func (s Sessions) Replace(session psql.Session, r *http.Request, key string, email string) error {
	if s.Blocked != nil && s.Blocked(email) {
		return ErrEmailBlocked
	}
	if previous := SessionKey(r); previous != "" {
		if err := s.Store.LoginSessionDelete(session, previous); err != nil {
			return err
		}
	}
	_, err := s.Store.LoginSessionCreate(session, key, email, s.Timeout)
	return err
}

// SignedIn says whether r's session cookie is a live login session. A failed lookup is the error, and not signed in.
func (s Sessions) SignedIn(r *http.Request) (bool, error) {
	key := SessionKey(r)
	if key == "" {
		return false, nil
	}
	_, err := pgtx.Run(r.Context(), s.Pool, false, func(tx pgx.Tx) (auth.User, error) {
		return s.Store.LoginSessionUser(txSession{r.Context(), tx}, key)
	})
	if errors.Is(err, auth.ErrLoginSessionNotFound) {
		return false, nil
	}
	return err == nil, err
}

// Logout ends r's login session and clears its cookie, then sends it to the sign-in page. Mount it on POST only: a
// cross-site link or prefetch must not end the session (SameSite=Lax sends the cookie on top-level GETs).
func (s Sessions) Logout(w http.ResponseWriter, r *http.Request) {
	// clearing the cookie alone leaves the session valid server side, so open live pages would keep streaming
	if key := SessionKey(r); key != "" {
		_, err := pgtx.Run(r.Context(), s.Pool, true, func(tx pgx.Tx) (struct{}, error) {
			return struct{}{}, s.Store.LoginSessionDelete(txSession{r.Context(), tx}, key)
		})
		if errs.Check(err) {
			// keep the cookie: clearing it would look like a logout while the session stays valid
			http.Error(w, "Logout failed, please try again", http.StatusInternalServerError)
			return
		}
	}
	s.clearCookie(w, SESSION_COOKIE, "/")
	http.Redirect(w, r, s.LoginPath, http.StatusSeeOther)
}
