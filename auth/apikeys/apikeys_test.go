package apikeys

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/factorialhq/factor/auth"
	"github.com/factorialhq/factor/errs"
	"github.com/factorialhq/factor/psql"
	"github.com/factorialhq/factor/web"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// testPool connects to DATABASE_URL, nil when it isn't set
var testPool = sync.OnceValues(func() (*pgxpool.Pool, error) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return nil, nil
	}
	return pgxpool.New(context.Background(), url)
})

// session is a signed-in user in a test's transaction
type session struct {
	ctx   context.Context
	tx    pgx.Tx
	user  auth.User
	owner bool
}

func (s session) Context() context.Context { return s.ctx }
func (s session) Querier() psql.Querier    { return s.tx }

// newTx is a transaction holding pkg/auth's tables in a schema of its own, rolled back after the test
func newTx(t *testing.T) pgx.Tx {
	t.Helper()
	pool, err := testPool()
	if err != nil {
		t.Fatal(err)
	}
	if pool == nil {
		t.Skip("DATABASE_URL isn't set")
	}
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	schema := pgx.Identifier{"auth_apikeys_" + uuid.NewString()}.Sanitize()
	statements := []string{"create schema " + schema, "set local search_path to " + schema}
	for _, file := range auth.RenderFiles() {
		statements = append(statements, file.Content)
	}
	for _, sql := range statements {
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	return tx
}

// signIn is a session of a new user with email
func signIn(t *testing.T, tx pgx.Tx, email string, owner bool) session {
	t.Helper()
	s := session{ctx: context.Background(), tx: tx, user: auth.User{Email: email, TimeZone: "UTC"}, owner: owner}
	if err := tx.QueryRow(s.ctx, "insert into users(email, name) values ($1, $1) returning id", email).Scan(&s.user.Id); err != nil {
		t.Fatal(err)
	}
	return s
}

func newKey(s session, description string) (string, error) {
	if description == "refused" {
		return "", errs.NewValidationError("The app says no.")
	}
	token, err := auth.NewApiKeyToken("usr_")
	if err != nil {
		return "", err
	}
	_, err = auth.PostgresAccess{}.UserApiKeysCreate(s, []auth.UserApiKeyCreate{{UserId: s.user.Id, Token: token, Description: description}})
	return token, err
}

var pages = Pages[session]{
	Path:       "/keys",
	RevokePath: "/keys/revoke",
	User:       func(s session) auth.User { return s.user },
	IsOwner:    func(s session) (bool, error) { return s.owner, nil },
	NewKey:     newKey,
	Layout:     func(body ...Node) Node { return Main(body...) },
}

func request(s session, r *http.Request) web.RequestContext[session] {
	return web.RequestContext[session]{Request: r, Ctx: s.ctx, Session: s}
}

func post(s session, form url.Values) web.RequestContext[session] {
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return request(s, r)
}

func get(s session, target string) string {
	return pages.Page(request(s, httptest.NewRequest(http.MethodGet, target, nil))).HTML
}

// create posts the form, and returns the answer's status and page
func create(t *testing.T, s session, description string) (int, string) {
	t.Helper()
	out, err := pages.Create(post(s, url.Values{"description": {description}}))
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	if err := out.Page.Render(&b); err != nil {
		t.Fatal(err)
	}
	return out.Status, b.String()
}

// keyId is the id the key described by description is revoked by
func keyId(t *testing.T, s session, description string) string {
	t.Helper()
	var id uuid.UUID
	if err := s.tx.QueryRow(s.ctx, `select ua.id from user_api_keys ua join api_keys a on a.id = ua.api_key_id
		where a.description = $1`, description).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id.String()
}

func contains(t *testing.T, html string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(html, w) {
			t.Fatalf("want %q in %s", w, html)
		}
	}
}

