package tests

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/factorialhq/factor/auth"
	"scaffold/internal/app"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

var tokenShown = regexp.MustCompile(regexp.QuoteMeta(app.API_KEY_PREFIX) + `[0-9a-f-]{36}_[A-Za-z0-9_-]{43}`)

// makeKey makes a key on the page as b, and returns the token it shows
func makeKey(t *testing.T, b *browser, description string) string {
	t.Helper()
	page := b.do(http.MethodPost, app.R_API_KEYS, url.Values{"description": {description}})
	expect(t, page, http.StatusOK, "", description)
	token := tokenShown.FindString(page.Body.String())
	if token == "" || page.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("want the token shown, on a page never stored: %s", page.Body.String())
	}
	return token
}

// keyId is the id the page revokes the org's key named description by
func keyId(t *testing.T, pool *pgxpool.Pool, o org, description string) uuid.UUID {
	t.Helper()
	return in(t, pool, o.scope, query[uuid.UUID](`select ua.id from user_api_keys ua join api_keys a on a.id = ua.api_key_id
		where a.description = $1`, description))[0]
}

func revoke(b *browser, id uuid.UUID) int {
	return b.do(http.MethodPost, app.R_API_KEYS_REVOKE, url.Values{"id": {id.String()}}).Code
}

// The page is pkg/auth/apikeys', which tests what it says and does. These test the app's wiring of it, and not its wording,
// which an update of the package may change.

// a member makes a key that signs in to the API, its use recorded, until they revoke it
func TestApiKeysPage(t *testing.T) {
	t.Parallel()
	server, pool := newApiServer(t)
	ada := user(t, pool, USER_EMAIL)
	acme := newOrg(t, pool, "Acme", "member", app.NotesRead)
	acme.addMember(t, pool, ada)
	b := signIn(t, server.Config.Handler, pool, USER_EMAIL, acme.id)
	token := makeKey(t, b, "nightly import")
	c := client(server, token)
	if _, err := c.PostNotesQuery(context.Background(), app.NotesQuery{}); err != nil {
		t.Fatalf("want the key to sign in, got %v", err)
	}
	if !in(t, pool, acme.scope, query[bool]("select last_used_at is not null from api_keys"))[0] {
		t.Fatal("want the key's use recorded")
	}
	expect(t, b.do(http.MethodGet, app.R_API_KEYS, nil), http.StatusOK, "", "nightly import")

	expect(t, b.do(http.MethodPost, app.R_API_KEYS_REVOKE, url.Values{"id": {keyId(t, pool, acme, "nightly import").String()}}),
		http.StatusSeeOther, app.R_API_KEYS, "")
	_, err := c.PostNotesQuery(context.Background(), app.NotesQuery{})
	expectStatus(t, err, http.StatusUnauthorized, "")
}

