package login

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/factorialhq/factor/auth"
	"github.com/factorialhq/factor/server"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
)

const (
	MESSAGE_EXPIRED = "Sign-in expired. Try again."
	MESSAGE_FAILED  = "Sign-in failed. Try again."
)

// What the sign-in page tells whoever's sign-in failed, Error.Kind.
const (
	ERROR_EXPIRED = "expired"
	ERROR_FAILED  = "failed"
	ERROR_REFUSED = "refused"
)

// Why a sign-in failed, Failure.Reason. Failure.Err says exactly what went wrong.
const (
	REASON_NO_USER  = "NO_USER"
	REASON_INACTIVE = "INACTIVE"
	// the provider vouched for no email we trust: unverified, or not one it's authoritative for (idp.Provider)
	REASON_UNTRUSTED_EMAIL = "UNTRUSTED_EMAIL"
	// Sessions.Blocked refused the email
	REASON_BLOCKED_DOMAIN = "BLOCKED_DOMAIN"
	// a SAML assertion without the configured email attribute
	REASON_NO_EMAIL = "NO_EMAIL"
	// the token or assertion failed its signature, audience or time check, or couldn't be read
	REASON_VERIFY_FAILED = "VERIFY_FAILED"
	// the OIDC callback's state matched no cookie: a reloaded callback, a sign-in that outlived OAUTH_STATE_TTL, or
	// a browser that dropped the cookie
	REASON_STATE_MISMATCH = "STATE_MISMATCH"
	// the provider sent the user back with an error, often a cancel
	REASON_PROVIDER_ERROR = "PROVIDER_ERROR"
	// ours, or the code exchange with the provider: a misconfigured client, a database error
	REASON_INTERNAL = "INTERNAL"
)

// ERROR_COOKIE carries a failed sign-in's Error to the sign-in page it's redirected to, read once. A redirect, not
// the page itself: a reload of the callback would run it again and say the sign-in expired.
const ERROR_COOKIE = "login_error"

// ERROR_TTL only has to outlive the redirect.
const ERROR_TTL = time.Minute

// Error is what the sign-in page's message is built from, never the message itself: a cookie planted from a sibling
// subdomain mustn't put words of its own on the sign-in page.
type Error struct {
	Kind     string `json:"kind"`
	Provider string `json:"provider,omitempty"`
	Email    string `json:"email,omitempty"`
}

// Message is what the sign-in page says for e, "" for a provider that isn't one of providers', an email that can't be
// one, or a kind it doesn't know. refused words a refusal, email "" when the provider sent none.
func (e Error) Message(providers server.Config, refused func(provider string, email string) string) string {
	switch e.Kind {
	case ERROR_EXPIRED:
		return MESSAGE_EXPIRED
	case ERROR_FAILED:
		return MESSAGE_FAILED
	case ERROR_REFUSED:
		configured := slices.ContainsFunc(providers.Oidc, func(p server.OidcProvider) bool { return p.ProviderName == e.Provider }) ||
			slices.ContainsFunc(providers.Saml, func(p server.SamlProvider) bool { return p.ProviderName == e.Provider })
		if !configured || len(e.Email) > 320 || strings.IndexFunc(e.Email, unicode.IsSpace) >= 0 {
			return ""
		}
		return refused(e.Provider, e.Email)
	}
	return ""
}

// SetError leaves e for the sign-in page.
func (s Sessions) SetError(w http.ResponseWriter, e Error) {
	value, err := json.Marshal(e)
	if err != nil {
		panic(err) // three strings always encode
	}
	// Lax, not Strict: a SAML sign-in is a cross-site POST, and Strict wouldn't send it on the redirect after
	c := s.cookie(ERROR_COOKIE, base64.RawURLEncoding.EncodeToString(value), s.LoginPath)
	c.MaxAge = int(ERROR_TTL.Seconds())
	http.SetCookie(w, c)
}

// TakeError is what the last failed sign-in left for the sign-in page, ok false for nothing it can read, and clears
// it so a reload shows a clean page.
func (s Sessions) TakeError(w http.ResponseWriter, r *http.Request) (e Error, ok bool) {
	cookie, err := r.Cookie(ERROR_COOKIE)
	if err != nil {
		return Error{}, false
	}
	s.clearCookie(w, ERROR_COOKIE, s.LoginPath)
	decoded, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil {
		return Error{}, false
	}
	if err := json.Unmarshal(decoded, &e); err != nil {
		return Error{}, false
	}
	return e, true
}

// Failure is one failed sign-in, for the app to record.
type Failure struct {
	// Email is the one the provider sent, "" for none
	Email    string
	Provider string
	// Reason is a REASON_
	Reason string
	Err    error
}

// Failures is one provider's failed sign-ins: each is logged, handed to Record, and sent to the sign-in page.
type Failures struct {
	Sessions Sessions
	Provider string
	// Next is where the failed sign-in was headed, so a retry from the sign-in page still goes there. nil for none.
	Next func(r *http.Request) string
	// Record keeps f where the app wants it (Factorial: failed_logins, for "why can't X sign in"), in a transaction of
	// its own: by now the sign-in's has rolled back. nil records nothing.
	Record func(ctx context.Context, f Failure)
}

// Fail redirects a failed sign-in to the sign-in page, which tells them kind (an ERROR_), after recording and
// logging why: reason, err and the email when there is one.
func (f Failures) Fail(w http.ResponseWriter, r *http.Request, email string, reason string, err error, kind string) {
	// %q: err can carry what the provider sent (error_description), which mustn't forge log lines
	log.Printf("%s login failed for %q (%s): %q", f.Provider, email, reason, err)
	if f.Record != nil {
		f.Record(r.Context(), Failure{Email: email, Provider: f.Provider, Reason: reason, Err: err})
	}
	next := ""
	if f.Next != nil {
		next = f.Next(r)
	}
	f.Sessions.SetError(w, Error{Kind: kind, Provider: f.Provider, Email: email})
	// 303: SAML's callback is a POST, and the sign-in page a GET
	http.Redirect(w, r, URL(f.Sessions.LoginPath, next), http.StatusSeeOther)
}

// Refused is Fail for an email that may not sign in.
func (f Failures) Refused(w http.ResponseWriter, r *http.Request, email string, reason string, err error) {
	f.Fail(w, r, email, reason, err, ERROR_REFUSED)
}

// SessionFailed is Fail for Sessions.Start's or Replace's err: a refusal when the email may not sign in, else ours.
func (f Failures) SessionFailed(w http.ResponseWriter, r *http.Request, email string, err error) {
	switch {
	case errors.Is(err, auth.ErrNoUserWithEmail):
		f.Refused(w, r, email, REASON_NO_USER, err)
	case errors.Is(err, auth.ErrUserInactive):
		f.Refused(w, r, email, REASON_INACTIVE, err)
	case errors.Is(err, ErrEmailBlocked):
		f.Refused(w, r, email, REASON_BLOCKED_DOMAIN, err)
	default:
		f.Fail(w, r, email, REASON_INTERNAL, err, ERROR_FAILED)
	}
}