// a key's token shows once, and the list says when it was made, used and revoked
func TestPage(t *testing.T) {
	t.Parallel()
	ada := signIn(t, newTx(t), "ada@example.com", false)
	contains(t, get(ada, "/keys"), "No API keys.")

	for description, problem := range map[string]string{
		"  ": "Say what the key is for.", "a\x00b": "Use only text", "a\xffb": "Use only text", "refused": "The app says no.",
		strings.Repeat("x", DESCRIPTION_MAX_LENGTH+1): "at most 200 characters",
	} {
		status, html := create(t, ada, description)
		if status != http.StatusUnprocessableEntity {
			t.Fatalf("%q: want 422, got %d", description, status)
		}
		contains(t, html, problem, "No API keys.")
	}

	status, html := create(t, ada, " nightly <import> ")
	token := regexp.MustCompile(`usr_[A-Za-z0-9_-]+`).FindString(html)
	if status != http.StatusOK || token == "" {
		t.Fatalf("want the token shown, got %d: %s", status, html)
	}
	html = get(ada, "/keys")
	contains(t, html, "<h2>nightly &lt;import&gt;</h2>", "Created ", "Never used", "Expires ", `action="/keys/revoke"`)
	if strings.Contains(html, token) {
		t.Fatalf("the token shows again: %s", html)
	}

	if _, err := (auth.PostgresAccess{}).UserApiKeySignIn(ada, token); err != nil {
		t.Fatal(err)
	}
	contains(t, get(ada, "/keys"), "Last used ")

	id := keyId(t, ada, "nightly <import>")
	// again changes nothing: the key stays as it was
	for range 2 {
		out, err := pages.Revoke(post(ada, url.Values{"id": {id}}))
		if err != nil || out.Redirect != "/keys" {
			t.Fatalf("revoking: %+v %v", out, err)
		}
	}
	html = get(ada, "/keys")
	contains(t, html, "Revoked ")
	if strings.Contains(html, "/keys/revoke") {
		t.Fatalf("a revoked key still offers revoking: %s", html)
	}
}

// a member sees and revokes only their own keys, an owner everyone's
func TestOwners(t *testing.T) {
	t.Parallel()
	tx := newTx(t)
	owner, ada, bob := signIn(t, tx, "owner@example.com", true), signIn(t, tx, "ada@example.com", false), signIn(t, tx, "bob@example.com", false)
	create(t, owner, "owner key")
	create(t, ada, "ada key")
	create(t, bob, "bob key")

	html := get(ada, "/keys")
	contains(t, html, "ada key")
	if strings.Contains(html, "bob key") || strings.Contains(html, "owner key") || strings.Contains(html, "by ada@example.com") {
		t.Fatalf("want ada's key alone: %s", html)
	}
	contains(t, get(owner, "/keys"), "owner key", "ada key", "by ada@example.com", "bob key", "by bob@example.com")

	for name, req := range map[string]web.RequestContext[session]{
		"another member's key": post(ada, url.Values{"id": {keyId(t, ada, "bob key")}}),
		"no key":               post(owner, url.Values{"id": {uuid.NewString()}}),
		"no id":                post(owner, nil),
	} {
		if _, err := pages.Revoke(req); !errors.Is(err, auth.ErrApiKeyNotFound) {
			t.Fatalf("revoking %s: want ErrApiKeyNotFound, got %v", name, err)
		}
	}
	if strings.Contains(get(owner, "/keys"), "Revoked ") {
		t.Fatal("a refused revoke revoked a key")
	}
	if _, err := pages.Revoke(post(owner, url.Values{"id": {keyId(t, owner, "ada key")}})); err != nil {
		t.Fatal(err)
	}
	contains(t, get(ada, "/keys"), "Revoked ")
	if strings.Contains(get(bob, "/keys"), "Revoked ") {
		t.Fatal("the owner revoked bob's key too")
	}
}

// past KEYS_SHOWN keys, the page links to the older ones
func TestOlder(t *testing.T) {
	t.Parallel()
	ada := signIn(t, newTx(t), "ada@example.com", false)
	for i := range KEYS_SHOWN + 1 {
		description := "newer key"
		if i == 0 {
			description = "oldest key"
		}
		if _, err := newKey(ada, description); err != nil {
			t.Fatal(err)
		}
	}
	first := get(ada, "/keys")
	link := regexp.MustCompile(`<a href="([^"]+)">Older keys</a>`).FindStringSubmatch(first)
	if link == nil || strings.Contains(first, "oldest key") {
		t.Fatalf("want a link to the oldest key's page: %s", first)
	}
	second := get(ada, link[1])
	contains(t, second, "oldest key")
	if strings.Contains(second, "newer key") || strings.Contains(second, "Older keys") {
		t.Fatalf("want only the oldest key: %s", second)
	}

	defer func() {
		var invalid *errs.ValidationError
		if err, ok := recover().(error); !ok || !errors.As(err, &invalid) {
			t.Fatalf("before=x: want a validation error, got %v", err)
		}
	}()
	get(ada, "/keys?before=x")
}
