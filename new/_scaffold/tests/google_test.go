package tests

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/factorialhq/factor/auth"
	"github.com/factorialhq/factor/auth/login"
	"github.com/factorialhq/factor/mail"
	"github.com/factorialhq/factor/pgtx"
	"scaffold/internal/app"

	"github.com/go-jose/go-jose/v4"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const GOOGLE_CLIENT_ID = "scaffold-test-client"

/*
stubIdp stands in for Google: an OIDC provider on a local server, whose token endpoint hands back an ID token, signed
with its own key, for the claims the test issued the code for. Its issuer isn't Google's, so pkg/auth applies its
generic rules (idp_test.go covers Google's): only email_verified false is refused.
*/
type stubIdp struct {
	server *httptest.Server
	key    *rsa.PrivateKey
	mu     sync.Mutex
	codes  map[string]map[string]any
}

func newStubIdp(t *testing.T) *stubIdp {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &stubIdp{key: key, codes: map[string]map[string]any{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{
			"issuer": p.server.URL, "authorization_endpoint": p.server.URL + "/authorize", "token_endpoint": p.server.URL + "/token",
			"jwks_uri": p.server.URL + "/jwks", "id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "stub", Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		claims, ok := p.codes[r.FormValue("code")]
		delete(p.codes, r.FormValue("code"))
		p.mu.Unlock()
		if !ok {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, (&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", "stub"))
		if err != nil {
			t.Error(err)
			return
		}
		payload, _ := json.Marshal(claims)
		signed, err := signer.Sign(payload)
		if err != nil {
			t.Error(err)
			return
		}
		idToken, _ := signed.CompactSerialize()
		writeJSON(w, map[string]any{"access_token": "stub", "token_type": "Bearer", "expires_in": 3600, "id_token": idToken})
	})
	p.server = httptest.NewServer(mux)
	t.Cleanup(p.server.Close)
	return p
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// issue is a code the token endpoint trades for an ID token vouching for email, verified or not
func (p *stubIdp) issue(t *testing.T, email string, verified bool) string {
	t.Helper()
	code, err := login.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.codes[code] = map[string]any{
		"iss": p.server.URL, "aud": GOOGLE_CLIENT_ID, "sub": "sub-" + strings.ToLower(email), "email": email, "email_verified": verified,
		"iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	}
	return code
}

// newGoogleApp is the app's router with Google sign-in on idp, its pool, and a connection as the tables' owner
func newGoogleApp(t *testing.T, issuer string) (http.Handler, *pgxpool.Pool, *pgx.Conn) {
	t.Helper()
	cfg, pool := newDatabase(t)
	cfg.GoogleClientId, cfg.GoogleClientSecret, cfg.GoogleIssuer = GOOGLE_CLIENT_ID, "secret", issuer
	return newRouter(t, cfg, pool, &mail.Fake{}, newStore(t)), pool, ownerConn(t, cfg)
}

// googleSignIn signs b in through idp as email, from path (R_GOOGLE_LOGIN, with next or not), and returns the callback's answer
func googleSignIn(t *testing.T, b *browser, idp *stubIdp, path string, email string, verified bool) *httptest.ResponseRecorder {
	t.Helper()
	start := b.do(http.MethodGet, path, nil)
	authorize, err := url.Parse(start.Header().Get("Location"))
	if start.Code != http.StatusFound || err != nil || !strings.HasPrefix(authorize.String(), idp.server.URL+"/authorize") {
		t.Fatalf("want a redirect to the provider, got %d to %q", start.Code, start.Header().Get("Location"))
	}
	state := authorize.Query().Get("state")
	return b.do(http.MethodGet, app.R_GOOGLE_CALLBACK+"?"+url.Values{"state": {state}, "code": {idp.issue(t, email, verified)}}.Encode(), nil)
}

// without Google's client id and secret, no page offers it and its routes aren't there
func TestGoogleNotConfigured(t *testing.T) {
	t.Parallel()
	handler, _ := newApp(t, nil)
	b := newBrowser(t, handler)
	for _, path := range []string{app.R_LOGIN, app.R_PASSWORD_LOGIN, app.R_SIGNUP} {
		if page := b.do(http.MethodGet, path, nil); page.Code != http.StatusOK || strings.Contains(page.Body.String(), "Google") {
			t.Fatalf("%s: want no Google button, got %d: %s", path, page.Code, page.Body.String())
		}
	}
	expect(t, b.do(http.MethodGet, app.R_GOOGLE_LOGIN, nil), http.StatusNotFound, "", "")
	expect(t, b.do(http.MethodGet, app.R_GOOGLE_CALLBACK, nil), http.StatusNotFound, "", "")
}

// a provider that can't be reached is answered 503, not a crash, and starting the app didn't need it
func TestGoogleUnavailable(t *testing.T) {
	t.Parallel()
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	handler, _, _ := newGoogleApp(t, down.URL)
	b := newBrowser(t, handler)
	expect(t, b.do(http.MethodGet, app.R_LOGIN, nil), http.StatusOK, "", "Sign in with Google")
	expect(t, b.do(http.MethodGet, app.R_GOOGLE_LOGIN, nil), http.StatusServiceUnavailable, "", "isn&#39;t available right now")
}

// requests arriving while the provider is slow to answer share one discovery, and one whose browser left stops waiting
func TestGoogleSlowDiscovery(t *testing.T) {
	t.Parallel()
	idp := newStubIdp(t)
	var discoveries atomic.Int32
	asked, release := make(chan struct{}, 10), make(chan struct{})
	slow := idp.server.Config.Handler
	idp.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/.well-known/") {
			discoveries.Add(1)
			asked <- struct{}{}
			<-release
		}
		slow.ServeHTTP(w, r)
	})
	handler, _, _ := newGoogleApp(t, idp.server.URL)

	const waiting = 5
	codes := make(chan int, waiting)
	for range waiting {
		go func() {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, app.R_GOOGLE_LOGIN, nil))
			codes <- w.Code
		}()
	}
	<-asked

	left, leave := context.WithCancel(context.Background())
	leave()
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequestWithContext(left, http.MethodGet, app.R_GOOGLE_LOGIN, nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("want a request whose browser left answered while discovery hangs, got %d", w.Code)
	}

	close(release)
	for range waiting {
		if code := <-codes; code != http.StatusFound {
			t.Fatalf("want every waiting request sent to the provider, got %d", code)
		}
	}
	if n := discoveries.Load(); n != 1 {
		t.Fatalf("want one discovery for every request, got %d", n)
	}
}

