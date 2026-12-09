package fracindex

import (
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/factorialhq/factor/psql"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type session struct {
	ctx context.Context
	tx  pgx.Tx
}

func (s session) Context() context.Context { return s.ctx }
func (s session) Querier() psql.Querier    { return s.tx }

// ordered installs the generated functions for a table items, scoped by list_id, in a transaction it rolls back
func ordered(t *testing.T) (session, Table[uuid.UUID]) {
	t.Helper()
	return orderedWith(t, Config{Table: "items", ScopeColumn: "list_id"})
}

// orderedWith is ordered with the items table's config set by the caller
func orderedWith(t *testing.T, config Config) (session, Table[uuid.UUID]) {
	t.Helper()
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL isn't set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(ctx) })
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tx.Rollback(ctx) })
	sql := []string{`create schema fracindex_test; set local search_path to fracindex_test;
		create table items (id uuid primary key, list_id uuid not null, name text not null,
			order_key text collate "C" not null check (order_key ~ '^-*[a-z]+$'));
		create unique index on items (order_key, id);
		create index on items (list_id, order_key, id);`}
	for _, file := range RenderFiles([]Config{config}) {
		sql = append(sql, file.Content)
	}
	if _, err := tx.Exec(ctx, strings.Join(sql, "\n")); err != nil {
		t.Fatal(err)
	}
	return session{ctx, tx}, NewTable[uuid.UUID](config)
}

// add appends named rows to list's end
func add(t *testing.T, s session, table Table[uuid.UUID], list uuid.UUID, names ...string) map[string]uuid.UUID {
	t.Helper()
	ids := map[string]uuid.UUID{}
	for _, name := range names {
		keys, err := table.KeysForScopes(s, []uuid.UUID{list})
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = uuid.Must(uuid.NewV7())
		if _, err := s.tx.Exec(s.ctx, "insert into items values ($1, $2, $3, $4)", ids[name], list, name, keys.Keys[0]); err != nil {
			t.Fatal(err)
		}
		if err := table.RepairWindows(s, keys.RepairAnchorIds); err != nil {
			t.Fatal(err)
		}
	}
	return ids
}

func names(t *testing.T, s session, list uuid.UUID) string {
	t.Helper()
	rows, _ := s.tx.Query(s.ctx, "select name from items where list_id = $1 order by order_key, id", list)
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(got, " ")
}

func TestMovesKeepEachScopeInOrder(t *testing.T) {
	s, table := ordered(t)
	list, other := uuid.New(), uuid.New()
	ids := add(t, s, table, list, "a", "b", "c", "d")
	add(t, s, table, other, "x", "y")
	ids["e"] = add(t, s, table, list, "e")["e"]

	if _, err := table.MoveBefore(s, []uuid.UUID{ids["d"], ids["c"]}, ids["a"]); err != nil {
		t.Fatal(err)
	}
	if got := names(t, s, list); got != "c d a b e" {
		t.Fatalf("got %s", got)
	}
	if _, err := table.MoveAfter(s, []uuid.UUID{ids["a"]}, ids["e"]); err != nil {
		t.Fatal(err)
	}
	if got := names(t, s, list); got != "c d b e a" {
		t.Fatalf("got %s", got)
	}
	if got := names(t, s, other); got != "x y" {
		t.Fatalf("the other list became %s", got)
	}
}

func TestRepeatedMovesIntoOneGapStayOrdered(t *testing.T) {
	s, table := ordered(t)
	list := uuid.New()
	ids := add(t, s, table, list, "first", "last")
	// each move lands between first and the row moved before it, so the gap's keys keep growing until a repair
	want := []string{"first", "last"}
	for i := range 80 {
		name := "m" + string(rune('A'+i%26)) + string(rune('a'+i/26))
		ids[name] = add(t, s, table, list, name)[name]
		if _, err := table.MoveAfter(s, []uuid.UUID{ids[name]}, ids["first"]); err != nil {
			t.Fatal(err)
		}
		want = slices.Insert(want, 1, name)
	}
	if got := names(t, s, list); got != strings.Join(want, " ") {
		t.Fatalf("got %s", got)
	}
	var longest int
	if err := s.tx.QueryRow(s.ctx, "select max(length(order_key)) from items").Scan(&longest); err != nil {
		t.Fatal(err)
	}
	if longest >= RebalanceLength {
		t.Fatalf("a key reached %d bytes: repairs aren't keeping up", longest)
	}
}

func TestPermutedKeysSeparateTies(t *testing.T) {
	s, _ := ordered(t)
	got, err := PermutedKeys(s, []string{"c", "a", "a", "a"})
	if err != nil {
		t.Fatal(err)
	}
	if got[0] != "a" || got[3] != "c" || !(got[0] < got[1] && got[1] < got[2] && got[2] < got[3]) {
		t.Fatalf("got %v", got)
	}
}

