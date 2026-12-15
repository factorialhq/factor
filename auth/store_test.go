package auth

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/factorialhq/factor/pgtestdb"
	"github.com/factorialhq/factor/psql"

	"github.com/aarondl/opt/omit"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// the database these tests share, named by pgtestdb.RunPrefix under this base and kind so a run can sweep what a
// killed one left behind. It holds the schema/ tables; each test rolls its transaction back.
const (
	runBase = "auth_test"
	runKind = "pkgrun"
)

var testPool *pgxpool.Pool

func TestMain(m *testing.M) {
	os.Exit(runTests(m))
}

func runTests(m *testing.M) int {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return m.Run() // the store tests skip
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	defer conn.Close(ctx)
	if err := pgtestdb.DropRuns(ctx, conn, runBase, runKind, false, nil); err != nil {
		fmt.Println(err)
		return 1
	}
	name := pgtestdb.RunName(pgtestdb.RunPrefix(runBase, runKind), "1")
	if _, err := conn.Exec(ctx, "create database "+pgx.Identifier{name}.Sanitize()); err != nil {
		fmt.Println(err)
		return 1
	}
	defer pgtestdb.Drop(ctx, conn, name, nil)
	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	config.ConnConfig.Database = name
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	defer pool.Close()
	for _, file := range RenderFiles() {
		if _, err := pool.Exec(ctx, file.Content); err != nil {
			fmt.Println(file.Name, err)
			return 1
		}
	}
	testPool = pool
	return m.Run()
}

type txSession struct {
	ctx context.Context
	tx  pgx.Tx
}

func (s txSession) Context() context.Context { return s.ctx }
func (s txSession) Querier() psql.Querier    { return s.tx }

// session is a transaction on the test database, rolled back after the test
func session(t *testing.T) txSession {
	t.Helper()
	if testPool == nil {
		t.Skip("DATABASE_URL isn't set")
	}
	ctx := context.Background()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	return txSession{ctx: ctx, tx: tx}
}