// a first Google sign-in whose email another signup adds at the same moment signs in to the user that one added
func TestGoogleSignupRace(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	idp := newStubIdp(t)
	handler, _, owner := newGoogleApp(t, idp.server.URL)
	b := newBrowser(t, handler)
	other, err := owner.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Rollback(ctx) }()
	if _, err := other.Exec(ctx, "insert into users(email, name) values ('race@gmail.com', 'Race')"); err != nil {
		t.Fatal(err)
	}

	answer := make(chan *httptest.ResponseRecorder, 1)
	go func() { answer <- googleSignIn(t, b, idp, app.R_GOOGLE_LOGIN, "race@gmail.com", true) }()
	// commit once the sign-in found no user and waits on the other's insert
	waitForLock(t, other)
	if err := other.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	expect(t, <-answer, http.StatusFound, app.R_HOME, "")
	if n := count(t, owner, "select count(*) from users where email = 'race@gmail.com' and last_login_at is not null"); n != 1 {
		t.Fatalf("want the other signup's user signed in, got %d", n)
	}
}

/*
the first Google sign-in for an unknown email signs up: an active user, their own org and an owner membership, and
signs in to that org, on to where it was headed. Signing in again, the email's case aside, is the same user and org.
*/
func TestGoogleSignup(t *testing.T) {
	t.Parallel()
	idp := newStubIdp(t)
	handler, _, owner := newGoogleApp(t, idp.server.URL)
	b := newBrowser(t, handler)
	expect(t, b.do(http.MethodGet, app.R_LOGIN, nil), http.StatusOK, "", "Sign in with Google")
	expect(t, b.do(http.MethodGet, app.R_PASSWORD_LOGIN, nil), http.StatusOK, "", "Sign in with Google")
	expect(t, b.do(http.MethodGet, login.URL(app.R_SIGNUP, app.R_NOTES), nil), http.StatusOK, "",
		`<form method="get" action="`+app.R_GOOGLE_LOGIN+`"><input type="hidden" name="next" value="`+app.R_NOTES+`"><button type="submit">Sign up with Google</button>`)

	orgs := count(t, owner, "select count(*) from orgs")
	expect(t, googleSignIn(t, b, idp, login.URL(app.R_GOOGLE_LOGIN, app.R_NOTES), "grace@gmail.com", true), http.StatusFound, app.R_NOTES, "")
	expect(t, b.do(http.MethodGet, app.R_NOTES, nil), http.StatusOK, "", "Notes")
	expect(t, b.do(http.MethodGet, app.R_HOME, nil), http.StatusOK, "", "In "+app.PERSONAL_ORG_NAME)

	var active bool
	var role string
	err := owner.QueryRow(context.Background(), `select u.active, r.name from users u
		join memberships m on m.user_id = u.id
		join roles r on r.id = m.role_id and r.org_id = m.org_id
		where u.email = 'grace@gmail.com'`).Scan(&active, &role)
	if err != nil || !active || role != app.OWNER_ROLE {
		t.Fatalf("want an active user owning their org, got active %v role %q (%v)", active, role, err)
	}
	if n := count(t, owner, "select count(*) from orgs"); n != orgs+1 {
		t.Fatalf("want one org added, %d became %d", orgs, n)
	}

	again := newBrowser(t, handler)
	expect(t, googleSignIn(t, again, idp, app.R_GOOGLE_LOGIN, "Grace@gmail.com", true), http.StatusFound, app.R_HOME, "")
	expect(t, again.do(http.MethodGet, app.R_HOME, nil), http.StatusOK, "", "Signed in as grace@gmail.com")
	if n := count(t, owner, "select count(*) from orgs"); n != orgs+1 {
		t.Fatalf("want signing in again to add no org, %d became %d", orgs+1, n)
	}
	if n := count(t, owner, "select count(*) from users where lower(email) = 'grace@gmail.com'"); n != 1 {
		t.Fatalf("want one user for the email, got %d", n)
	}
}

