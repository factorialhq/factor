package auth

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
	"testing"

	"github.com/factorialhq/factor/psql"

	"github.com/aarondl/opt/omit"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// accessPool connects to DATABASE_URL, nil when it isn't set
var accessPool = sync.OnceValues(func() (*pgxpool.Pool, error) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return nil, nil
	}
	return pgxpool.New(context.Background(), url)
})

type accessTx struct {
	ctx context.Context
	tx  pgx.Tx
}

func (s accessTx) Context() context.Context { return s.ctx }
func (s accessTx) Querier() psql.Querier    { return s.tx }

func (s accessTx) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := s.tx.Exec(s.ctx, sql, args...); err != nil {
		t.Fatal(err)
	}
}

/*
accessSession is a transaction holding the schema/ tables in a schema of its own, rolled back after the test, so it
leaves nothing behind and needs no database of its own
*/
func accessSession(t *testing.T) accessTx {
	t.Helper()
	t.Parallel()
	pool, err := accessPool()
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
	s := accessTx{ctx: ctx, tx: tx}
	schema := pgx.Identifier{"auth_access_" + uuid.NewString()}.Sanitize()
	s.exec(t, "create schema "+schema)
	s.exec(t, "set local search_path to "+schema)
	for _, file := range RenderFiles() {
		s.exec(t, file.Content)
	}
	return s
}

