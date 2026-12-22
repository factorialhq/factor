// Integration tests: each test gets its own database, a copy of one migrated per run (pkg/pgtestdb), and drives the
// app's router. They need SCAFFOLD_TEST_DATABASE_URL, a throwaway Postgres server (see the Justfile).
package tests

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/factorialhq/factor/auth"
	"github.com/factorialhq/factor/auth/login"
	"github.com/factorialhq/factor/mail"
	"github.com/factorialhq/factor/pgtestdb"
	"github.com/factorialhq/factor/pgtx"
	"github.com/factorialhq/factor/storage"
	"scaffold/internal/app"
	"scaffold/internal/config"
	"scaffold/internal/migrations"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	BASE_URL = "https://scaffold.test"
	// USER_EMAIL is the user every test database starts with, the bootstrap user
	USER_EMAIL = "ada@example.com"
)

var (
	databaseURL string
	runPrefix   = pgtestdb.RunPrefix("scaffold", "test")
	template    = pgtestdb.RunName(runPrefix, "template")
	// admin is shared by parallel tests, and a pgx.Conn isn't safe for concurrent use
	admin     *pgx.Conn
	adminLock sync.Mutex
	databases atomic.Int64
)

func TestMain(m *testing.M) {
	databaseURL = os.Getenv("SCAFFOLD_TEST_DATABASE_URL")
	if databaseURL == "" {
		log.Fatal("SCAFFOLD_TEST_DATABASE_URL is required: a throwaway Postgres server, see the Justfile")
	}
	ctx := context.Background()
	var err error
	if admin, err = pgx.Connect(ctx, databaseURL); err != nil {
		log.Fatal(err)
	}
	// a crashed run's databases, then this one's template
	if err := pgtestdb.DropRuns(ctx, admin, "scaffold", "test", true, nil); err != nil {
		log.Fatal(err)
	}
	if err := migrations.Run(ctx, migrations.Files(), databaseURL, template, true, USER_EMAIL, app.SyncOwnerPermissions); err != nil {
		log.Fatal(err)
	}
	code := m.Run()
	if err := pgtestdb.DropRuns(ctx, admin, "scaffold", "test", true, nil); err != nil {
		log.Print(err)
	}
	os.Exit(code)
}

// newDatabase is a fresh copy of the migrated template, a pool on it, and settings pointing at it
func newDatabase(t *testing.T) (config.Config, *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	name := pgtestdb.RunName(runPrefix, strconv.FormatInt(databases.Add(1), 10))
	adminLock.Lock()
	err := pgtestdb.Clone(ctx, admin, name, template, nil)
	adminLock.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{BaseUrl: BASE_URL, SessionTimeout: time.Hour}
	cfg.BootstrapDbUrl, cfg.AppDb = databaseURL, name
	pool, err := app.NewPool(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		adminLock.Lock()
		defer adminLock.Unlock()
		if err := pgtestdb.Drop(ctx, admin, name, nil); err != nil {
			t.Error(err)
		}
	})
	return cfg, pool
}

// newApp is the app's router on a fresh database, sending mail to the returned fake. configure, when not nil, changes
// its settings first.
func newApp(t *testing.T, configure func(*config.Config)) (http.Handler, *mail.Fake) {
	t.Helper()
	cfg, pool := newDatabase(t)
	if configure != nil {
		configure(&cfg)
	}
	mailer := &mail.Fake{}
	return newRouter(t, cfg, pool, mailer, newStore(t)), mailer
}

// newRouter is app.Router, its live pages stopped once the test ends, before its pool closes
func newRouter(t *testing.T, cfg config.Config, pool *pgxpool.Pool, mailer mail.Mailer, store storage.Store) http.Handler {
	t.Helper()
	stopping := make(chan struct{})
	t.Cleanup(func() { close(stopping) })
	return app.Router(cfg, pool, mailer, store, stopping)
}