/*
an email that already has a user signs in to it while it's active, adding no org, and is refused with a message while
it's inactive, as after a password signup. An email the provider doesn't vouch for is refused too.
*/
func TestGoogleExistingEmail(t *testing.T) {
	t.Parallel()
	idp := newStubIdp(t)
	handler, _, owner := newGoogleApp(t, idp.server.URL)
	b := newBrowser(t, handler)
	expect(t, signUp(b, "lin@example.com", PASSWORD), http.StatusSeeOther, app.R_PASSWORD_LOGIN+"?signup=done", "")
	users, orgs := count(t, owner, "select count(*) from users"), count(t, owner, "select count(*) from orgs")

	refused := func(email string, verified bool) {
		t.Helper()
		expect(t, googleSignIn(t, b, idp, app.R_GOOGLE_LOGIN, email, verified), http.StatusSeeOther, app.R_LOGIN, "")
		if _, ok := b.cookies[login.SESSION_COOKIE]; ok {
			t.Fatalf("%s: want no session cookie", email)
		}
		page := b.do(http.MethodGet, app.R_LOGIN, nil)
		expect(t, page, http.StatusOK, "", "Google can&#39;t sign you in as "+email)
		expect(t, page, http.StatusOK, "", app.R_RESEND_ACTIVATION)
		if u, o := count(t, owner, "select count(*) from users"), count(t, owner, "select count(*) from orgs"); u != users || o != orgs {
			t.Fatalf("%s: want a refused sign-in to add nothing, users %d became %d, orgs %d became %d", email, users, u, orgs, o)
		}
	}
	refused("lin@example.com", true)
	refused("unverified@example.com", false)
	// the message is read once
	if page := b.do(http.MethodGet, app.R_LOGIN, nil); strings.Contains(page.Body.String(), "can&#39;t sign you in") {
		t.Fatalf("want the message gone on reload: %s", page.Body.String())
	}

	if _, err := owner.Exec(context.Background(), "update users set active = true where email = 'lin@example.com'"); err != nil {
		t.Fatal(err)
	}
	expect(t, googleSignIn(t, b, idp, app.R_GOOGLE_LOGIN, "lin@example.com", true), http.StatusFound, app.R_HOME, "")
	expect(t, b.do(http.MethodGet, app.R_HOME, nil), http.StatusOK, "", "In "+app.PERSONAL_ORG_NAME)
	expect(t, b.do(http.MethodPost, app.R_LOGOUT, url.Values{}), http.StatusSeeOther, app.R_LOGIN, "")

	// the bootstrap user has no org, and signing in with Google doesn't make one
	expect(t, googleSignIn(t, b, idp, app.R_GOOGLE_LOGIN, USER_EMAIL, true), http.StatusFound, app.R_HOME, "")
	expect(t, b.do(http.MethodGet, app.R_HOME, nil), http.StatusOK, "", "You aren&#39;t in an org yet")
	if u, o := count(t, owner, "select count(*) from users"), count(t, owner, "select count(*) from orgs"); u != users || o != orgs {
		t.Fatalf("want signing in to existing users to add nothing, users %d became %d, orgs %d became %d", users, u, orgs, o)
	}
}