// noErr(f())(t) is f's value, failing the test on its error
func noErr[T any](v T, err error) func(t *testing.T) T {
	return func(t *testing.T) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func addUser(t *testing.T, s accessTx, email string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := s.tx.QueryRow(s.ctx, "insert into users(email, name) values ($1, $1) returning id", email).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// orgKeyByToken is the valid ORG key token is, found as the app finds it: by ApiKeyMatches, or ErrApiKeyNotFound
func orgKeyByToken(s accessTx, token string) (ApiKey, error) {
	keys, err := psql.Scan[ApiKey](s, psql.Select(ApiKeyColumns("a")...).From(psql.Raw("api_keys")).As("a").
		Where(ApiKeyMatches("a", token, ApiKeyTypeOrg)...))
	if err != nil {
		return ApiKey{}, err
	}
	if len(keys) == 0 {
		return ApiKey{}, ErrApiKeyNotFound
	}
	return keys[0], nil
}

func TestOrgApiKeys(t *testing.T) {
	s := accessSession(t)
	store := PostgresAccess{}
	tokens := []string{noErr(NewApiKeyToken("org_"))(t), noErr(NewApiKeyToken("org_"))(t)}
	given := uuid.New()
	keys := noErr(store.OrgApiKeysCreate(s, []OrgApiKeyCreate{
		{Token: tokens[0], Description: "first"},
		{Id: given, Token: tokens[1], Description: "second"},
	}))(t)
	if len(keys) != 2 || keys[0].Description != "first" || keys[1].Id != given || keys[1].KeyType != ApiKeyTypeOrg {
		t.Fatalf("created %+v", keys)
	}

	found := noErr(orgKeyByToken(s, tokens[0]))(t)
	if found.Id != keys[0].Id {
		t.Fatalf("found %+v, want %s", found, keys[0].Id)
	}
	if _, err := orgKeyByToken(s, "org_unknown"); !errors.Is(err, ErrApiKeyNotFound) {
		t.Fatalf("unknown token: %v", err)
	}
	if _, err := store.UserApiKeyByToken(s, tokens[0]); !errors.Is(err, ErrApiKeyNotFound) {
		t.Fatalf("an ORG key logs in as a user: %v", err)
	}

	if n := noErr(store.ApiKeysRevoke(s, []uuid.UUID{keys[0].Id}))(t); n != 1 {
		t.Fatalf("revoked %d", n)
	}
	if n := noErr(store.ApiKeysRevoke(s, []uuid.UUID{keys[0].Id}))(t); n != 0 {
		t.Fatalf("revoked again %d", n)
	}
	if _, err := orgKeyByToken(s, tokens[0]); !errors.Is(err, ErrApiKeyNotFound) {
		t.Fatalf("revoked key: %v", err)
	}
	got := noErr(store.ApiKeysGet(s, []uuid.UUID{keys[0].Id, keys[1].Id}))(t)
	revoked := slices.IndexFunc(got, func(k ApiKey) bool { return k.Id == keys[0].Id })
	if len(got) != 2 || revoked < 0 || !got[revoked].RevokedAt.IsValue() {
		t.Fatalf("got %+v", got)
	}

	s.exec(t, "update api_keys set created_at = now() - interval '2 days', expires_at = now() - interval '1 day' where id = $1", keys[1].Id)
	if _, err := orgKeyByToken(s, tokens[1]); !errors.Is(err, ErrApiKeyNotFound) {
		t.Fatalf("expired key: %v", err)
	}
}

func TestUserApiKeys(t *testing.T) {
	s := accessSession(t)
	store := PostgresAccess{}
	alice, bob := addUser(t, s, "alice@example.com"), addUser(t, s, "bob@example.com")
	tokens := []string{noErr(NewApiKeyToken("usr_"))(t), noErr(NewApiKeyToken("usr_"))(t)}
	keys := noErr(store.UserApiKeysCreate(s, []UserApiKeyCreate{
		{UserId: alice, Token: tokens[0], Description: "alice's"},
		{UserId: bob, Token: tokens[1], Description: "bob's"},
	}))(t)
	if len(keys) != 2 || keys[0].UserId != alice || keys[1].UserId != bob || keys[1].Description != "bob's" {
		t.Fatalf("created %+v", keys)
	}
	s.exec(t, "update api_keys set created_at = now() - interval '1 hour' where id = $1", keys[0].ApiKeyId)
	list := noErr(store.UserApiKeysList(s))(t)
	if len(list) != 2 || list[0].Id != keys[1].Id || list[1].Id != keys[0].Id {
		t.Fatalf("list %+v, want newest first", list)
	}
	got := noErr(store.UserApiKeysGet(s, []uuid.UUID{keys[0].Id}))(t)
	if len(got) != 1 || got[0].ApiKeyId != keys[0].ApiKeyId {
		t.Fatalf("got %+v", got)
	}

	holder := noErr(store.UserApiKeyByToken(s, tokens[0]))(t)
	if holder != (UserApiKeyHolder{UserId: alice, TimeZone: "UTC", UserApiKeyId: keys[0].Id}) {
		t.Fatalf("holder %+v", holder)
	}
	if _, err := orgKeyByToken(s, tokens[0]); !errors.Is(err, ErrApiKeyNotFound) {
		t.Fatalf("a USER key logs in as an org: %v", err)
	}
	s.exec(t, "update users set active = false where id = $1", alice)
	if _, err := store.UserApiKeyByToken(s, tokens[0]); !errors.Is(err, ErrApiKeyNotFound) {
		t.Fatalf("inactive user's key: %v", err)
	}
	noErr(store.ApiKeysRevoke(s, []uuid.UUID{keys[1].ApiKeyId}))(t)
	if _, err := store.UserApiKeyByToken(s, tokens[1]); !errors.Is(err, ErrApiKeyNotFound) {
		t.Fatalf("revoked key: %v", err)
	}
}

// a page of keys is the newest, a user's or everyone's, and goes on before the last one seen
func TestUserApiKeysPage(t *testing.T) {
	s := accessSession(t)
	store := PostgresAccess{}
	alice, bob := addUser(t, s, "alice@example.com"), addUser(t, s, "bob@example.com")
	var creates []UserApiKeyCreate
	for _, user := range []uuid.UUID{alice, bob, alice} {
		creates = append(creates, UserApiKeyCreate{UserId: user, Token: noErr(NewApiKeyToken("usr_"))(t), Description: "key"})
	}
	keys := noErr(store.UserApiKeysCreate(s, creates))(t)
	for name, c := range map[string]struct {
		q    UserApiKeysQuery
		want []uuid.UUID
	}{
		"everyone's":   {UserApiKeysQuery{Limit: 5}, []uuid.UUID{keys[2].Id, keys[1].Id, keys[0].Id}},
		"alice's":      {UserApiKeysQuery{UserId: alice, Limit: 5}, []uuid.UUID{keys[2].Id, keys[0].Id}},
		"the newest":   {UserApiKeysQuery{Limit: 1}, []uuid.UUID{keys[2].Id}},
		"the next":     {UserApiKeysQuery{Limit: 1, Before: keys[2].ApiKeyId}, []uuid.UUID{keys[1].Id}},
		"alice's next": {UserApiKeysQuery{UserId: alice, Limit: 1, Before: keys[2].ApiKeyId}, []uuid.UUID{keys[0].Id}},
	} {
		var got []uuid.UUID
		for _, key := range noErr(store.UserApiKeysPage(s, c.q))(t) {
			got = append(got, key.Id)
		}
		if !slices.Equal(got, c.want) {
			t.Fatalf("%s: got %v, want %v", name, got, c.want)
		}
	}
}

// signing in records when the key was used, not again until that's ApiKeyUseInterval old, and only that key's
func TestUserApiKeySignIn(t *testing.T) {
	s := accessSession(t)
	store := PostgresAccess{}
	alice := addUser(t, s, "alice@example.com")
	tokens := []string{noErr(NewApiKeyToken("usr_"))(t), noErr(NewApiKeyToken("usr_"))(t)}
	keys := noErr(store.UserApiKeysCreate(s, []UserApiKeyCreate{
		{UserId: alice, Token: tokens[0], Description: "used"},
		{UserId: alice, Token: tokens[1], Description: "unused"},
	}))(t)
	// age is how many seconds ago key i was used, -1 for never
	age := func(i int) int {
		t.Helper()
		var seconds int
		if err := s.tx.QueryRow(s.ctx, "select coalesce(extract(epoch from now() - last_used_at)::int, -1) from api_keys where id = $1",
			keys[i].ApiKeyId).Scan(&seconds); err != nil {
			t.Fatal(err)
		}
		return seconds
	}
	noErr(store.UserApiKeyByToken(s, tokens[0]))(t)
	if age(0) != -1 {
		t.Fatal("looking a key up counted as using it")
	}
	holder := noErr(store.UserApiKeySignIn(s, tokens[0]))(t)
	if holder.UserId != alice || holder.UserApiKeyId != keys[0].Id || age(0) != 0 || age(1) != -1 {
		t.Fatalf("holder %+v, used %d and %d seconds ago", holder, age(0), age(1))
	}
	for _, c := range []struct{ before, after int }{{30, 30}, {90, 0}} {
		s.exec(t, "update api_keys set last_used_at = now() - make_interval(secs => $2) where id = $1", keys[0].ApiKeyId, c.before)
		noErr(store.UserApiKeySignIn(s, tokens[0]))(t)
		if got := age(0); got != c.after {
			t.Fatalf("used %d seconds ago, then signed in: want %d, got %d", c.before, c.after, got)
		}
	}
	noErr(store.ApiKeysRevoke(s, []uuid.UUID{keys[1].ApiKeyId}))(t)
	if _, err := store.UserApiKeySignIn(s, tokens[1]); !errors.Is(err, ErrApiKeyNotFound) || age(1) != -1 {
		t.Fatalf("revoked key: %v, used %d seconds ago", err, age(1))
	}
}

func TestRoles(t *testing.T) {
	s := accessSession(t)
	store := PostgresAccess{}
	given := uuid.New()
	roles := noErr(store.RolesCreate(s, []RoleCreate{
		{Name: "operator", Description: omit.From("runs work orders")},
		{Id: given, Name: "viewer"},
	}))(t)
	if len(roles) != 2 || roles[0].Name != "operator" || roles[0].Description != "runs work orders" || !roles[0].Active ||
		roles[1].Id != given || roles[1].Description != "give a short description" {
		t.Fatalf("created %+v", roles)
	}
	if blank := noErr(store.RolesCreate(s, []RoleCreate{{Name: "blank", Description: omit.From("")}}))(t); blank[0].Description != "" {
		t.Fatalf("set empty description %q", blank[0].Description)
	}
	if _, err := store.RolesCreate(s, []RoleCreate{{Name: "admin"}}); !errors.Is(err, ErrRoleNameTaken) {
		t.Fatalf("duplicate name: %v", err)
	}
}

func TestRolesUpdate(t *testing.T) {
	s := accessSession(t)
	store := PostgresAccess{}
	roles := noErr(store.RolesCreate(s, []RoleCreate{{Name: "operator"}, {Name: "viewer"}}))(t)
	updated := noErr(store.RolesUpdate(s, []RoleUpdate{
		{Id: roles[0].Id, Name: omit.From("lead"), NewUserDefault: omit.From(true)},
		{Id: uuid.New(), Name: omit.From("missing")},
	}))(t)
	if len(updated) != 1 || updated[0].Name != "lead" || !updated[0].NewUserDefault || updated[0].Description != roles[0].Description {
		t.Fatalf("updated %+v", updated)
	}
	if _, err := store.RolesUpdate(s, []RoleUpdate{{Id: roles[1].Id, Name: omit.From("lead")}}); !errors.Is(err, ErrRoleNameTaken) {
		t.Fatalf("rename to a taken name: %v", err)
	}
}

func TestRolesActiveAndGet(t *testing.T) {
	s := accessSession(t)
	store := PostgresAccess{}
	roles := noErr(store.RolesCreate(s, []RoleCreate{{Name: "operator"}, {Name: "viewer"}}))(t)
	if _, err := store.RolesUpdate(s, []RoleUpdate{{Id: roles[0].Id}, {Id: roles[0].Id}}); err == nil {
		t.Fatal("a role updated twice in one call")
	}
	noErr(store.RolesActive(s, []uuid.UUID{roles[0].Id, roles[0].Id}, false))(t)
	got := noErr(store.RolesGet(s, []uuid.UUID{roles[0].Id, roles[1].Id}))(t)
	slices.SortFunc(got, func(a, b Role) int { return len(b.Name) - len(a.Name) })
	if len(got) != 2 || got[0].Active || !got[1].Active {
		t.Fatalf("got %+v", got)
	}
	all := noErr(store.RolesAll(s))(t)
	if len(all) != 3 || !slices.ContainsFunc(all, func(r Role) bool { return r.Name == "admin" }) {
		t.Fatalf("all %+v", all)
	}
}

func TestRolesLinkPermissions(t *testing.T) {
	s := accessSession(t)
	store := PostgresAccess{}
	if err := store.PermissionsEnsure(s, []string{"PARTS", "ADMIN_ONLY", "PARTS"}); err != nil {
		t.Fatal(err)
	}
	if err := store.PermissionsEnsure(s, []string{"PARTS", "INVENTORY"}); err != nil {
		t.Fatal(err)
	}
	permissions := noErr(store.PermissionsAll(s))(t)
	names := make([]string, len(permissions))
	for i, p := range permissions {
		names[i] = p.Name
	}
	if fmt.Sprint(names) != "[ADMIN_ONLY INVENTORY PARTS]" {
		t.Fatalf("permissions %v", names)
	}

	roles := noErr(store.RolesCreate(s, []RoleCreate{{Name: "operator"}, {Name: "viewer"}}))(t)
	ids := []uuid.UUID{roles[0].Id, roles[1].Id}
	if n := noErr(store.RolesLinkPermissions(s, ids, []string{"PARTS", "INVENTORY", "UNKNOWN"}, true))(t); n != 4 {
		t.Fatalf("linked %d", n)
	}
	if n := noErr(store.RolesLinkPermissions(s, ids, []string{"PARTS"}, true))(t); n != 0 {
		t.Fatalf("linked again %d", n)
	}
	if n := noErr(store.RolesLinkPermissions(s, ids[1:], []string{"PARTS"}, false))(t); n != 1 {
		t.Fatalf("unlinked %d", n)
	}
	held := noErr(store.RolePermissions(s, ids))(t)
	got := []string{}
	for _, rp := range held {
		got = append(got, fmt.Sprintf("%s:%s", map[uuid.UUID]string{ids[0]: "operator", ids[1]: "viewer"}[rp.RoleId], rp.PermissionName))
	}
	slices.Sort(got)
	if fmt.Sprint(got) != "[operator:INVENTORY operator:PARTS viewer:INVENTORY]" {
		t.Fatalf("role permissions %v", got)
	}
}

// heldBy is the role's permission names, sorted
func heldBy(t *testing.T, s accessTx, role uuid.UUID) []string {
	t.Helper()
	names := []string{}
	for _, rp := range noErr(PostgresAccess{}.RolePermissions(s, []uuid.UUID{role}))(t) {
		names = append(names, rp.PermissionName)
	}
	return names
}

func TestSeedPermissions(t *testing.T) {
	s := accessSession(t)
	store := PostgresAccess{}
	other := noErr(store.RolesCreate(s, []RoleCreate{{Name: "operator"}}))(t)[0]
	all := noErr(store.RolesAll(s))(t)
	adminId := all[slices.IndexFunc(all, func(r Role) bool { return r.Name == "admin" })].Id
	for range 2 {
		if err := store.SeedPermissions(s, []string{"PARTS", "ADMIN_ONLY"}, "admin"); err != nil {
			t.Fatal(err)
		}
	}
	if got := heldBy(t, s, adminId); fmt.Sprint(got) != "[ADMIN_ONLY PARTS]" {
		t.Fatalf("admin holds %v", got)
	}
	// a permission the app adds later reaches the role too, and no other role gets any
	if err := store.SeedPermissions(s, []string{"PARTS", "ADMIN_ONLY", "INVENTORY"}, "admin"); err != nil {
		t.Fatal(err)
	}
	if got := heldBy(t, s, adminId); fmt.Sprint(got) != "[ADMIN_ONLY INVENTORY PARTS]" {
		t.Fatalf("admin holds %v", got)
	}
	if got := heldBy(t, s, other.Id); len(got) != 0 {
		t.Fatalf("operator holds %v", got)
	}
	if err := store.SeedPermissions(s, []string{"PARTS"}, "missing"); err == nil {
		t.Fatal("seeded a role that doesn't exist")
	}
}

func TestUserRoles(t *testing.T) {
	s := accessSession(t)
	store := PostgresAccess{}
	roles := noErr(store.RolesCreate(s, []RoleCreate{{Name: "operator"}, {Name: "viewer"}}))(t)
	alice, bob := addUser(t, s, "alice@example.com"), addUser(t, s, "bob@example.com")
	links := func() string {
		rows := noErr(psql.Scan[struct {
			Email string `db:"email"`
			Name  string `db:"name"`
		}](s, psql.Select(psql.QI("u", "email"), psql.QI("r", "name")).From(psql.Raw("user_roles")).As("ur").
			Join(psql.Raw("users")).As("u").On(psql.QI("u", "id").EQ(psql.QI("ur", "user_id"))).
			Join(psql.Raw("roles")).As("r").On(psql.QI("r", "id").EQ(psql.QI("ur", "role_id"))).
			OrderBy(psql.Order{Expr: psql.QI("u", "email")}, psql.Order{Expr: psql.QI("r", "name")})))(t)
		got := []string{}
		for _, row := range rows {
			got = append(got, row.Email[:len(row.Email)-len("@example.com")]+":"+row.Name)
		}
		return fmt.Sprint(got)
	}

	if n := noErr(store.UserRolesAdd(s, []uuid.UUID{alice, bob}, []uuid.UUID{roles[0].Id, roles[1].Id}))(t); n != 2 {
		t.Fatalf("added %d", n)
	}
	if _, err := store.UserRolesAdd(s, []uuid.UUID{alice}, []uuid.UUID{}); err == nil {
		t.Fatal("added pairs of uneven lists")
	}
	if links() != "[alice:operator bob:viewer]" {
		t.Fatalf("links %s", links())
	}

	both := []uuid.UUID{roles[0].Id, roles[1].Id}
	if n := noErr(store.UserRolesLink(s, []uuid.UUID{alice, bob}, both, true))(t); n != 2 {
		t.Fatalf("linked %d, want the 2 missing pairs", n)
	}
	if n := noErr(store.UserRolesLink(s, []uuid.UUID{bob}, nil, true))(t); n != 0 {
		t.Fatalf("linked no roles %d", n)
	}
	if n := noErr(store.UserRolesLink(s, []uuid.UUID{bob}, both[:1], false))(t); n != 1 {
		t.Fatalf("unlinked %d", n)
	}
	if links() != "[alice:operator alice:viewer bob:viewer]" {
		t.Fatalf("links %s", links())
	}
}

func TestUserHasPermission(t *testing.T) {
	s := accessSession(t)
	store := PostgresAccess{}
	if err := store.PermissionsEnsure(s, []string{"PARTS", "INVENTORY"}); err != nil {
		t.Fatal(err)
	}
	roles := noErr(store.RolesCreate(s, []RoleCreate{{Name: "operator"}, {Name: "stocker"}}))(t)
	noErr(store.RolesLinkPermissions(s, []uuid.UUID{roles[0].Id}, []string{"PARTS"}, true))(t)
	noErr(store.RolesLinkPermissions(s, []uuid.UUID{roles[1].Id}, []string{"INVENTORY", "PARTS"}, true))(t)
	user := addUser(t, s, "op@example.com")
	noErr(store.UserRolesLink(s, []uuid.UUID{user}, []uuid.UUID{roles[0].Id, roles[1].Id}, true))(t)

	has := func(permission string) bool { return noErr(store.UserHasPermission(s, user, permission))(t) }
	if !has("PARTS") || !has("INVENTORY") || has("ADMIN_ONLY") {
		t.Fatal("holds the wrong permissions")
	}
	if got := noErr(store.UserPermissions(s, user))(t); fmt.Sprint(got) != "[INVENTORY PARTS]" {
		t.Fatalf("permissions %v, want each once", got)
	}

	// an inactive role grants nothing, though another active one still grants what they share
	noErr(store.RolesActive(s, []uuid.UUID{roles[1].Id}, false))(t)
	if !has("PARTS") || has("INVENTORY") {
		t.Fatal("an inactive role still grants")
	}

	// an inactive user holds nothing, except to a query that doesn't join users
	s.exec(t, "update users set active = false where id = $1", user)
	if has("PARTS") || len(noErr(store.UserPermissions(s, user))(t)) != 0 {
		t.Fatal("an inactive user still holds permissions")
	}
	holders := noErr(psql.Scan[struct {
		UserId uuid.UUID `db:"user_id"`
	}](s, HeldPermissionsFrom(psql.Select(psql.QI("x_ur", "user_id")), "x_", false).
		Where(psql.QI("x_p", "name").EQ(psql.Arg("PARTS")))))(t)
	if len(holders) != 1 || holders[0].UserId != user {
		t.Fatalf("holders %+v", holders)
	}
}

// a token is its prefix and 32 random bytes, different each time
func TestNewApiKeyToken(t *testing.T) {
	a, b := noErr(NewApiKeyToken("p_"))(t), noErr(NewApiKeyToken("p_"))(t)
	if a == b || len(a) != len("p_")+43 || a[:2] != "p_" {
		t.Fatalf("tokens %q %q", a, b)
	}
}

// an empty token would be a key every empty bearer holds
func TestApiKeysRefuseEmptyTokens(t *testing.T) {
	s := accessSession(t)
	store := PostgresAccess{}
	if _, err := store.OrgApiKeysCreate(s, []OrgApiKeyCreate{{Token: "", Description: "empty"}}); err == nil {
		t.Fatal("want an ORG key without a token refused")
	}
	if _, err := store.UserApiKeyByToken(s, ""); !errors.Is(err, ErrApiKeyNotFound) {
		t.Fatalf("want an empty token not found, got %v", err)
	}

	// one stored before keys refused it matches no empty bearer
	if _, err := s.tx.Exec(s.ctx, "insert into api_keys(key_hash, key_type, description) values ($1, $2, 'empty')", ApiKeyHash(""), ApiKeyTypeOrg); err != nil {
		t.Fatal(err)
	}
	if _, err := orgKeyByToken(s, ""); !errors.Is(err, ErrApiKeyNotFound) {
		t.Fatalf("want a stored empty token not found, got %v", err)
	}
}