func TestPermutedKeysSeparateEveryTieRun(t *testing.T) {
	s, _ := ordered(t)
	got, err := PermutedKeys(s, []string{"k", "g", "b", "g", "e", "b", "g"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.IsSorted(got) || len(slices.Compact(slices.Clone(got))) != len(got) {
		t.Fatalf("keys aren't strictly increasing: %v", got)
	}
	// each run keeps its first key, so the scope keeps its place
	if got[0] != "b" || got[2] != "e" || got[3] != "g" || got[6] != "k" {
		t.Fatalf("got %v", got)
	}
}

func TestRepairWindowsRepairsEveryAnchor(t *testing.T) {
	s, table := ordered(t)
	list, other := uuid.New(), uuid.New()
	ids := map[string]uuid.UUID{}
	// b and y sit in separate tight regions, far enough apart that one window can't reach both
	rows := []struct{ name, key string }{{"a", "c"}, {"b", "c" + strings.Repeat("n", RebalanceLength)}, {"c", "d"}}
	for i := range 20 {
		rows = append(rows, struct{ name, key string }{"f" + string(rune('a'+i)), "e" + string(rune('a'+i))})
	}
	rows = append(rows, struct{ name, key string }{"x", "w"}, struct{ name, key string }{"y", "w" + strings.Repeat("n", RebalanceLength)}, struct{ name, key string }{"z", "x"})
	for _, row := range rows {
		ids[row.name] = uuid.Must(uuid.NewV7())
		scope := list
		if strings.ContainsAny(row.name, "xyz") {
			scope = other
		}
		if _, err := s.tx.Exec(s.ctx, "insert into items values ($1, $2, $3, $4)", ids[row.name], scope, row.name, row.key); err != nil {
			t.Fatal(err)
		}
	}
	if err := table.RepairWindows(s, []uuid.UUID{ids["b"], ids["y"]}); err != nil {
		t.Fatal(err)
	}
	var longest int
	if err := s.tx.QueryRow(s.ctx, "select max(length(order_key)) from items").Scan(&longest); err != nil {
		t.Fatal(err)
	}
	if longest >= RebalanceLength {
		t.Fatalf("a window wasn't repaired: a key is still %d bytes", longest)
	}
	if got := names(t, s, other); got != "x y z" {
		t.Fatalf("the repair reordered rows: %s", got)
	}
}

func TestAdvisoryLockIsTakenByWrites(t *testing.T) {
	s, table := orderedWith(t, Config{Table: "items", ScopeColumn: "list_id", AdvisoryLock: "items_writes"})
	list := uuid.New()
	ids := add(t, s, table, list, "a", "b")
	held := func() bool {
		t.Helper()
		var count int
		if err := s.tx.QueryRow(s.ctx, `select count(*) from pg_locks
			where locktype = 'advisory' and pid = pg_backend_pid() and granted
				and classid::bigint = hashtext(current_schema())::bigint & 4294967295
				and objid::bigint = hashtext('items_writes')::bigint & 4294967295`).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count > 0
	}
	if held() {
		t.Fatal("adding rows took the lock, but scope_end_keys writes nothing")
	}
	if _, err := table.MoveAfter(s, []uuid.UUID{ids["a"]}, ids["b"]); err != nil {
		t.Fatal(err)
	}
	if !held() {
		t.Fatal("a move didn't take the table's advisory lock")
	}
}

func TestMaintenanceScanWalksTheTableInChunks(t *testing.T) {
	s, _ := ordered(t)
	list := uuid.New()
	ids := map[string]uuid.UUID{}
	// c ends the first chunk and d, sharing its key, starts the second; h's key is long
	keys := map[string]string{"a": "c", "b": "d", "c": "e", "d": "e", "e": "f", "f": "g", "g": "h", "h": "h" + strings.Repeat("n", RebalanceLength), "i": "j"}
	for _, name := range slices.Sorted(maps.Keys(keys)) {
		// v7 ids sort in creation order, so the tied c comes before d
		ids[name] = uuid.Must(uuid.NewV7())
		if _, err := s.tx.Exec(s.ctx, "insert into items values ($1, $2, $3, $4)", ids[name], list, name, keys[name]); err != nil {
			t.Fatal(err)
		}
	}
	var found []uuid.UUID
	cursor, passes := Cursor{}, 0
	for more := true; more; passes++ {
		if passes > 10 {
			t.Fatal("the scan never reached the end of the table")
		}
		scan, err := maintenanceAnchors(s, "items", cursor, 3)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range scan.anchors {
			found = append(found, a.Id)
		}
		cursor, more = scan.next()
	}
	if want := []uuid.UUID{ids["d"], ids["h"]}; !slices.Equal(found, want) {
		t.Fatalf("found anchors %v, want d and h %v", found, want)
	}
	// 9 rows in chunks of 3: three full chunks, then an empty one that ends the sweep
	if passes != 4 {
		t.Fatalf("took %d passes", passes)
	}
}

func TestMaintainRepairsLongKeys(t *testing.T) {
	s, table := ordered(t)
	list := uuid.New()
	ids := map[string]uuid.UUID{}
	// b's key is as long as a reorder ever leaves one, so its region needs repairing
	for name, key := range map[string]string{"a": "h", "b": "m" + strings.Repeat("n", RebalanceLength), "c": "t"} {
		ids[name] = uuid.Must(uuid.NewV7())
		if _, err := s.tx.Exec(s.ctx, "insert into items values ($1, $2, $3, $4)", ids[name], list, name, key); err != nil {
			t.Fatal(err)
		}
	}
	inSavepoint := func(work func(psql.Session) error) error {
		tx, err := s.tx.Begin(s.ctx)
		if err != nil {
			return err
		}
		if err := work(session{s.ctx, tx}); err != nil {
			return errors.Join(err, tx.Rollback(s.ctx))
		}
		return tx.Commit(s.ctx)
	}
	results := Maintain(inSavepoint, []Config{table.config}, nil)
	if len(results) != 1 || results[0].Repaired != 1 || results[0].Failed != 0 {
		t.Fatalf("got %+v", results)
	}
	if got := names(t, s, list); got != "a b c" {
		t.Fatalf("maintenance reordered the list: %s", got)
	}
	var key string
	if err := s.tx.QueryRow(s.ctx, "select order_key from items where id = $1", ids["b"]).Scan(&key); err != nil {
		t.Fatal(err)
	}
	if len(key) >= RebalanceLength {
		t.Fatalf("b's key is still %q", key)
	}
}

func TestNewTableRefusesAScopeTypeItsHandleDoesntUse(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("expected a panic")
		}
	}()
	NewTable[bool](Config{Table: "items", ScopeColumn: "list_id"})
}
