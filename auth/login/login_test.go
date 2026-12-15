package login

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/factorialhq/factor/auth"
	"github.com/factorialhq/factor/auth/idp"
	"github.com/factorialhq/factor/psql"
	"github.com/factorialhq/factor/server"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var sessions = Sessions{LoginPath: "/login"}

func setCookie(t *testing.T, w *httptest.ResponseRecorder, name string) *http.Cookie {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("expected a %s cookie in the response", name)
	return nil
}

// loginError is the Error a failed sign-in's redirect carries to the sign-in page.
func loginError(t *testing.T, w *httptest.ResponseRecorder) Error {
	t.Helper()
	if location := w.Header().Get("Location"); w.Code != http.StatusSeeOther || !strings.HasPrefix(location, "/login") {
		t.Fatalf("expected a 303 to the sign-in page, got %d to %q", w.Code, location)
	}
	c := setCookie(t, w, ERROR_COOKIE)
	if c.Path != "/login" || !c.HttpOnly || c.MaxAge <= 0 || !c.Secure {
		t.Fatalf("expected a short-lived secure HttpOnly cookie on /login, got %+v", c)
	}
	r := httptest.NewRequest(http.MethodGet, "/login", nil)
	r.AddCookie(c)
	page := httptest.NewRecorder()
	e, ok := sessions.TakeError(page, r)
	if !ok {
		t.Fatalf("expected a readable error cookie, got %q", c.Value)
	}
	if cleared := setCookie(t, page, ERROR_COOKIE); cleared.MaxAge >= 0 {
		t.Fatalf("expected the sign-in page to clear %s", ERROR_COOKIE)
	}
	return e
}

func TestOidcStartStateCookieIsShortLived(t *testing.T) {
	t.Parallel()
	w := httptest.NewRecorder()
	(&OIDC{idp: idp.New("")}).Start(w, httptest.NewRequest(http.MethodGet, "/oidc/google/login", nil))
	c := setCookie(t, w, OAUTH_STATE_COOKIE)
	if c.Value == "" || time.Until(c.Expires) > OAUTH_STATE_TTL {
		t.Fatalf("expected a state expiring within %s, got %q expiring %s", OAUTH_STATE_TTL, c.Value, c.Expires)
	}
}

// Google always shows its account chooser, so someone refused can pick another account; other providers get no prompt
func TestOidcStartAccountChooser(t *testing.T) {
	t.Parallel()
	for issuer, want := range map[string]bool{idp.GOOGLE_ISSUER: true, "https://integrator-7158281.okta.com": false} {
		w := httptest.NewRecorder()
		(&OIDC{idp: idp.New(issuer)}).Start(w, httptest.NewRequest(http.MethodGet, "/oidc/login", nil))
		location := w.Header().Get("Location")
		if got := strings.Contains(location, "prompt=select_account"); got != want {
			t.Fatalf("%s: expected prompt=select_account %v, got %s", issuer, want, location)
		}
	}
}

// where the sign-in was headed survives the trip to the provider, as long as it's on this origin
func TestOidcStartRemembersNext(t *testing.T) {
	t.Parallel()
	for next, want := range map[string]string{"/projects/x?q=1": "/projects/x?q=1", "https://evil.example/": "", "//evil.example": ""} {
		w := httptest.NewRecorder()
		(&OIDC{idp: idp.New("")}).Start(w, httptest.NewRequest(http.MethodGet, URL("/oidc/login", next), nil))
		c := setCookie(t, w, POST_LOGIN_REDIRECT_COOKIE)
		r := httptest.NewRequest(http.MethodGet, "/oidc/callback", nil)
		if c.MaxAge >= 0 {
			r.AddCookie(c)
		}
		if got := PostLoginTarget(r); got != want {
			t.Fatalf("%s: expected %q, got %q", next, want, got)
		}
	}
}

func TestOidcCallbackClearsStateCookie(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest(http.MethodGet, "/oidc/google/callback?state=other&code=x", nil)
	r.AddCookie(&http.Cookie{Name: OAUTH_STATE_COOKIE, Value: "state"})
	w := httptest.NewRecorder()
	(&OIDC{failures: Failures{Sessions: sessions}}).Callback(w, r)
	if e := loginError(t, w); e.Kind != ERROR_EXPIRED {
		t.Fatalf("expected %s, got %+v", ERROR_EXPIRED, e)
	}
	if c := setCookie(t, w, OAUTH_STATE_COOKIE); c.Value != "" || c.MaxAge >= 0 {
		t.Fatalf("expected the state cookie cleared, got %q max-age %d", c.Value, c.MaxAge)
	}
}

