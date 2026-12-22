package tests

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/factorialhq/factor/auth/login"
	"github.com/factorialhq/factor/mail"
	"scaffold/internal/app"
	"scaffold/internal/config"
	"scaffold/internal/migrations"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const PASSWORD = "correct horse battery staple"

// newPasswordApp is the app's router on a fresh database, sending mail to the returned fake, a pool on it, and a
// connection as the tables' owner, which row level security doesn't hold to an org, to see every org's rows
func newPasswordApp(t *testing.T) (http.Handler, *mail.Fake, *pgxpool.Pool, *pgx.Conn) {
	t.Helper()
	cfg, pool := newDatabase(t)
	mailer := &mail.Fake{}
	return newRouter(t, cfg, pool, mailer, newStore(t)), mailer, pool, ownerConn(t, cfg)
}

func ownerConn(t *testing.T, cfg config.Config) *pgx.Conn {
	t.Helper()
	connConfig, err := pgx.ParseConfig(cfg.BootstrapDbUrl)
	if err != nil {
		t.Fatal(err)
	}
	connConfig.Database = cfg.AppDb
	connConfig.RuntimeParams["search_path"] = migrations.SCHEMA
	conn, err := pgx.ConnectConfig(context.Background(), connConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

func count(t *testing.T, conn *pgx.Conn, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func signUp(b *browser, email string, password string) *httptest.ResponseRecorder {
	return b.do(http.MethodPost, app.R_SIGNUP, url.Values{"email": {email}, "password": {password}})
}

// signing up adds an inactive user with an argon2id hash, their own org and an owner membership there holding every
// permission; a taken email, a bad email or password, and a post from another site add nothing
func TestSignup(t *testing.T) {
	t.Parallel()
	handler, mailer, _, owner := newPasswordApp(t)
	b := newBrowser(t, handler)
	page := b.do(http.MethodGet, app.R_SIGNUP, nil)
	expect(t, page, http.StatusOK, "", "Create an account")
	if strings.Contains(page.Body.String(), "maxlength") {
		t.Fatal("want no maxlength on the signup form: browsers cut a pasted password to it without saying so")
	}

	expect(t, signUp(b, " grace@example.com ", PASSWORD), http.StatusSeeOther, app.R_PASSWORD_LOGIN+"?signup=done", "")
	expect(t, b.do(http.MethodGet, app.R_PASSWORD_LOGIN+"?signup=done", nil), http.StatusOK, "", "open the link we emailed")
	if sent := mailer.Sent(); len(sent) != 1 || sent[0].To != "grace@example.com" || sent[0].Subject != "Activate your account" {
		t.Fatalf("want an activation link mailed to the signup, got %+v", sent)
	}

	var active bool
	var hash, org, role string
	err := owner.QueryRow(context.Background(), `select u.active, c.password_hash, o.name, r.name
		from users u
		join password_credentials c on c.user_id = u.id
		join memberships m on m.user_id = u.id
		join orgs o on o.id = m.org_id
		join roles r on r.id = m.role_id and r.org_id = m.org_id
		where u.email = 'grace@example.com'`).Scan(&active, &hash, &org, &role)
	if err != nil {
		t.Fatal(err)
	}
	if active || !strings.HasPrefix(hash, "$argon2id$") || strings.Contains(hash, PASSWORD) || org != app.PERSONAL_ORG_NAME || role != app.OWNER_ROLE {
		t.Fatalf("want an inactive user with an argon2id hash, owner of their personal org, got %v %s %s %s", active, hash, org, role)
	}
	held := count(t, owner, `select count(*) from role_permissions rp
		join permissions p on p.id = rp.permission_id and p.org_id = rp.org_id
		join roles r on r.id = rp.role_id and r.org_id = rp.org_id
		where r.name = $1 and p.name = any($2)`, app.OWNER_ROLE, permissionNames(app.PERMISSIONS))
	if held != len(app.PERMISSIONS) {
		t.Fatalf("want the owner role holding all %d permissions, holds %d", len(app.PERMISSIONS), held)
	}

	users := count(t, owner, "select count(*) from users")
	expect(t, signUp(b, "GRACE@example.com", PASSWORD), http.StatusConflict, "", "already exists")
	expect(t, signUp(b, "not an email", PASSWORD), http.StatusUnprocessableEntity, "", "valid email")
	expect(t, signUp(b, "short@example.com", "too short"), http.StatusUnprocessableEntity, "", "password of 12 to 256")
	expect(t, signUp(b, "long@example.com", strings.Repeat("x", app.PASSWORD_MAX_LENGTH+1)), http.StatusUnprocessableEntity, "", "password of 12 to 256")
	crossSite := &browser{t: t, handler: handler, cookies: map[string]*http.Cookie{}, origin: "https://elsewhere.test"}
	expect(t, signUp(crossSite, "csrf@example.com", PASSWORD), http.StatusForbidden, "", "")
	if after := count(t, owner, "select count(*) from users"); after != users {
		t.Fatalf("want refused signups to add no user, %d became %d", users, after)
	}
	if orgs := count(t, owner, "select count(*) from orgs"); orgs != 1 {
		t.Fatalf("want one org, the signup's, got %d", orgs)
	}

	// a second signup gets its own org and owner role, and goes on to sign in headed where it was
	next := app.R_NOTES
	expect(t, b.do(http.MethodGet, login.URL(app.R_SIGNUP, next), nil), http.StatusOK, "", url.QueryEscape(next))
	expect(t, b.do(http.MethodPost, login.URL(app.R_SIGNUP, next), url.Values{"email": {"mei@example.com"}, "password": {PASSWORD}}),
		http.StatusSeeOther, app.R_PASSWORD_LOGIN+"?signup=done&next="+url.QueryEscape(next), "")
	if orgs := count(t, owner, "select count(*) from orgs"); orgs != 2 {
		t.Fatalf("want an org per signup, got %d", orgs)
	}
	if n := count(t, owner, `select count(distinct m.org_id) from memberships m join users u on u.id = m.user_id
		where u.email in ('grace@example.com', 'mei@example.com')`); n != 2 {
		t.Fatalf("want each signup a member of their own org, got %d orgs", n)
	}
	if n := count(t, owner, "select count(*) from roles where name = $1", app.OWNER_ROLE); n != 2 {
		t.Fatalf("want an owner role per org, got %d", n)
	}
}

// a signup failing at its last write leaves nothing behind: no user, org, role, membership or password
func TestSignupIsAtomic(t *testing.T) {
	t.Parallel()
	_, _, pool, owner := newPasswordApp(t)
	tables := []string{"users", "orgs", "roles", "permissions", "role_permissions", "memberships", "password_credentials"}
	before := map[string]int{}
	for _, table := range tables {
		before[table] = count(t, owner, "select count(*) from "+table)
	}
	// password_credentials' check refuses a hash that isn't argon2id, after every other row is written
	if _, err := app.Signup(context.Background(), pool, "half@example.com", "not-a-hash"); code(err) != "23514" {
		t.Fatalf("want the credential's check to fail the signup, got %v", err)
	}
	for _, table := range tables {
		if after := count(t, owner, "select count(*) from "+table); after != before[table] {
			t.Fatalf("want a failed signup to leave %s as it was, %d became %d", table, before[table], after)
		}
	}

	hash, err := app.HashPassword(context.Background(), PASSWORD)
	if err != nil {
		t.Fatal(err)
	}
	scope, err := app.Signup(context.Background(), pool, "half@example.com", hash)
	if err != nil || scope.User.Active || scope.OrgId.String() == "" {
		t.Fatalf("want the same signup to go through with a real hash, got %+v (%v)", scope, err)
	}
	if n := count(t, owner, "select count(*) from memberships where user_id = $1 and org_id = $2", scope.User.Id, scope.OrgId); n != 1 {
		t.Fatalf("want the user's membership in their org, got %d", n)
	}
}

func passwordLogin(b *browser, path string, email string, password string) *httptest.ResponseRecorder {
	return b.do(http.MethodPost, path, url.Values{"email": {email}, "password": {password}})
}

/*
password sign-in: an inactive account is told so, only with its right password; a wrong password or an unknown email
fail alike; the right one signs in to the user's org; and too many wrong passwords pause sign-in for a while
*/
func TestPasswordLogin(t *testing.T) {
	t.Parallel()
	handler, _, pool, owner := newPasswordApp(t)
	b := newBrowser(t, handler)
	expect(t, signUp(b, "lin@example.com", PASSWORD), http.StatusSeeOther, app.R_PASSWORD_LOGIN+"?signup=done", "")
	expect(t, b.do(http.MethodGet, app.R_PASSWORD_LOGIN, nil), http.StatusOK, "", "Sign in")

	failed := func(email string, password string, message string) {
		t.Helper()
		expect(t, passwordLogin(b, app.R_PASSWORD_LOGIN, email, password), http.StatusSeeOther, app.R_PASSWORD_LOGIN, "")
		if _, ok := b.cookies[login.SESSION_COOKIE]; ok {
			t.Fatalf("%s: want no session cookie", email)
		}
		expect(t, b.do(http.MethodGet, app.R_PASSWORD_LOGIN, nil), http.StatusOK, "", message)
	}
	const wrong = "Wrong email or password"
	failed("lin@example.com", PASSWORD, "isn&#39;t active yet")
	failed("lin@example.com", "not the password", wrong)
	failed("nobody@example.com", PASSWORD, wrong)
	// the bootstrap user signs in by magic link and has no password
	failed(USER_EMAIL, PASSWORD, wrong)

	in(t, pool, app.OrgScope{}, exec("update users set active = true where email = 'lin@example.com'"))
	next := app.R_NOTES
	expect(t, passwordLogin(b, login.URL(app.R_PASSWORD_LOGIN, next), " LIN@example.com", PASSWORD), http.StatusSeeOther, next, "")
	if _, ok := b.cookies[login.SESSION_COOKIE]; !ok {
		t.Fatal("want a session cookie")
	}
	// the org comes from the membership signing up made, through resolveScope; its owner role reads notes
	expect(t, b.do(http.MethodGet, app.R_HOME, nil), http.StatusOK, "", "In "+app.PERSONAL_ORG_NAME)
	expect(t, b.do(http.MethodGet, app.R_NOTES, nil), http.StatusOK, "", "Notes")
	expect(t, b.do(http.MethodGet, app.R_PASSWORD_LOGIN, nil), http.StatusSeeOther, app.R_HOME, "")
	expect(t, b.do(http.MethodPost, app.R_LOGOUT, url.Values{}), http.StatusSeeOther, app.R_LOGIN, "")

	// wrong passwords pause sign-in, the right one included, until PASSWORD_LOCKOUT after the last
	const failures = "update password_credentials set last_failed_at = now(), failed_attempts = $1"
	if _, err := owner.Exec(context.Background(), failures, app.PASSWORD_MAX_FAILURES-2); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		failed("lin@example.com", "not the password", wrong)
	}
	if n := count(t, owner, "select failed_attempts from password_credentials"); n != app.PASSWORD_MAX_FAILURES {
		t.Fatalf("want %d failures counted, got %d", app.PASSWORD_MAX_FAILURES, n)
	}
	failed("lin@example.com", PASSWORD, wrong)
	if _, err := owner.Exec(context.Background(), "update password_credentials set last_failed_at = now() - interval '1 hour'"); err != nil {
		t.Fatal(err)
	}
	expect(t, passwordLogin(b, app.R_PASSWORD_LOGIN, "lin@example.com", PASSWORD), http.StatusSeeOther, app.R_HOME, "")
	if n := count(t, owner, "select failed_attempts from password_credentials"); n != 0 {
		t.Fatalf("want a sign-in to clear the failures, got %d", n)
	}

	expect(t, b.do(http.MethodPost, app.R_LOGOUT, url.Values{}), http.StatusSeeOther, app.R_LOGIN, "")
	// wrong passwords sent all at once count no more than PASSWORD_MAX_FAILURES: each claims its try before hashing
	if _, err := owner.Exec(context.Background(), failures, app.PASSWORD_MAX_FAILURES-10); err != nil {
		t.Fatal(err)
	}
	statuses := make([]int, 20)
	var wg sync.WaitGroup
	for i := range statuses {
		wg.Go(func() {
			// each from a client of its own, as one is stopped sooner (limits_test.go)
			guesser := newBrowser(t, handler)
			guesser.remoteAddr = fmt.Sprintf("198.51.100.%d:50000", i)
			statuses[i] = passwordLogin(guesser, app.R_PASSWORD_LOGIN, "lin@example.com", "not the password").Code
		})
	}
	wg.Wait()
	for _, status := range statuses {
		if status != http.StatusSeeOther {
			t.Fatalf("want every parallel try refused, got %v", statuses)
		}
	}
	if n := count(t, owner, "select failed_attempts from password_credentials"); n != app.PASSWORD_MAX_FAILURES {
		t.Fatalf("want parallel failures to stop counting at %d, got %d", app.PASSWORD_MAX_FAILURES, n)
	}
	failed("lin@example.com", PASSWORD, wrong)

	crossSite := &browser{t: t, handler: handler, cookies: map[string]*http.Cookie{}, origin: "https://elsewhere.test"}
	expect(t, passwordLogin(crossSite, app.R_PASSWORD_LOGIN, "lin@example.com", PASSWORD), http.StatusForbidden, "", "")
}

func permissionNames(permissions []app.Permission) []string {
	names := make([]string, len(permissions))
	for i, p := range permissions {
		names[i] = string(p)
	}
	return names
}
