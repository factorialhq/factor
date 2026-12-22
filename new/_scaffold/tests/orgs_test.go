package tests

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/factorialhq/factor/auth"
	"github.com/factorialhq/factor/auth/login"
	"github.com/factorialhq/factor/mail"
	"scaffold/internal/app"
	"scaffold/internal/migrations"

	"github.com/aarondl/opt/omit"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ORG_TABLES are every org-owned table, which row level security keeps to the transaction's org
var ORG_TABLES = []string{"orgs", "memberships", "roles", "permissions", "role_permissions", "api_keys", "user_api_keys", "notes"}

// newOrgApp is the app's router on a fresh database, and a pool on it
func newOrgApp(t *testing.T) (http.Handler, *pgxpool.Pool) {
	t.Helper()
	cfg, pool := newDatabase(t)
	return newRouter(t, cfg, pool, &mail.Fake{}, newStore(t)), pool
}

// try runs fn in a transaction on pool in scope, committed when fn succeeds, and returns what it did
func try[T any](pool *pgxpool.Pool, scope app.OrgScope, fn func(app.Session) (T, error)) (T, error) {
	return app.Tx(app.WithScope(context.Background(), scope), pool, true, fn)
}

// in is try failing the test on an error
func in[T any](t *testing.T, pool *pgxpool.Pool, scope app.OrgScope, fn func(app.Session) (T, error)) T {
	t.Helper()
	v, err := try(pool, scope, fn)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func exec(sql string, args ...any) func(app.Session) (int64, error) {
	return func(s app.Session) (int64, error) {
		tag, err := s.Querier().Exec(s.Context(), sql, args...)
		return tag.RowsAffected(), err
	}
}

func query[T any](sql string, args ...any) func(app.Session) ([]T, error) {
	return func(s app.Session) ([]T, error) {
		rows, err := s.Querier().Query(s.Context(), sql, args...)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, pgx.RowTo[T])
	}
}