// newStore is file storage on local disk, in a directory of the test's
func newStore(t *testing.T) storage.Store {
	t.Helper()
	store, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func newBrowser(t *testing.T, handler http.Handler) *browser {
	return &browser{t: t, handler: handler, cookies: map[string]*http.Cookie{}, origin: BASE_URL}
}

// browser sends requests to the router as one browser: from origin, the app's, with the cookies it was given. Its
// requests come from remoteAddr, httptest's default when empty.
type browser struct {
	t          *testing.T
	handler    http.Handler
	cookies    map[string]*http.Cookie
	origin     string
	remoteAddr string
}

func (b *browser) do(method string, path string, form url.Values) *httptest.ResponseRecorder {
	b.t.Helper()
	var r *http.Request
	if form == nil {
		r = httptest.NewRequest(method, b.origin+path, nil)
	} else {
		r = httptest.NewRequest(method, b.origin+path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", b.origin)
	}
	return b.send(r)
}

// send sends r as the browser: from its remoteAddr, with its cookies, keeping the ones it's given
func (b *browser) send(r *http.Request) *httptest.ResponseRecorder {
	b.t.Helper()
	if b.remoteAddr != "" {
		r.RemoteAddr = b.remoteAddr
	}
	for _, c := range b.cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	b.handler.ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c
		}
	}
	return w
}

func expect(t *testing.T, w *httptest.ResponseRecorder, status int, location string, body string) {
	t.Helper()
	if w.Code != status || w.Header().Get("Location") != location || !strings.Contains(w.Body.String(), body) {
		t.Fatalf("want %d to %q containing %q, got %d to %q: %s", status, location, body, w.Code, w.Header().Get("Location"), w.Body.String())
	}
}

// /health is readiness: ok while the database answers, 503 once it doesn't
func TestHealth(t *testing.T) {
	t.Parallel()
	handler, _ := newApp(t, nil)
	expect(t, newBrowser(t, handler).do(http.MethodGet, app.R_HEALTH, nil), http.StatusOK, "", "ok")

	// a pool on a database that doesn't exist: it connects lazily, so every ping fails
	cfg := config.Config{BaseUrl: BASE_URL, SessionTimeout: time.Hour}
	cfg.BootstrapDbUrl, cfg.AppDb = databaseURL, pgtestdb.RunName(runPrefix, "missing")
	pool, err := app.NewPool(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	down := newBrowser(t, newRouter(t, cfg, pool, &mail.Fake{}, newStore(t)))
	expect(t, down.do(http.MethodGet, app.R_HEALTH, nil), http.StatusServiceUnavailable, "", "database unavailable")
}

/*
local dev on localhost signs in as the bootstrap user without email, from the app's origin on this machine only.
Elsewhere, local dev on another origin included, the route isn't there.
*/
func TestDevLogin(t *testing.T) {
	t.Parallel()
	const local = "http://localhost:5290"
	handler, _ := newApp(t, func(cfg *config.Config) {
		cfg.BaseUrl, cfg.LocalDev, cfg.BootstrapUserEmail = local, true, USER_EMAIL
	})
	b := &browser{t: t, handler: handler, cookies: map[string]*http.Cookie{}, origin: local, remoteAddr: "[::1]:50000"}
	expect(t, b.do(http.MethodGet, app.R_LOGIN, nil), http.StatusOK, "", "Sign in as "+USER_EMAIL+" (local dev)")

	crossSite := httptest.NewRequest(http.MethodPost, local+app.R_DEV_LOGIN, nil)
	crossSite.RemoteAddr = "127.0.0.1:50000"
	crossSite.Header.Set("Origin", "https://elsewhere.test")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, crossSite)
	expect(t, w, http.StatusForbidden, "", "sign-in page")

	// another machine sending the app's Origin, as curl can
	remote := &browser{t: t, handler: handler, cookies: map[string]*http.Cookie{}, origin: local, remoteAddr: "203.0.113.7:50000"}
	expect(t, remote.do(http.MethodPost, app.R_DEV_LOGIN, url.Values{}), http.StatusForbidden, "", "this machine")

	// a proxy or tunnel on this machine (nginx, ngrok, cloudflared) passing on a forged Origin: it arrives from
	// loopback, but with forwarding headers or the proxy's own Host
	for name, forward := range map[string]func(*http.Request){
		"X-Forwarded-For": func(r *http.Request) { r.Header.Set("X-Forwarded-For", "203.0.113.7") },
		"Forwarded":       func(r *http.Request) { r.Header.Set("Forwarded", "for=203.0.113.7") },
		"X-Real-IP":       func(r *http.Request) { r.Header.Set("X-Real-IP", "203.0.113.7") },
		"Host":            func(r *http.Request) { r.Host = "tunnel.example.test" },
	} {
		proxied := httptest.NewRequest(http.MethodPost, local+app.R_DEV_LOGIN, nil)
		proxied.RemoteAddr = "127.0.0.1:50000"
		proxied.Header.Set("Origin", local)
		forward(proxied)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, proxied)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "proxy") {
			t.Fatalf("%s: want 403 through a proxy, got %d: %s", name, w.Code, w.Body.String())
		}
	}

	expect(t, b.do(http.MethodPost, app.R_DEV_LOGIN, url.Values{}), http.StatusSeeOther, app.R_HOME, "")
	expect(t, b.do(http.MethodGet, app.R_HOME, nil), http.StatusOK, "", "Signed in as "+USER_EMAIL)

	exposed, _ := newApp(t, func(cfg *config.Config) {
		cfg.LocalDev, cfg.BootstrapUserEmail = true, USER_EMAIL
	})
	production, _ := newApp(t, nil)
	for name, handler := range map[string]http.Handler{"local dev on " + BASE_URL: exposed, "production": production} {
		p := newBrowser(t, handler)
		page := p.do(http.MethodGet, app.R_LOGIN, nil)
		if strings.Contains(page.Body.String(), "local dev") {
			t.Fatalf("%s: want no local dev sign-in: %s", name, page.Body.String())
		}
		expect(t, p.do(http.MethodPost, app.R_DEV_LOGIN, url.Values{}), http.StatusNotFound, "", "")
	}
}