// a member sees and revokes only their own keys, an owner every key in their org, and neither another org's
func TestApiKeysOwners(t *testing.T) {
	t.Parallel()
	handler, pool := newOrgApp(t)
	acme := newOrg(t, pool, "Acme", app.OWNER_ROLE)
	bolt := newOrg(t, pool, "Bolt", app.OWNER_ROLE)
	acme.addMember(t, pool, user(t, pool, "owner@example.com"))
	bolt.addMember(t, pool, user(t, pool, "bolt@example.com"))
	in(t, pool, acme.scope, func(s app.Session) (int64, error) {
		roles, err := auth.PostgresAccess{}.RolesCreate(s, []auth.RoleCreate{{Name: "member"}})
		if err != nil {
			return 0, err
		}
		acme.roleId = roles[0].Id
		return 0, nil
	})
	acme.addMember(t, pool, user(t, pool, "ada@example.com"))
	acme.addMember(t, pool, user(t, pool, "bob@example.com"))
	owner, ada := signIn(t, handler, pool, "owner@example.com", acme.id), signIn(t, handler, pool, "ada@example.com", acme.id)
	bob, boltOwner := signIn(t, handler, pool, "bob@example.com", acme.id), signIn(t, handler, pool, "bolt@example.com", bolt.id)
	makeKey(t, owner, "owner key")
	makeKey(t, ada, "ada key")
	makeKey(t, bob, "bob key")
	makeKey(t, boltOwner, "bolt key")

	for name, c := range map[string]struct {
		b     *browser
		shown []string
	}{
		"a member":     {ada, []string{"ada key"}},
		"the owner":    {owner, []string{"owner key", "ada key", "bob key"}},
		"Bolt's owner": {boltOwner, []string{"bolt key"}},
	} {
		list := c.b.do(http.MethodGet, app.R_API_KEYS, nil).Body.String()
		for _, key := range []string{"owner key", "ada key", "bob key", "bolt key"} {
			if got, want := strings.Contains(list, key), slices.Contains(c.shown, key); got != want {
				t.Fatalf("%s: %s shown is %t, want %t: %s", name, key, got, want, list)
			}
		}
	}

	adaKey, bobKey, boltKey := keyId(t, pool, acme, "ada key"), keyId(t, pool, acme, "bob key"), keyId(t, pool, bolt, "bolt key")
	for name, got := range map[string]int{
		"another member's key":    revoke(ada, bobKey),
		"another org's key":       revoke(owner, boltKey),
		"Acme's, by Bolt's owner": revoke(boltOwner, adaKey),
		"no key":                  revoke(owner, uuid.New()),
		"no id":                   owner.do(http.MethodPost, app.R_API_KEYS_REVOKE, url.Values{}).Code,
	} {
		if got != http.StatusNotFound {
			t.Fatalf("revoking %s: want 404, got %d", name, got)
		}
	}
	revoked := query[string]("select description from api_keys where revoked_at is not null")
	if got := append(in(t, pool, acme.scope, revoked), in(t, pool, bolt.scope, revoked)...); len(got) != 0 {
		t.Fatalf("want nothing revoked, got %v", got)
	}
	if got := revoke(owner, adaKey); got != http.StatusSeeOther {
		t.Fatalf("want the owner to revoke a member's key, got %d", got)
	}
	if got := in(t, pool, acme.scope, revoked); len(got) != 1 || got[0] != "ada key" {
		t.Fatalf("want ada's key alone revoked, got %v", got)
	}
}

// the page needs a signed-in user, and making a key an org; a form from another site does nothing
func TestApiKeysPageRefuses(t *testing.T) {
	t.Parallel()
	handler, pool := newOrgApp(t)
	ada := user(t, pool, USER_EMAIL)
	form := url.Values{"description": {"key"}}
	signedOut := newBrowser(t, handler)
	expect(t, signedOut.do(http.MethodGet, app.R_API_KEYS, nil), http.StatusFound, app.R_LOGIN+"?next="+url.QueryEscape(app.R_API_KEYS), "")
	expect(t, signedOut.do(http.MethodPost, app.R_API_KEYS, form), http.StatusFound, app.R_LOGIN, "")

	noOrg := signIn(t, handler, pool, USER_EMAIL, uuid.Nil)
	expect(t, noOrg.do(http.MethodPost, app.R_API_KEYS, form), http.StatusUnprocessableEntity, "", "You need to be in an org")

	acme := newOrg(t, pool, "Acme", app.OWNER_ROLE)
	acme.addMember(t, pool, ada)
	elsewhere := signIn(t, handler, pool, USER_EMAIL, acme.id)
	elsewhere.origin = "https://evil.example.com"
	expect(t, elsewhere.do(http.MethodPost, app.R_API_KEYS, form), http.StatusForbidden, "", "")
	if n := in(t, pool, acme.scope, query[int]("select count(*)::int from api_keys"))[0]; n != 0 {
		t.Fatalf("want no keys made, got %d", n)
	}
}