// code is err's Postgres error code, "" for none
func code(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

type org struct {
	id     uuid.UUID
	roleId uuid.UUID
	scope  app.OrgScope
}

// newOrg adds an org named name, its permissions rows, and its role roleName holding permissions
func newOrg(t *testing.T, pool *pgxpool.Pool, name string, roleName string, permissions ...app.Permission) org {
	t.Helper()
	o := org{id: uuid.Must(uuid.NewV7())}
	o.scope = app.OrgScope{OrgId: o.id}
	// an org is made in a transaction scoped to it, as the policies only let its own be written
	o.roleId = in(t, pool, o.scope, func(s app.Session) (uuid.UUID, error) {
		if _, err := s.Querier().Exec(s.Context(), "insert into orgs(id, name) values ($1, $2)", o.id, name); err != nil {
			return uuid.Nil, err
		}
		if err := app.EnsurePermissions(s); err != nil {
			return uuid.Nil, err
		}
		roles, err := auth.PostgresAccess{}.RolesCreate(s, []auth.RoleCreate{{Name: roleName}})
		if err != nil {
			return uuid.Nil, err
		}
		names := make([]string, len(permissions))
		for i, p := range permissions {
			names[i] = string(p)
		}
		_, err = auth.PostgresAccess{}.RolesLinkPermissions(s, []uuid.UUID{roles[0].Id}, names, true)
		return roles[0].Id, err
	})
	return o
}

func (o org) addMember(t *testing.T, pool *pgxpool.Pool, user uuid.UUID) {
	t.Helper()
	in(t, pool, o.scope, exec("insert into memberships(user_id, role_id) values ($1, $2)", user, o.roleId))
}

// addNote adds the org a note titled title, with body
func (o org) addNote(t *testing.T, pool *pgxpool.Pool, title string, body string) uuid.UUID {
	t.Helper()
	ids := in(t, pool, o.scope, query[uuid.UUID]("insert into notes(title, body) values ($1, $2) returning id", title, body))
	return ids[0]
}

// user is the id of the user with email, added if missing. Users are global: no org needed.
func user(t *testing.T, pool *pgxpool.Pool, email string) uuid.UUID {
	t.Helper()
	return in(t, pool, app.OrgScope{}, func(s app.Session) (uuid.UUID, error) {
		existing, err := auth.Postgres{}.UserByEmail(s, email)
		if !errors.Is(err, auth.ErrUserNotFound) {
			return existing.Id, err
		}
		created, err := auth.Postgres{}.UsersCreate(s, []auth.UserCreate{{Email: email}})
		if err != nil {
			return uuid.Nil, err
		}
		return created[0].Id, nil
	})
}

// signIn is a browser signed in as email, its login session working in org, uuid.Nil for none picked
func signIn(t *testing.T, handler http.Handler, pool *pgxpool.Pool, email string, org uuid.UUID) *browser {
	t.Helper()
	key, err := login.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	in(t, pool, app.OrgScope{}, func(s app.Session) (int64, error) {
		if _, err := (auth.Postgres{}).LoginSessionCreate(s, key, email, time.Hour); err != nil || org == uuid.Nil {
			return 0, err
		}
		return exec("update login_sessions set org_id = $1 where session_key = $2", org, key)(s)
	})
	b := newBrowser(t, handler)
	b.cookies[login.SESSION_COOKIE] = &http.Cookie{Name: login.SESSION_COOKIE, Value: key}
	return b
}

// the app's connections are a role row level security holds, whoever the database URL signs in as
func TestAppRoleDoesNotBypassRls(t *testing.T) {
	t.Parallel()
	_, pool := newDatabase(t)
	var role string
	var superuser, bypass bool
	err := pool.QueryRow(context.Background(), `select current_user, rolsuper, rolbypassrls from pg_roles
		where rolname = current_user`).Scan(&role, &superuser, &bypass)
	if err != nil || role != migrations.APP_ROLE || superuser || bypass {
		t.Fatalf("want the app on %s, no superuser or BYPASSRLS, got %s, %v, %v (%v)", migrations.APP_ROLE, role, superuser, bypass, err)
	}
	var owned int
	err = pool.QueryRow(context.Background(), `select count(*) from pg_tables where schemaname = $1 and tableowner = current_user`,
		migrations.SCHEMA).Scan(&owned)
	if err != nil || owned != 0 {
		t.Fatalf("want the app's role to own no table, owns %d (%v)", owned, err)
	}
	unprotected, err := pgx.CollectRows(must(pool.Query(context.Background(), `select relname::text from pg_class
		where relnamespace = $1::regnamespace and relname::text = any($2) and not relrowsecurity`,
		migrations.SCHEMA, ORG_TABLES)), pgx.RowTo[string])
	if err != nil || len(unprotected) != 0 {
		t.Fatalf("want row level security enabled on every org-owned table, not on %v (%v)", unprotected, err)
	}
	// schema/app/app_role.sql grants on the tables made before it: one a later file adds would be out of the app's reach
	ungranted, err := pgx.CollectRows(must(pool.Query(context.Background(), `select relname::text from pg_class
		where relnamespace = $1::regnamespace and relkind in ('r', 'p') and relname != 'db_migrations'
			and not (has_table_privilege(oid, 'select') and has_table_privilege(oid, 'insert')
				and has_table_privilege(oid, 'update') and has_table_privilege(oid, 'delete'))`,
		migrations.SCHEMA)), pgx.RowTo[string])
	if err != nil || len(ungranted) != 0 {
		t.Fatalf("want the app's role to read and write every table, not %v: keep app_role.sql last in schema_order.yaml (%v)", ungranted, err)
	}
	var migrationsGranted bool
	err = pool.QueryRow(context.Background(), `select has_table_privilege($1::regnamespace::text || '.db_migrations',
		'select, insert, update, delete')`, migrations.SCHEMA).Scan(&migrationsGranted)
	if err != nil || migrationsGranted {
		t.Fatalf("want the app's role kept off db_migrations, got %v (%v)", migrationsGranted, err)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// a user in one org reads and writes none of another's rows, and can't point theirs at the other's
func TestOrgsDontSeeEachOther(t *testing.T) {
	t.Parallel()
	handler, pool := newOrgApp(t)
	ada, bob := user(t, pool, USER_EMAIL), user(t, pool, "bob@example.com")
	acme := newOrg(t, pool, "Acme", "member", app.NotesRead)
	bolt := newOrg(t, pool, "Bolt", "member", app.NotesRead)
	acme.addMember(t, pool, ada)
	bolt.addMember(t, pool, bob)
	acme.addNote(t, pool, "Acme", "acme's plan")
	boltNote := bolt.addNote(t, pool, "Bolt", "bolt's plan")
	inAcme := app.OrgScope{User: auth.User{Id: ada}, OrgId: acme.id}

	if notes := in(t, pool, inAcme, query[string]("select body from notes")); !slices.Equal(notes, []string{"acme's plan"}) {
		t.Fatalf("want only Acme's notes, got %v", notes)
	}
	if orgs := in(t, pool, inAcme, query[uuid.UUID]("select id from orgs")); !slices.Equal(orgs, []uuid.UUID{acme.id}) {
		t.Fatalf("want only Acme, got %v", orgs)
	}
	roles := in(t, pool, inAcme, func(s app.Session) ([]auth.Role, error) { return auth.PostgresAccess{}.RolesAll(s) })
	if len(roles) != 1 || roles[0].Id != acme.roleId {
		t.Fatalf("want only Acme's role, got %+v", roles)
	}
	members := in(t, pool, inAcme, query[uuid.UUID]("select user_id from memberships"))
	if !slices.Equal(members, []uuid.UUID{ada}) {
		t.Fatalf("want only Acme's members, got %v", members)
	}

	// writing Bolt's rows: an insert is refused, updates and deletes find nothing
	_, err := try(pool, inAcme, exec("insert into notes(org_id, title, body) values ($1, 'planted', 'planted')", bolt.id))
	if code(err) != "42501" {
		t.Fatalf("want a row level security refusal inserting into Bolt, got %v", err)
	}
	_, err = try(pool, inAcme, exec("insert into memberships(org_id, user_id, role_id) values ($1, $2, $3)", bolt.id, ada, bolt.roleId))
	if code(err) != "42501" {
		t.Fatalf("want a row level security refusal joining Bolt, got %v", err)
	}
	for _, sql := range []string{"update notes set body = 'taken' where id = $1", "delete from notes where id = $1"} {
		if n := in(t, pool, inAcme, exec(sql, boltNote)); n != 0 {
			t.Fatalf("%s: want Bolt's note untouched, changed %d", sql, n)
		}
	}
	renamed := in(t, pool, inAcme, func(s app.Session) ([]auth.Role, error) {
		return auth.PostgresAccess{}.RolesUpdate(s, []auth.RoleUpdate{{Id: bolt.roleId, Name: omit.From("hijacked")}})
	})
	if len(renamed) != 0 {
		t.Fatalf("want Bolt's role untouched, got %+v", renamed)
	}
	// foreign keys don't see row level security, so they keep a row's references in its org: Bolt's role and
	// permission can't be Acme's
	_, err = try(pool, inAcme, exec("insert into memberships(user_id, role_id) values ($1, $2)", bob, bolt.roleId))
	if code(err) != "23503" {
		t.Fatalf("want Acme's member refused Bolt's role, got %v", err)
	}
	boltPermission := in(t, pool, bolt.scope, query[uuid.UUID]("select id from permissions"))[0]
	_, err = try(pool, inAcme, exec("insert into role_permissions(role_id, permission_id) values ($1, $2)", acme.roleId, boltPermission))
	if code(err) != "23503" {
		t.Fatalf("want Acme's role refused Bolt's permission, got %v", err)
	}

	if notes := in(t, pool, bolt.scope, query[string]("select body from notes")); !slices.Equal(notes, []string{"bolt's plan"}) {
		t.Fatalf("want Bolt's notes as they were, got %v", notes)
	}
	page := signIn(t, handler, pool, USER_EMAIL, acme.id).do(http.MethodGet, app.R_NOTES, nil)
	expect(t, page, http.StatusOK, "", "acme&#39;s plan")
	// or Back would show it after signing out
	if got := page.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("want the notes page never stored, got Cache-Control %q", got)
	}
	if strings.Contains(page.Body.String(), "bolt") {
		t.Fatalf("want none of Bolt's notes on Acme's page: %s", page.Body.String())
	}
}

// a transaction with no org sees no org's rows and writes none, the user's own memberships aside
func TestNoOrgSeesNothing(t *testing.T) {
	t.Parallel()
	handler, pool := newOrgApp(t)
	ada, bob := user(t, pool, USER_EMAIL), user(t, pool, "bob@example.com")
	acme := newOrg(t, pool, "Acme", "member", app.NotesRead)
	acme.addMember(t, pool, ada)
	acme.addMember(t, pool, bob)
	acme.addNote(t, pool, "Acme", "acme's plan")
	token, err := auth.NewApiKeyToken("sc_")
	if err != nil {
		t.Fatal(err)
	}
	in(t, pool, acme.scope, func(s app.Session) ([]auth.UserApiKey, error) {
		return auth.PostgresAccess{}.UserApiKeysCreate(s, []auth.UserApiKeyCreate{{UserId: ada, Token: token, Description: "ci"}})
	})

	count := func(scope app.OrgScope, table string) int {
		return in(t, pool, scope, query[int]("select count(*)::int from "+table))[0]
	}
	signedIn := app.OrgScope{User: auth.User{Id: ada}}
	for _, table := range ORG_TABLES {
		if n := count(acme.scope, table); n == 0 {
			t.Fatalf("%s: want Acme to see its rows", table)
		}
		if n := count(app.OrgScope{}, table); n != 0 {
			t.Errorf("%s: want no rows without an org, got %d", table, n)
		}
		// a transaction that never set the org at all, on the pool's role
		var n int
		if err := pool.QueryRow(context.Background(), "select count(*) from "+table).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s: want no rows outside a session, got %d (%v)", table, n, err)
		}
		if table == "memberships" {
			continue
		}
		if n := count(signedIn, table); n != 0 {
			t.Errorf("%s: want no rows for a user without an org, got %d", table, n)
		}
	}
	if own := in(t, pool, signedIn, query[uuid.UUID]("select user_id from memberships")); !slices.Equal(own, []uuid.UUID{ada}) {
		t.Fatalf("want a user without an org to see only their own memberships, got %v", own)
	}
	// pkg/auth's schema seeds an admin role in no org: nobody's
	if roles := in(t, pool, acme.scope, query[string]("select name from roles")); !slices.Equal(roles, []string{"member"}) {
		t.Fatalf("want only Acme's role, got %v", roles)
	}

	// refused by the not null on org_id, or the policy
	_, err = try(pool, app.OrgScope{}, exec("insert into notes(title, body) values ('orphan', 'orphan')"))
	if c := code(err); c != "23502" && c != "42501" {
		t.Fatalf("want a note without an org refused, got %v", err)
	}
	_, err = try(pool, app.OrgScope{}, exec("insert into notes(org_id, title, body) values ($1, 'planted', 'planted')", acme.id))
	if code(err) != "42501" {
		t.Fatalf("want a note in Acme refused without its org, got %v", err)
	}
	if n := in(t, pool, signedIn, exec("update notes set body = 'taken'")); n != 0 {
		t.Fatalf("want no note changed without an org, changed %d", n)
	}

	// signed in with no membership: no org, and no permission
	user(t, pool, "carol@example.com")
	carol := signIn(t, handler, pool, "carol@example.com", uuid.Nil)
	expect(t, carol.do(http.MethodGet, app.R_HOME, nil), http.StatusOK, "", "You aren&#39;t in an org yet.")
	expect(t, carol.do(http.MethodGet, app.R_NOTES, nil), http.StatusForbidden, "", "Missing required permission: notes.read")
}

// one email signs in to several orgs; role names, permission names and API keys repeat across orgs, not within one
func TestSameEmailAndRoleNameInTwoOrgs(t *testing.T) {
	t.Parallel()
	_, pool := newOrgApp(t)
	ada := user(t, pool, USER_EMAIL)
	acme := newOrg(t, pool, "Acme", "member", app.NotesRead)
	bolt := newOrg(t, pool, "Bolt", "member")
	acme.addMember(t, pool, ada)
	bolt.addMember(t, pool, ada)

	orgs := in(t, pool, app.OrgScope{User: auth.User{Id: ada}}, query[uuid.UUID]("select org_id from memberships order by org_id"))
	if !slices.Equal(orgs, []uuid.UUID{acme.id, bolt.id}) {
		t.Fatalf("want %s a member of both orgs, got %v", USER_EMAIL, orgs)
	}
	// working in an org, their memberships elsewhere are out of sight
	for _, o := range []org{acme, bolt} {
		scope := app.OrgScope{User: auth.User{Id: ada}, OrgId: o.id}
		if orgs := in(t, pool, scope, query[uuid.UUID]("select org_id from memberships")); !slices.Equal(orgs, []uuid.UUID{o.id}) {
			t.Fatalf("want only the membership in %s, got %v", o.id, orgs)
		}
	}
	_, err := try(pool, acme.scope, func(s app.Session) ([]auth.Role, error) {
		return auth.PostgresAccess{}.RolesCreate(s, []auth.RoleCreate{{Name: "member"}})
	})
	if !errors.Is(err, auth.ErrRoleNameTaken) {
		t.Fatalf("want a second member role in Acme refused, got %v", err)
	}
	for _, o := range []org{acme, bolt} {
		names := in(t, pool, o.scope, query[string]("select name from permissions order by name"))
		want := permissionNames(app.PERMISSIONS)
		slices.Sort(want)
		if !slices.Equal(names, want) {
			t.Fatalf("want each org its own %v, got %v", want, names)
		}
	}

	token, err := auth.NewApiKeyToken("sc_")
	if err != nil {
		t.Fatal(err)
	}
	addKey := func(s app.Session) ([]auth.UserApiKey, error) {
		return auth.PostgresAccess{}.UserApiKeysCreate(s, []auth.UserApiKeyCreate{{UserId: ada, Token: token, Description: "ci"}})
	}
	in(t, pool, acme.scope, addKey)
	in(t, pool, bolt.scope, addKey)
	if _, err := try(pool, acme.scope, addKey); code(err) != "23505" {
		t.Fatalf("want a key's hash unique within its org, got %v", err)
	}
}

// what a user may do is what their membership's role holds, in the org their login session works in
func TestPermissionsComeFromTheMembershipRole(t *testing.T) {
	t.Parallel()
	handler, pool := newOrgApp(t)
	ada, bob := user(t, pool, USER_EMAIL), user(t, pool, "bob@example.com")
	acme := newOrg(t, pool, "Acme", "member", app.NotesRead)
	bolt := newOrg(t, pool, "Bolt", "member")
	acme.addMember(t, pool, ada)
	bolt.addMember(t, pool, ada)
	bolt.addMember(t, pool, bob)
	acme.addNote(t, pool, "Acme", "acme's plan")

	inAcme := signIn(t, handler, pool, USER_EMAIL, acme.id)
	expect(t, inAcme.do(http.MethodGet, app.R_HOME, nil), http.StatusOK, "", "In Acme")
	expect(t, inAcme.do(http.MethodGet, app.R_NOTES, nil), http.StatusOK, "", "acme&#39;s plan")
	inBolt := signIn(t, handler, pool, USER_EMAIL, bolt.id)
	expect(t, inBolt.do(http.MethodGet, app.R_HOME, nil), http.StatusOK, "", "In Bolt")
	expect(t, inBolt.do(http.MethodGet, app.R_NOTES, nil), http.StatusForbidden, "", "Missing required permission: notes.read")

	// an inactive role grants nothing
	in(t, pool, acme.scope, func(s app.Session) ([]auth.Role, error) {
		return auth.PostgresAccess{}.RolesActive(s, []uuid.UUID{acme.roleId}, false)
	})
	expect(t, inAcme.do(http.MethodGet, app.R_NOTES, nil), http.StatusForbidden, "", "Missing required permission")

	// no org picked, or one they aren't in: their oldest membership's
	expect(t, signIn(t, handler, pool, USER_EMAIL, uuid.Nil).do(http.MethodGet, app.R_HOME, nil), http.StatusOK, "", "In Acme")
	expect(t, signIn(t, handler, pool, "bob@example.com", acme.id).do(http.MethodGet, app.R_HOME, nil), http.StatusOK, "", "In Bolt")
}

// with the database gone, a signed-in browser still gets /health's own answer and the sign-in page
func TestHealthAndLoginNeedNoOrg(t *testing.T) {
	t.Parallel()
	handler, pool := newOrgApp(t)
	user(t, pool, USER_EMAIL)
	ada := signIn(t, handler, pool, USER_EMAIL, uuid.Nil)
	pool.Close()
	if got := ada.do(http.MethodGet, app.R_HEALTH, nil).Code; got != http.StatusServiceUnavailable {
		t.Errorf("health: got %d, want %d", got, http.StatusServiceUnavailable)
	}
	if got := ada.do(http.MethodGet, app.R_LOGIN, nil).Code; got != http.StatusOK {
		t.Errorf("sign-in page: got %d, want %d", got, http.StatusOK)
	}
}