// the user cancelled at the provider: say so instead of failing the code exchange, and record why
func TestOidcCallbackProviderError(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest(http.MethodGet, "/oidc/google/callback?state=state&error=access_denied", nil)
	r.AddCookie(&http.Cookie{Name: OAUTH_STATE_COOKIE, Value: "state"})
	w := httptest.NewRecorder()
	var recorded []Failure
	record := func(_ context.Context, f Failure) { recorded = append(recorded, f) }
	(&OIDC{failures: Failures{Sessions: sessions, Provider: "Google", Record: record}}).Callback(w, r)
	if e := loginError(t, w); e.Kind != ERROR_FAILED || e.Provider != "Google" {
		t.Fatalf("expected Google's sign-in failed, got %+v", e)
	}
	if len(recorded) != 1 || recorded[0].Reason != REASON_PROVIDER_ERROR || !strings.Contains(recorded[0].Err.Error(), "access_denied") {
		t.Fatalf("expected one %s failure recorded, got %+v", REASON_PROVIDER_ERROR, recorded)
	}
}

// a failed sign-in's page keeps where it was headed, so the retry still goes there
func TestOidcCallbackFailureKeepsNext(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest(http.MethodGet, "/oidc/google/callback?state=state&error=access_denied", nil)
	r.AddCookie(&http.Cookie{Name: OAUTH_STATE_COOKIE, Value: "state"})
	r.AddCookie(&http.Cookie{Name: POST_LOGIN_REDIRECT_COOKIE, Value: base64.RawURLEncoding.EncodeToString([]byte("/projects/x"))})
	w := httptest.NewRecorder()
	(&OIDC{failures: Failures{Sessions: sessions, Provider: "Google", Next: PostLoginTarget}}).Callback(w, r)
	if got, want := w.Header().Get("Location"), URL("/login", "/projects/x"); got != want {
		t.Fatalf("expected a redirect to %s, got %s", want, got)
	}
}

// Start's refusals name the email for the sign-in page; anything else is ours
func TestSessionFailed(t *testing.T) {
	t.Parallel()
	cases := []struct {
		err          error
		kind, reason string
	}{
		{auth.ErrNoUserWithEmail, ERROR_REFUSED, REASON_NO_USER},
		{auth.ErrUserInactive, ERROR_REFUSED, REASON_INACTIVE},
		{ErrEmailBlocked, ERROR_REFUSED, REASON_BLOCKED_DOMAIN},
		{errors.New("connection refused"), ERROR_FAILED, REASON_INTERNAL},
	}
	for _, c := range cases {
		var recorded Failure
		failures := Failures{Sessions: sessions, Provider: "Google", Record: func(_ context.Context, f Failure) { recorded = f }}
		w := httptest.NewRecorder()
		failures.SessionFailed(w, httptest.NewRequest(http.MethodGet, "/oidc/google/callback", nil), "bob@x.com", c.err)
		if e := loginError(t, w); e != (Error{Kind: c.kind, Provider: "Google", Email: "bob@x.com"}) || recorded.Reason != c.reason {
			t.Fatalf("%v: expected %s for %s, got %+v for %s", c.err, c.kind, c.reason, e, recorded.Reason)
		}
	}
}

// the sign-in page says only what it builds itself: a cookie it can't read, or one naming a provider that isn't
// configured or an email that can't be one, says nothing
func TestErrorRejectsForgeries(t *testing.T) {
	t.Parallel()
	providers := server.Config{Oidc: []server.OidcProvider{{ProviderName: "Google"}}, Saml: []server.SamlProvider{{ProviderName: "Okta"}}}
	refused := func(provider string, email string) string { return "refused " + provider + " " + email }
	encode := func(e Error) string {
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		return base64.RawURLEncoding.EncodeToString(b)
	}
	for name, c := range map[string]struct{ value, want string }{
		"garbage":        {"!!not base64", ""},
		"not json":       {base64.RawURLEncoding.EncodeToString([]byte("Call 555-0100")), ""},
		"unknown kind":   {encode(Error{Kind: "Call 555-0100"}), ""},
		"other provider": {encode(Error{Kind: ERROR_REFUSED, Provider: "Your bank", Email: "bob@x.com"}), ""},
		"not an email":   {encode(Error{Kind: ERROR_REFUSED, Provider: "Google", Email: "bob@x.com. Call 555-0100"}), ""},
		"oidc refused":   {encode(Error{Kind: ERROR_REFUSED, Provider: "Google", Email: "bob@x.com"}), "refused Google bob@x.com"},
		"saml refused":   {encode(Error{Kind: ERROR_REFUSED, Provider: "Okta"}), "refused Okta "},
		"expired":        {encode(Error{Kind: ERROR_EXPIRED}), MESSAGE_EXPIRED},
	} {
		r := httptest.NewRequest(http.MethodGet, "/login", nil)
		r.AddCookie(&http.Cookie{Name: ERROR_COOKIE, Value: c.value})
		e, _ := sessions.TakeError(httptest.NewRecorder(), r)
		if got := e.Message(providers, refused); got != c.want {
			t.Fatalf("%s: expected %q, got %q", name, c.want, got)
		}
	}
}