// the purge deletes expired login sessions and keeps live ones
func TestPurgeExpired(t *testing.T) {
	t.Parallel()
	_, pool := newDatabase(t)
	ctx := context.Background()
	for key, timeout := range map[string]time.Duration{"expired": time.Millisecond, "live": time.Hour} {
		_, err := pgtx.Run(ctx, pool, true, func(tx pgx.Tx) (auth.User, error) {
			return auth.Postgres{}.LoginSessionCreate(app.NewSession(ctx, tx), key, USER_EMAIL, timeout)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `insert into password_links(id, user_id, email, digest, expires_at)
		select gen_random_uuid(), u.id, u.email, d.digest, now() + d.lifetime
		from users u, (values ('expired', interval '-1 second'), ('live', interval '1 hour')) d(digest, lifetime)
		where u.email = $1`, USER_EMAIL); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	app.PurgeExpired(ctx, pool)
	var links []string
	if err := pool.QueryRow(ctx, "select array_agg(digest) from password_links").Scan(&links); err != nil || len(links) != 1 || links[0] != "live" {
		t.Fatalf("want only the live password link left, got %v (%v)", links, err)
	}
	rows, err := pool.Query(ctx, "select session_key from login_sessions")
	if err != nil {
		t.Fatal(err)
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(keys) != 1 || keys[0] != "live" {
		t.Fatalf("want only the live session left, got %v (%v)", keys, err)
	}
}

// a magic link signs the user in once; signing out ends the session
func TestMagicLinkLogin(t *testing.T) {
	t.Parallel()
	handler, mailer := newApp(t, nil)
	b := newBrowser(t, handler)

	expect(t, b.do(http.MethodGet, app.R_HOME, nil), http.StatusFound, app.R_LOGIN+"?next=%2F", "")
	expect(t, b.do(http.MethodGet, app.R_LOGIN, nil), http.StatusOK, "", "Email me a sign-in link")

	// an email with no account looks the same, and gets nothing
	expect(t, b.do(http.MethodPost, app.R_LOGIN, url.Values{"email": {"nobody@example.com"}}), http.StatusSeeOther, app.R_LOGIN+"?link=requested", "")
	if sent := mailer.Sent(); len(sent) != 0 {
		t.Fatalf("want no mail for an unknown email, got %+v", sent)
	}
	expect(t, b.do(http.MethodPost, app.R_LOGIN, url.Values{"email": {USER_EMAIL}}), http.StatusSeeOther, app.R_LOGIN+"?link=requested", "")
	sent := mailer.Sent()
	if len(sent) != 1 || sent[0].To != USER_EMAIL {
		t.Fatalf("want one link to %s, got %+v", USER_EMAIL, sent)
	}
	_, link, _ := strings.Cut(sent[0].Text, BASE_URL+login.MAGIC_LINK_PATH+"#")
	credential := strings.TrimSpace(link)

	expect(t, b.do(http.MethodGet, login.MAGIC_LINK_PATH, nil), http.StatusOK, "", `name="credential"`)
	signIn := url.Values{"email": {USER_EMAIL}, "credential": {credential}}
	expect(t, b.do(http.MethodPost, login.MAGIC_LINK_PATH, url.Values{"email": {USER_EMAIL}, "credential": {credential + "x"}}), http.StatusForbidden, "", "cannot sign you in")
	expect(t, b.do(http.MethodPost, login.MAGIC_LINK_PATH, signIn), http.StatusSeeOther, app.R_HOME, "")
	if b.cookies[login.SESSION_COOKIE] == nil {
		t.Fatal("want a session cookie once signed in")
	}
	expect(t, b.do(http.MethodGet, app.R_HOME, nil), http.StatusOK, "", fmt.Sprintf("Signed in as %s", USER_EMAIL))
	expect(t, b.do(http.MethodGet, app.R_LOGIN, nil), http.StatusSeeOther, app.R_HOME, "")

	// used up: the link signs in only once
	other := newBrowser(t, handler)
	expect(t, other.do(http.MethodPost, login.MAGIC_LINK_PATH, signIn), http.StatusForbidden, "", "cannot sign you in")

	// signing out ends the session itself, not only the browser's cookie
	session := b.cookies[login.SESSION_COOKIE]
	expect(t, b.do(http.MethodPost, app.R_LOGOUT, url.Values{}), http.StatusSeeOther, app.R_LOGIN, "")
	if b.cookies[login.SESSION_COOKIE] != nil {
		t.Fatal("want the session cookie cleared on sign out")
	}
	b.cookies[login.SESSION_COOKIE] = session
	expect(t, b.do(http.MethodGet, app.R_HOME, nil), http.StatusFound, app.R_LOGIN+"?next=%2F", "")
}

// parallel requests for one email send one link: the cooldown sees the others before any link is stored
func TestMagicLinkRequestsInParallel(t *testing.T) {
	t.Parallel()
	handler, mailer := newApp(t, nil)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := httptest.NewRequest(http.MethodPost, BASE_URL+app.R_LOGIN, strings.NewReader(url.Values{"email": {USER_EMAIL}}.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.Header.Set("Origin", BASE_URL)
			// each a client of its own, as one is limited sooner (limits_test.go)
			r.RemoteAddr = fmt.Sprintf("198.51.100.%d:50000", i)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != http.StatusSeeOther {
				t.Errorf("want 303, got %d: %s", w.Code, w.Body.String())
			}
		}()
	}
	wg.Wait()
	if sent := mailer.Sent(); len(sent) != 1 {
		t.Fatalf("want one link for 20 parallel requests, got %d", len(sent))
	}
}