// must(f())(t) is f's value, failing the test on its error
func must[T any](v T, err error) func(t *testing.T) T {
	return func(t *testing.T) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

// age moves a session's times back, as if it was made ago and last expired at expiresIn from now
func age(t *testing.T, s txSession, key string, ago, expiresIn time.Duration) {
	t.Helper()
	if _, err := s.tx.Exec(s.ctx, "update login_sessions set created_at = now() - $2::interval, expires_at = now() + $3::interval where session_key = $1", key, ago, expiresIn); err != nil {
		t.Fatal(err)
	}
}

func expiresAt(t *testing.T, s txSession, key string) time.Time {
	t.Helper()
	var at time.Time
	if err := s.tx.QueryRow(s.ctx, "select expires_at from login_sessions where session_key = $1", key).Scan(&at); err != nil {
		t.Fatal(err)
	}
	return at
}

func dbNow(t *testing.T, s txSession) time.Time {
	t.Helper()
	var at time.Time
	if err := s.tx.QueryRow(s.ctx, "select now()").Scan(&at); err != nil {
		t.Fatal(err)
	}
	return at
}

func TestUsersCreateGetUpdate(t *testing.T) {
	t.Parallel()
	s, store := session(t), Postgres{}
	id := uuid.New()
	created := must(store.UsersCreate(s, []UserCreate{
		{Email: "  B@example.com ", Name: "B"},
		{Id: id, Email: "a@example.com", Name: "A", TimeZone: "Europe/Madrid"},
	}))(t)
	if len(created) != 2 || created[1].Id != id || created[0].Id == uuid.Nil {
		t.Fatalf("want both users back in input order, got %+v", created)
	}
	if created[0].Email != "B@example.com" || created[0].TimeZone != "UTC" || !created[0].Active || created[0].LastLoginAt.IsValue() {
		t.Fatalf("want a trimmed email, the UTC default, active and never logged in, got %+v", created[0])
	}
	if created[1].TimeZone != "Europe/Madrid" {
		t.Fatalf("want the zone given, got %q", created[1].TimeZone)
	}

	// emails Go folds together but a C-locale lower() keeps apart: each input gets its own user back.
	// Under a locale that folds them too, the unique index refuses the pair instead
	if pair, err := store.UsersCreate(session(t), []UserCreate{{Email: "É@example.com", Name: "Upper"}, {Email: "é@example.com", Name: "Lower"}}); err == nil {
		if pair[0].Name != "Upper" || pair[1].Name != "Lower" {
			t.Fatalf("want each input's own user back, got %+v", pair)
		}
	}

	// in a transaction of its own, which the failure aborts
	if _, err := store.UsersCreate(session(t), []UserCreate{{Email: "x@example.com", Name: "X", TimeZone: "Mars/Olympus"}}); err == nil {
		t.Fatal("want a zone Postgres doesn't know refused")
	}

	got := must(store.UsersGet(s, []uuid.UUID{id, uuid.New()}))(t)
	if len(got) != 1 || got[0].Name != "A" {
		t.Fatalf("want only the user that exists, got %+v", got)
	}
	byEmail := must(store.UserByEmail(s, " b@EXAMPLE.com"))(t)
	if byEmail.Id != created[0].Id {
		t.Fatalf("want the email matched whatever its case and spaces, got %+v", byEmail)
	}
	if _, err := store.UserByEmail(s, "nobody@example.com"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("want ErrUserNotFound, got %v", err)
	}

	updated := must(store.UsersUpdate(s, []UserUpdate{{Id: id, TimeZone: omit.From("America/Chicago"), Email: omit.From(" a2@example.com")}}))(t)
	if len(updated) != 1 || updated[0].TimeZone != "America/Chicago" || updated[0].Email != "a2@example.com" || updated[0].Name != "A" {
		t.Fatalf("want the zone and trimmed email changed and the name kept, got %+v", updated)
	}
	if _, err := store.UsersUpdate(s, []UserUpdate{{Id: id}, {Id: id}}); err == nil {
		t.Fatal("want a user updated twice refused")
	}
}

func TestLoginSessionCreate(t *testing.T) {
	t.Parallel()
	s, store := session(t), Postgres{}
	users := must(store.UsersCreate(s, []UserCreate{{Email: "active@example.com", Name: "Active"}, {Email: "gone@example.com", Name: "Gone"}}))(t)
	must(store.UsersUpdate(s, []UserUpdate{{Id: users[1].Id, Active: omit.From(false)}}))(t)

	user := must(store.LoginSessionCreate(s, "key-1", " ACTIVE@example.com ", time.Hour))(t)
	if user.Id != users[0].Id || !user.LastLoginAt.IsValue() {
		t.Fatalf("want the user with their last login stamped, got %+v", user)
	}
	if got := expiresAt(t, s, "key-1").Sub(dbNow(t, s)); got != time.Hour {
		t.Fatalf("want the session to expire after the timeout, got %s", got)
	}
	// another device's login keeps the first
	must(store.LoginSessionCreate(s, "key-2", "active@example.com", time.Hour))(t)
	if _, err := store.LoginSessionUser(s, "key-1"); err != nil {
		t.Fatalf("want the first session kept, got %v", err)
	}

	if _, err := store.LoginSessionCreate(s, "key-3", "gone@example.com", time.Hour); !errors.Is(err, ErrUserInactive) {
		t.Fatalf("want ErrUserInactive, got %v", err)
	}
	if _, err := store.LoginSessionCreate(s, "key-4", "nobody@example.com", time.Hour); !errors.Is(err, ErrNoUserWithEmail) {
		t.Fatalf("want ErrNoUserWithEmail, got %v", err)
	}
	if _, err := store.LoginSessionCreate(s, "key-5", "active@example.com", 0); err == nil {
		t.Fatal("want a session without a timeout refused")
	}
}

func TestLoginSessionUserAndDeletes(t *testing.T) {
	t.Parallel()
	s, store := session(t), Postgres{}
	users := must(store.UsersCreate(s, []UserCreate{{Email: "one@example.com", Name: "One", TimeZone: "America/Denver"}, {Email: "two@example.com", Name: "Two"}}))(t)
	for _, key := range []string{"one-a", "one-b", "one-expired"} {
		must(store.LoginSessionCreate(s, key, "one@example.com", time.Hour))(t)
	}
	must(store.LoginSessionCreate(s, "two-a", "two@example.com", time.Hour))(t)
	age(t, s, "one-expired", 2*time.Hour, -time.Minute)

	user := must(store.LoginSessionUser(s, "one-a"))(t)
	if user.Id != users[0].Id || user.TimeZone != "America/Denver" {
		t.Fatalf("want the session's user with their zone, got %+v", user)
	}
	for _, key := range []string{"one-expired", "unknown"} {
		if _, err := store.LoginSessionUser(s, key); !errors.Is(err, ErrLoginSessionNotFound) {
			t.Fatalf("%s: want ErrLoginSessionNotFound, got %v", key, err)
		}
	}

	if purged := must(store.LoginSessionsPurgeExpired(s))(t); purged != 1 {
		t.Fatalf("want the expired session purged, got %d", purged)
	}
	if err := store.LoginSessionDelete(s, "one-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.LoginSessionUser(s, "one-a"); !errors.Is(err, ErrLoginSessionNotFound) {
		t.Fatalf("want the deleted session gone, got %v", err)
	}
	if err := store.LoginSessionsDeleteForUsers(s, []uuid.UUID{users[1].Id}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.LoginSessionUser(s, "two-a"); !errors.Is(err, ErrLoginSessionNotFound) {
		t.Fatalf("want the user's sessions gone, got %v", err)
	}
	if _, err := store.LoginSessionUser(s, "one-b"); err != nil {
		t.Fatalf("want another user's session kept, got %v", err)
	}

	// deactivating ends the sessions, so reactivating doesn't bring them back
	must(store.UsersUpdate(s, []UserUpdate{{Id: users[0].Id, Active: omit.From(false)}}))(t)
	must(store.UsersUpdate(s, []UserUpdate{{Id: users[0].Id, Active: omit.From(true)}}))(t)
	if _, err := store.LoginSessionUser(s, "one-b"); !errors.Is(err, ErrLoginSessionNotFound) {
		t.Fatalf("want deactivation to end the sessions, got %v", err)
	}
}

func TestLoginSessionsRefresh(t *testing.T) {
	t.Parallel()
	s, store := session(t), Postgres{}
	users := must(store.UsersCreate(s, []UserCreate{{Email: "r@example.com", Name: "R"}, {Email: "off@example.com", Name: "Off"}}))(t)
	for _, key := range []string{"fresh", "stale", "capped", "expired"} {
		must(store.LoginSessionCreate(s, key, "r@example.com", 8*time.Hour))(t)
	}
	must(store.LoginSessionCreate(s, "inactive", "off@example.com", 8*time.Hour))(t)
	if _, err := s.tx.Exec(s.ctx, "update users set active = false where id = $1", users[1].Id); err != nil {
		t.Fatal(err)
	}
	age(t, s, "fresh", time.Hour, 7*time.Hour)
	age(t, s, "stale", 6*time.Hour, 2*time.Hour)
	age(t, s, "capped", 20*time.Hour, 2*time.Hour)
	age(t, s, "expired", 9*time.Hour, -time.Minute)
	limits := SessionLimits{Timeout: 8 * time.Hour, Max: 24 * time.Hour}

	valid := must(store.LoginSessionsRefresh(s, []string{"fresh", "stale", "capped", "expired", "inactive", "unknown"}, limits))(t)
	slices.Sort(valid)
	if !slices.Equal(valid, []string{"capped", "fresh", "stale"}) {
		t.Fatalf("want only the live sessions of active users, got %v", valid)
	}
	now := dbNow(t, s)
	if got := expiresAt(t, s, "fresh").Sub(now); got != 7*time.Hour {
		t.Fatalf("want a session under half its timeout old left alone, got %s", got)
	}
	if got := expiresAt(t, s, "stale").Sub(now); got != 8*time.Hour {
		t.Fatalf("want a stale session pushed out to the timeout, got %s", got)
	}
	if got := expiresAt(t, s, "capped").Sub(now); got != 4*time.Hour {
		t.Fatalf("want a session never past max after login, got %s", got)
	}

	if got := must(store.LoginSessionsRefresh(s, nil, limits))(t); len(got) != 0 {
		t.Fatalf("want nothing for no keys, got %v", got)
	}
	if _, err := store.LoginSessionsRefresh(s, []string{"fresh"}, SessionLimits{Timeout: time.Hour}); err == nil {
		t.Fatal("want a refresh without a max refused")
	}
}

// an empty key would log in every request without a cookie
func TestLoginSessionsRefuseEmptyKeys(t *testing.T) {
	t.Parallel()
	s, store := session(t), Postgres{}
	must(store.UsersCreate(s, []UserCreate{{Email: "empty@example.com", Name: "Empty"}}))(t)
	if _, err := store.LoginSessionCreate(s, "", "empty@example.com", time.Hour); err == nil {
		t.Fatal("want a session without a key refused")
	}
	if _, err := store.LoginSessionUser(s, ""); !errors.Is(err, ErrLoginSessionNotFound) {
		t.Fatalf("want an empty key not found, got %v", err)
	}

	// one stored before sessions refused it never logs in or stays logged in
	if _, err := s.tx.Exec(s.ctx, "insert into login_sessions(session_key, user_id, expires_at) select '', id, now() + interval '1 hour' from users where email = 'empty@example.com'"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.LoginSessionUser(s, ""); !errors.Is(err, ErrLoginSessionNotFound) {
		t.Fatalf("want a stored empty key not found, got %v", err)
	}
	if kept := must(store.LoginSessionsRefresh(s, []string{""}, SessionLimits{}))(t); len(kept) != 0 {
		t.Fatalf("want a stored empty key not refreshed, got %v", kept)
	}
}