// fetch follows a 302 and Datastar patches the login page into the current one, so Datastar
// requests navigate the whole page with a script instead, which Datastar never retries.
func TestRedirectToLoginNavigatesDatastarRequests(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest(http.MethodPost, "/subs/procedures/x", nil)
	r.Header.Set("Datastar-Request", "true")
	w := httptest.NewRecorder()
	RedirectToLogin(w, r, "/login")
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "text/javascript" {
		t.Fatalf("expected a 200 script, got %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	if body := w.Body.String(); !strings.Contains(body, `"/login" + '?next='`) {
		t.Fatalf("expected a login navigation with next, got %q", body)
	}
}

func TestRedirectToLoginKeeps302ForPageLoads(t *testing.T) {
	t.Parallel()
	w := httptest.NewRecorder()
	RedirectToLogin(w, httptest.NewRequest(http.MethodGet, "/procedures/x?q=1", nil), "/login")
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/login?next=%2Fprocedures%2Fx%3Fq%3D1" {
		t.Fatalf("expected 302 to login with next, got %d %q", w.Code, w.Header().Get("Location"))
	}
	w = httptest.NewRecorder()
	RedirectToLogin(w, httptest.NewRequest(http.MethodPost, "/procedures/x", nil), "/login")
	if w.Header().Get("Location") != "/login" {
		t.Fatalf("expected a write to go to the plain sign-in page, got %q", w.Header().Get("Location"))
	}
}

func TestNextIsSameOriginOnly(t *testing.T) {
	t.Parallel()
	for next, want := range map[string]string{
		"/projects/x?q=1":       "/projects/x?q=1",
		"https://evil.example/": "",
		"//evil.example":        "",
		`/\evil.example`:        "",
		"projects":              "",
	} {
		if got := Next(httptest.NewRequest(http.MethodGet, URL("/login", next), nil)); got != want {
			t.Fatalf("%q: expected %q, got %q", next, want, got)
		}
	}
}

// a dev server on plain http can't keep a Secure cookie
func TestSessionCookieSecureOutsideLocalDev(t *testing.T) {
	t.Parallel()
	for _, localDev := range []bool{false, true} {
		w := httptest.NewRecorder()
		Sessions{LocalDev: localDev}.SetSessionCookie(w, "key")
		c := setCookie(t, w, SESSION_COOKIE)
		if c.Secure == localDev || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || time.Until(c.Expires) < 300*24*time.Hour {
			t.Fatalf("local dev %v: got %+v", localDev, c)
		}
	}
}

// fakeStore keeps login sessions in memory: key to email.
type fakeStore struct {
	auth.Store
	sessions map[string]string
	timeout  time.Duration
}

func (s *fakeStore) LoginSessionCreate(_ psql.Session, key string, email string, timeout time.Duration) (auth.User, error) {
	s.sessions[key], s.timeout = email, timeout
	return auth.User{Email: email}, nil
}

func (s *fakeStore) LoginSessionDelete(_ psql.Session, key string) error {
	delete(s.sessions, key)
	return nil
}

// logging in again ends this browser's last session; a blocked email never gets one
func TestReplace(t *testing.T) {
	t.Parallel()
	store := &fakeStore{sessions: map[string]string{"old": "bob@x.com", "other": "bob@x.com"}}
	s := Sessions{Store: store, Timeout: time.Hour, Blocked: func(email string) bool { return strings.HasSuffix(email, "@blocked.com") }}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: SESSION_COOKIE, Value: "old"})
	if err := s.Replace(nil, r, "new", "bob@x.com"); err != nil {
		t.Fatal(err)
	}
	if _, old := store.sessions["old"]; old || store.sessions["new"] != "bob@x.com" || store.sessions["other"] == "" || store.timeout != time.Hour {
		t.Fatalf("expected old replaced by new for an hour, other kept, got %v for %s", store.sessions, store.timeout)
	}
	if err := s.Replace(nil, r, "blocked", "eve@blocked.com"); !errors.Is(err, ErrEmailBlocked) || store.sessions["blocked"] != "" {
		t.Fatalf("expected ErrEmailBlocked and no session, got %v", err)
	}
}

// with no session cookie there's nothing to end server side: clear the cookie and go to the sign-in page
func TestLogoutWithoutSession(t *testing.T) {
	t.Parallel()
	w := httptest.NewRecorder()
	sessions.Logout(w, httptest.NewRequest(http.MethodPost, "/logout", nil))
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Fatalf("expected a 303 to the sign-in page, got %d %q", w.Code, w.Header().Get("Location"))
	}
	if c := setCookie(t, w, SESSION_COOKIE); c.MaxAge >= 0 || c.Value != "" {
		t.Fatalf("expected the session cookie cleared, got %+v", c)
	}
}