// a Google signup failing at its last write, the login session, leaves no user, org, role or membership behind
func TestGoogleSignupIsAtomic(t *testing.T) {
	t.Parallel()
	_, pool, owner := newGoogleApp(t, "")
	ctx := context.Background()
	create := func(key string) (auth.User, error) {
		return pgtx.Run(ctx, pool, true, func(tx pgx.Tx) (auth.User, error) {
			return app.GoogleStore{}.LoginSessionCreate(app.NewSession(ctx, tx), key, "mei@gmail.com", time.Hour)
		})
	}
	// a session key already taken fails the session's insert, after the user and org are written
	if _, err := pgtx.Run(ctx, pool, true, func(tx pgx.Tx) (auth.User, error) {
		return auth.Postgres{}.LoginSessionCreate(app.NewSession(ctx, tx), "taken", USER_EMAIL, time.Hour)
	}); err != nil {
		t.Fatal(err)
	}
	tables := []string{"users", "orgs", "roles", "permissions", "role_permissions", "memberships", "login_sessions"}
	before := map[string]int{}
	for _, table := range tables {
		before[table] = count(t, owner, "select count(*) from "+table)
	}
	if _, err := create("taken"); code(err) != "23505" {
		t.Fatalf("want the taken key to fail the signup, got %v", err)
	}
	for _, table := range tables {
		if after := count(t, owner, "select count(*) from "+table); after != before[table] {
			t.Fatalf("want a failed signup to leave %s as it was, %d became %d", table, before[table], after)
		}
	}

	user, err := create("fresh")
	if err != nil || !user.Active {
		t.Fatalf("want the same signup to go through with a fresh key, got %+v (%v)", user, err)
	}
	if n := count(t, owner, "select count(*) from memberships where user_id = $1", user.Id); n != 1 {
		t.Fatalf("want the user's membership in their org, got %d", n)
	}
}
