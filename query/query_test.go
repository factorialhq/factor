package query

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/factorialhq/factor/pagination"
	"github.com/factorialhq/factor/psql"

	"github.com/aarondl/opt/omit"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// A schema of procedure items, each in a parent procedure item, over names of the test's own types.

type node string
type rel string
type ftype string
type op string

func (n node) String() string                   { return string(n) }
func (r rel) String() string                    { return string(r) }
func (t ftype) String() string                  { return string(t) }
func (t ftype) QueryKind() Kind                 { return Kind(t) }
func (o op) String() string                     { return string(o) }
func (o op) QueryOp() Op                        { return Op(o) }
func (o op) MarshalText() ([]byte, error)       { return []byte(o), nil }
func (o *op) UnmarshalText(text []byte) error   { *o = op(text); return nil }
func (n node) MarshalText() ([]byte, error)     { return []byte(n), nil }
func (n *node) UnmarshalText(text []byte) error { *n = node(text); return nil }

type (
	testQuery  = Query[node, rel, op]
	testFilter = Filter[rel, op]
)

type itemsTable struct{}

func (itemsTable) Table() string        { return "items" }
func (itemsTable) Cols() []string       { return []string{"id", "parent_id", "title", "type", "description"} }
func (t itemsTable) Exprs() []psql.Expr { return itemsAliased{"items"}.Exprs() }
func (itemsTable) Alias(alias string) itemsAliased {
	return itemsAliased{alias}
}

type itemsAliased struct{ alias string }

func (a itemsAliased) Table() string                   { return "items" }
func (a itemsAliased) Cols() []string                  { return itemsTable{}.Cols() }
func (a itemsAliased) Alias() string                   { return a.alias }
func (a itemsAliased) PKs() []psql.Expr                { return []psql.Expr{psql.QI(a.alias, "id")} }
func (a itemsAliased) New(alias string) psql.Aliasable { return itemsAliased{alias} }
func (a itemsAliased) Exprs() []psql.Expr {
	exprs := []psql.Expr{}
	for _, col := range a.Cols() {
		exprs = append(exprs, psql.QI(a.alias, col))
	}
	return exprs
}
func (a itemsAliased) Select() psql.FromClause { return psql.Select(a.Exprs()...).FromAs(a) }
func (a itemsAliased) SelectExists() psql.FromClause {
	return psql.SelectExists(psql.Raw("1")).FromAs(a)
}
func (a itemsAliased) SelectDistinct() psql.FromClause {
	return psql.SelectDistinct(a.Exprs()...).FromAs(a)
}
func (a itemsAliased) SelectDistinctOn(distinct_on []psql.Expr) psql.FromClause {
	return psql.SelectDistinctOn(distinct_on, a.Exprs()...).FromAs(a)
}

const (
	nodeItems  node = "ITEMS"
	relParent  rel  = "PARENT"
	customText      = "cf_"
)

func testSchema(t *testing.T, resolve func(psql.Session, []CustomFilter[node, rel, op]) ([]CustomField[rel, op], error)) *Schema[node, rel, ftype, op] {
	t.Helper()
	if resolve == nil {
		resolve = func(psql.Session, []CustomFilter[node, rel, op]) ([]CustomField[rel, op], error) {
			t.Error("unexpected Custom.Resolve")
			return nil, errors.New("unexpected Custom.Resolve")
		}
	}
	items := itemsTable{}
	schema, err := NewSchema(Config[node, rel, ftype, op]{
		Nodes: []Node[node, rel, ftype]{{
			NodeName: nodeItems,
			Table:    items,
			Fields: []Field[ftype]{
				{FieldName: "id", Type: ftype(UUID), ColumnName: "id"},
				{FieldName: "title", Type: ftype(TEXT), ColumnName: "title"},
				{FieldName: "type", Type: ftype(ENUM), ColumnName: "type", EnumValues: []string{"STEP", "SECTION"}},
				{FieldName: "description", Type: ftype(TEXT), ColumnName: "description"},
			},
			Relationships: []Rel[node, rel]{{
				RelName: relParent, NodeName: nodeItems,
				Joins: func(tracker AliasSuffixTracker, alias string, query psql.Joinable) JoinsOutput {
					parent := UniqueAliased(tracker, items)
					return JoinsOutput{
						NewExpr:     query.JoinAs(parent).On(psql.QI(parent.Alias(), "id").EQ(psql.QI(alias, "parent_id"))),
						OutputAlias: parent.Alias(),
					}
				},
			}},
			SortByOptions: []SortByOption{
				SortByColumn(items, SortByColumnInput{Display: "Manual", Value: "manual", Col: "id"}),
				SortByColumn(items, SortByColumnInput{Display: "Most recent", Value: "most_recent", Col: "id", Desc: true}),
				SortByOrderKey(items, SortByOrderKeyInput{Display: "Title", Value: "title", Col: "title", IdCol: "id"}),
				SortByStatusPriority(items, "Status", "status_priority", "type", "id", func(status psql.RawClause) psql.Expr {
					return psql.Case(psql.When(status.EQ(psql.Arg("STEP")), psql.Raw("1"))).Else(psql.Raw("0"))
				}),
			},
			Search: func(_ AliasSuffixTracker, alias string, query psql.Joinable, value string) (psql.Joinable, []psql.Expr) {
				return query, []psql.Expr{psql.QI(alias, "title").ILike(psql.Arg("%" + value + "%"))}
			},
		}},
		Custom: Custom[node, rel, op]{
			Prefix:   customText,
			Supports: func(n node) bool { return n == nodeItems },
			ValidKey: func(key string) bool { return !strings.Contains(key, " ") },
			Resolve:  resolve,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return schema
}

func mustEncodeCursor(t *testing.T, cursor pagination.Cursor) string {
	t.Helper()
	encoded, err := pagination.EncodeCursor(cursor)
	if err != nil {
		t.Fatalf("encode cursor: %v", err)
	}
	return encoded
}

type item struct{ Id uuid.UUID }

func (i item) GetIdFromItem() uuid.UUID { return i.Id }

func TestPaginateForwardMetadata(t *testing.T) {
	t.Parallel()
	ids := []uuid.UUID{
		uuid.MustParse("01900000-0000-7000-8000-000000000001"),
		uuid.MustParse("01900000-0000-7000-8000-000000000002"),
		uuid.MustParse("01900000-0000-7000-8000-000000000003"),
		uuid.MustParse("01900000-0000-7000-8000-000000000004"),
	}
	items := func(ids ...uuid.UUID) []item {
		result := make([]item, len(ids))
		for i, id := range ids {
			result[i] = item{Id: id}
		}
		return result
	}
	assertCursor := func(t *testing.T, encoded string, expectedVal string) {
		t.Helper()
		cursor, err := pagination.DecodeCursor(encoded)
		if err != nil {
			t.Fatalf("decode cursor: %v", err)
		}
		if cursor.SortBy != "least_recent" {
			t.Fatalf("expected cursor sort least_recent, got %q", cursor.SortBy)
		}
		if cursor.Val != expectedVal {
			t.Fatalf("expected cursor value %q, got %q", expectedVal, cursor.Val)
		}
	}

	t.Run("first page", func(t *testing.T) {
		result := Paginate(items(ids...), pagination.Request{Next: omit.From(2)}, "least_recent")
		if got := []uuid.UUID{result.Items[0].Id, result.Items[1].Id}; got[0] != ids[0] || got[1] != ids[1] {
			t.Fatalf("unexpected items: %v", got)
		}
		if result.HasPreviousPage || !result.HasNextPage {
			t.Fatalf("unexpected page metadata: %+v", result)
		}
		assertCursor(t, result.NextCursor, ids[1].String())
	})

	t.Run("forward middle page", func(t *testing.T) {
		result := Paginate(items(ids[1], ids[2], ids[3]), pagination.Request{
			Next:      omit.From(2),
			Cursor:    omit.From("cursor"),
			Direction: pagination.DirectionForward,
		}, "least_recent")
		if got := []uuid.UUID{result.Items[0].Id, result.Items[1].Id}; got[0] != ids[2] || got[1] != ids[3] {
			t.Fatalf("unexpected items: %v", got)
		}
		if !result.HasPreviousPage || result.HasNextPage {
			t.Fatalf("unexpected page metadata: %+v", result)
		}
		assertCursor(t, result.PreviousCursor, ids[2].String())
	})

	t.Run("forward page with lookahead", func(t *testing.T) {
		result := Paginate(items(ids[1], ids[2], ids[3], ids[0]), pagination.Request{
			Next:      omit.From(2),
			Cursor:    omit.From("cursor"),
			Direction: pagination.DirectionForward,
		}, "least_recent")
		if got := []uuid.UUID{result.Items[0].Id, result.Items[1].Id}; got[0] != ids[2] || got[1] != ids[3] {
			t.Fatalf("unexpected items: %v", got)
		}
		if !result.HasPreviousPage || !result.HasNextPage {
			t.Fatalf("unexpected page metadata: %+v", result)
		}
		assertCursor(t, result.PreviousCursor, ids[2].String())
		assertCursor(t, result.NextCursor, ids[3].String())
	})

	t.Run("short first page", func(t *testing.T) {
		result := Paginate(items(ids[0]), pagination.Request{Next: omit.From(2)}, "least_recent")
		if len(result.Items) != 1 || result.Items[0].Id != ids[0] {
			t.Fatalf("unexpected items: %v", result.Items)
		}
		if result.HasPreviousPage || result.HasNextPage || result.NextCursor != "" {
			t.Fatalf("unexpected page metadata: %+v", result)
		}
	})

	t.Run("empty first page", func(t *testing.T) {
		result := Paginate[item](nil, pagination.Request{Next: omit.From(2)}, "least_recent")
		if len(result.Items) != 0 || result.HasPreviousPage || result.HasNextPage || result.NextCursor != "" {
			t.Fatalf("unexpected page metadata: %+v", result)
		}
	})

	// a page back from ids[3]: rows come newest first from the cursor's own, and the page reads oldest first
	t.Run("backward page", func(t *testing.T) {
		result := Paginate(items(ids[3], ids[2], ids[1], ids[0]), pagination.Request{
			Next:      omit.From(2),
			Cursor:    omit.From("cursor"),
			Direction: pagination.DirectionBackward,
		}, "least_recent")
		if len(result.Items) != 2 || result.Items[0].Id != ids[1] || result.Items[1].Id != ids[2] {
			t.Fatalf("unexpected items: %v", result.Items)
		}
		if !result.HasPreviousPage || !result.HasNextPage {
			t.Fatalf("unexpected page metadata: %+v", result)
		}
		assertCursor(t, result.PreviousCursor, ids[1].String())
		assertCursor(t, result.NextCursor, ids[2].String())
	})

	t.Run("backward page reaching the first", func(t *testing.T) {
		result := Paginate(items(ids[2], ids[1], ids[0]), pagination.Request{
			Next:      omit.From(2),
			Cursor:    omit.From("cursor"),
			Direction: pagination.DirectionBackward,
		}, "least_recent")
		if len(result.Items) != 2 || result.Items[0].Id != ids[0] || result.Items[1].Id != ids[1] {
			t.Fatalf("unexpected items: %v", result.Items)
		}
		if result.HasPreviousPage || !result.HasNextPage || result.PreviousCursor != "" {
			t.Fatalf("unexpected page metadata: %+v", result)
		}
		assertCursor(t, result.NextCursor, ids[1].String())
	})

	t.Run("backward without cursor is first page", func(t *testing.T) {
		result := Paginate(items(ids...), pagination.Request{
			Next:      omit.From(2),
			Direction: pagination.DirectionBackward,
		}, "least_recent")
		if got := []uuid.UUID{result.Items[0].Id, result.Items[1].Id}; got[0] != ids[0] || got[1] != ids[1] {
			t.Fatalf("unexpected items: %v", got)
		}
		if result.HasPreviousPage || !result.HasNextPage {
			t.Fatalf("unexpected page metadata: %+v", result)
		}
	})
}

func TestValidateMatchesPrepare(t *testing.T) {
	t.Parallel()
	schema := testSchema(t, nil)
	cursor := mustEncodeCursor(t, pagination.Cursor{SortBy: "manual", Val: uuid.NewString()})
	valid := testQuery{RootNodeName: nodeItems, SortBy: "manual"}
	with := func(edit func(q *testQuery)) testQuery {
		q := valid
		edit(&q)
		return q
	}
	title_filters := func(count int) []testFilter {
		filters := make([]testFilter, count)
		for i := range filters {
			filters[i] = testFilter{FieldName: "title", Op: op(EQ), Value: []byte(`"x"`)}
		}
		return filters
	}
	parents := func(depth int) []rel {
		path := []rel{}
		for len(path) < depth {
			path = append(path, relParent)
		}
		return path
	}
	id_list := func(count int) []byte {
		ids := make([]string, count)
		for i := range ids {
			ids[i] = uuid.NewString()
		}
		list, err := json.Marshal(ids)
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	tests := []struct {
		name  string
		query testQuery
		valid bool
		// what Validate says, when it matters
		message string
	}{
		{name: "valid", query: valid, valid: true},
		{name: "valid filters and cursor", valid: true, query: with(func(q *testQuery) {
			q.Filters = []testFilter{
				{FieldName: "title", Op: op(EQ), Value: []byte(`"x"`)},
				{FieldName: "type", Op: op(IN), Value: []byte(`["STEP"]`)},
				{FieldName: "description", Op: op(ISNULL)},
				{FieldName: "id", Op: op(IN), Value: []byte(`["` + uuid.NewString() + `"]`)},
				// items without a parent
				{RelationshipPath: []rel{relParent}, FieldName: "id", Op: op(ISNOTNULL), Not: true},
			}
			q.Pagination = pagination.Request{Cursor: omit.From(cursor), Direction: pagination.DirectionBackward}
		})},
		{name: "is null on a relationship id", query: with(func(q *testQuery) {
			q.Filters = []testFilter{{RelationshipPath: []rel{relParent}, FieldName: "id", Op: op(ISNULL)}}
		})},
		{name: "unknown root", query: with(func(q *testQuery) { q.RootNodeName = "BOGUS" })},
		{name: "unknown sort", query: with(func(q *testQuery) { q.SortBy = "bogus" })},
		{name: "unknown field", query: with(func(q *testQuery) {
			q.Filters = []testFilter{{FieldName: "bogus", Op: op(EQ), Value: []byte(`"x"`)}}
		})},
		{name: "unknown relationship", query: with(func(q *testQuery) {
			q.Filters = []testFilter{{RelationshipPath: []rel{"BOGUS"}, FieldName: "title", Op: op(EQ), Value: []byte(`"x"`)}}
		})},
		{name: "unknown op", query: with(func(q *testQuery) {
			q.Filters = []testFilter{{FieldName: "title", Op: "BOGUS", Value: []byte(`"x"`)}}
		})},
		{name: "non string value", query: with(func(q *testQuery) {
			q.Filters = []testFilter{{FieldName: "title", Op: op(EQ), Value: []byte(`1`)}}
		})},
		{name: "empty list value", query: with(func(q *testQuery) {
			q.MatchesAny = true
			q.Filters = []testFilter{{FieldName: "title", Op: op(IN), Value: []byte(`[]`)}}
		})},
		{name: "non uuid value for uuid field", query: with(func(q *testQuery) {
			q.Filters = []testFilter{{FieldName: "id", Op: op(EQ), Value: []byte(`"x"`)}}
		})},
		{name: "non canonical uuid value", query: with(func(q *testQuery) {
			q.Filters = []testFilter{{FieldName: "id", Op: op(EQ), Value: []byte(`"urn:uuid:` + uuid.NewString() + `"`)}}
		})},
		{name: "one bad value in list", query: with(func(q *testQuery) {
			q.Filters = []testFilter{{FieldName: "id", Op: op(IN), Value: []byte(`["` + uuid.NewString() + `","x"]`)}}
		})},
		{name: "unknown enum value", query: with(func(q *testQuery) {
			q.Filters = []testFilter{{FieldName: "type", Op: op(EQ), Value: []byte(`"step"`)}}
		})},
		{name: "like on uuid field", query: with(func(q *testQuery) {
			q.Filters = []testFilter{{FieldName: "id", Op: op(LIKE), Value: []byte(`"` + uuid.NewString() + `"`)}}
		})},
		{name: "bad cursor", message: "Invalid cursor.", query: with(func(q *testQuery) {
			q.Pagination = pagination.Request{Cursor: omit.From("not-a-cursor")}
		})},
		{name: "non uuid cursor value", message: "Invalid cursor", query: with(func(q *testQuery) {
			q.Pagination = pagination.Request{Cursor: omit.From(mustEncodeCursor(t, pagination.Cursor{SortBy: "manual", Val: "junk"}))}
		})},
		{name: "bad direction", message: "Pagination direction must be forward or backward", query: with(func(q *testQuery) {
			q.Pagination = pagination.Request{Cursor: omit.From(cursor), Direction: "sideways"}
		})},
		{name: "cursor sort mismatch", message: "Sort by must match last cursor", query: with(func(q *testQuery) {
			q.SortBy = "most_recent"
			q.Pagination = pagination.Request{Cursor: omit.From(cursor)}
		})},
		{name: "most filters allowed", valid: true, query: with(func(q *testQuery) { q.Filters = title_filters(MaxFilters) })},
		{name: "too many filters", query: with(func(q *testQuery) { q.Filters = title_filters(MaxFilters + 1) })},
		{name: "deepest relationship path allowed", valid: true, query: with(func(q *testQuery) {
			q.Filters = []testFilter{{RelationshipPath: parents(MaxRelationshipDepth), FieldName: "title", Op: op(EQ), Value: []byte(`"x"`)}}
		})},
		{name: "relationship path too deep", query: with(func(q *testQuery) {
			q.Filters = []testFilter{{RelationshipPath: parents(MaxRelationshipDepth + 1), FieldName: "title", Op: op(EQ), Value: []byte(`"x"`)}}
		})},
		{name: "longest list value allowed", valid: true, query: with(func(q *testQuery) {
			q.Filters = []testFilter{{FieldName: "id", Op: op(IN), Value: id_list(MaxInValues)}}
		})},
		{name: "list value too long", query: with(func(q *testQuery) {
			q.Filters = []testFilter{{FieldName: "id", Op: op(NOTIN), Value: id_list(MaxInValues + 1)}}
		})},
		{name: "custom field key", query: with(func(q *testQuery) {
			q.Filters = []testFilter{{FieldName: "cf_bad key", Op: op(EQ), Value: []byte(`"x"`)}}
		})},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := schema.Validate(test.query)
			if test.valid != (err == nil) {
				t.Fatalf("expected valid=%v, got %v", test.valid, err)
			}
			if test.message != "" && err.Error() != test.message {
				t.Fatalf("expected error %q, got %q", test.message, err.Error())
			}
			// Prepare must reject exactly what Validate rejects, and compile what it accepts without panicking,
			// or a live page's loop can still be broken by input
			prepared, err := schema.Prepare(nil, test.query)
			if test.valid != (err == nil) {
				t.Fatalf("expected Prepare valid=%v, got %v", test.valid, err)
			}
			if test.valid {
				_ = prepared.ToExpr(itemsTable{}.Alias("pi"))
			}
		})
	}
}

func TestAcceptsValue(t *testing.T) {
	t.Parallel()
	tests := []struct {
		fieldType Kind
		val       string
		valid     bool
	}{
		{UUID, uuid.NewString(), true},
		{UUID, "x", false},
		{BOOL, "true", true},
		{BOOL, "f", true},
		{BOOL, "yes please", false},
		{NUMBER, "12", true},
		{NUMBER, "-1.5e3", true},
		{NUMBER, ".5", true},
		{NUMBER, "NaN", false},
		{NUMBER, "Inf", false},
		{NUMBER, "0x10", false},
		{NUMBER, "1e9999", false},
		{NUMBER, "", false},
		{DATE, "2026-09-24", true},
		{DATE, "2026-09-24T10:30", true},
		{DATE, "2026-09-24T10:30:15", true},
		{DATE, "2026-09-24T10:30:15.123Z", true},
		{DATE, "2026-09-24T10:30:15+05:30", true},
		{DATE, "2026-02-30", false},
		{DATE, "0000-01-01", false},
		{DATE, "yesterday-ish", false},
		{TEXT, "anything %", true},
	}
	for _, test := range tests {
		if got := acceptsValue(test.fieldType, nil, test.val); got != test.valid {
			t.Errorf("%s %q: expected %v, got %v", test.fieldType, test.val, test.valid, got)
		}
	}
	if !acceptsValue(ENUM, []string{"DRAFT", "PUBLISHED"}, "DRAFT") || acceptsValue(ENUM, []string{"DRAFT", "PUBLISHED"}, "draft") {
		t.Error("expected enum fields to accept only their declared values")
	}
}

type fakeSession struct{}

func (fakeSession) Context() context.Context { return context.Background() }
func (fakeSession) Querier() psql.Querier    { return nil }

func TestCustomFields(t *testing.T) {
	t.Parallel()
	calls := 0
	schema := testSchema(t, func(_ psql.Session, filters []CustomFilter[node, rel, op]) ([]CustomField[rel, op], error) {
		calls++
		fields := []CustomField[rel, op]{}
		for _, f := range filters {
			if f.Node != nodeItems {
				t.Fatalf("expected the filter's node, got %s", f.Node)
			}
			key := f.Key
			fields = append(fields, CustomField[rel, op]{
				Value: []byte(`"` + strings.ToUpper(f.Filter.StringValue()) + `"`),
				Where: func(_ AliasSuffixTracker, alias string, filter testFilter) psql.Expr {
					return filter.WhereCond(psql.QI(alias, key))
				},
			})
		}
		return fields, nil
	})
	q := testQuery{RootNodeName: nodeItems, Filters: []testFilter{
		{FieldName: "cf_grade", Op: op(EQ), Value: []byte(`"a"`)},
		{FieldName: "title", Op: op(EQ), Value: []byte(`"x"`)},
		{RelationshipPath: []rel{relParent}, FieldName: "cf_size", Op: op(EQ), Value: []byte(`"b"`)},
	}}
	prepared, err := schema.Prepare(fakeSession{}, q)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("expected one Resolve for every custom field, got %d", calls)
	}
	if string(q.Filters[0].Value) != `"a"` {
		t.Fatal("expected the query asked to keep its own value")
	}
	built := psql.Build(prepared.ToExpr(itemsTable{}.Alias("i")))
	want := "from items items_1 join items items_2 on items_2.id = items_1.parent_id where items_1.grade = $1 and items_1.title = $2 and items_2.size = $3 order by"
	if !strings.Contains(built.Sql, want) {
		t.Errorf("expected %s in %s", want, built.Sql)
	}
	// Resolve's values run
	if built.Args[0] != "A" || built.Args[2] != "B" {
		t.Errorf("unexpected args %v", built.Args)
	}
	// a custom field through a relationship, negated, is its own exists rather than a select exists
	q.Filters[2].Not = true
	prepared, err = schema.Prepare(fakeSession{}, q)
	if err != nil {
		t.Fatal(err)
	}
	built = psql.Build(prepared.ToExpr(itemsTable{}.Alias("i")))
	want = "and (not exists(select 1 from items items_2 join items items_3 on items_3.id = items_2.parent_id where items_3.size = $3 and (items_2.id) = (items_1.id)))"
	if !strings.Contains(built.Sql, want) {
		t.Errorf("expected %s in %s", want, built.Sql)
	}

	if _, err := schema.Prepare(nil, q); err == nil || err.Error() != "Custom fields require query preparation with a session." {
		t.Fatalf("expected custom fields to need a session, got %v", err)
	}
	// matching any: a root custom filter is its own condition, not a correlated exists, negated as asked
	prepared, err = schema.Prepare(fakeSession{}, testQuery{RootNodeName: nodeItems, MatchesAny: true, Filters: []testFilter{
		{FieldName: "cf_grade", Op: op(EQ), Value: []byte(`"a"`)},
		{FieldName: "cf_size", Op: op(EQ), Value: []byte(`"b"`), Not: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	built = psql.Build(prepared.ToExpr(itemsTable{}.Alias("i")))
	if want := "from items items_1 where (items_1.grade = $1 or (not items_1.size = $2)) order by"; !strings.Contains(built.Sql, want) {
		t.Errorf("expected %s in %s", want, built.Sql)
	}

	// conditions to combine apart from the query: root filters only, negated as asked
	root := testQuery{RootNodeName: nodeItems, Filters: []testFilter{
		{FieldName: "cf_grade", Op: op(EQ), Value: []byte(`"a"`), Not: true},
		{FieldName: "title", Op: op(ISNULL)},
	}}
	prepared, err = schema.Prepare(fakeSession{}, root)
	if err != nil {
		t.Fatal(err)
	}
	conds := prepared.FilterConds(NewAliasSuffixTracker(), "i")
	built = psql.Build(psql.And(conds...))
	if want := "((not i.grade = $1) and i.title is null )"; built.Sql != want || built.Args[0] != "A" {
		t.Errorf("expected %s with A, got %s %v", want, built.Sql, built.Args)
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("expected FilterConds to refuse a filter through a relationship")
			}
		}()
		prepared, err := schema.Prepare(fakeSession{}, testQuery{RootNodeName: nodeItems, Filters: q.Filters[2:]})
		if err != nil {
			t.Fatal(err)
		}
		prepared.FilterConds(NewAliasSuffixTracker(), "i")
	}()

	unsupported := Custom[node, rel, op]{Prefix: customText, Supports: func(node) bool { return false }}
	schema.custom = unsupported
	if err := schema.Validate(q); err == nil || err.Error() != "Custom fields are not supported on this query node." {
		t.Fatalf("expected unsupported custom fields to be rejected, got %v", err)
	}
}

func TestNewSchemaRejects(t *testing.T) {
	t.Parallel()
	sorts := []SortByOption{SortByColumn(itemsTable{}, SortByColumnInput{Display: "Manual", Value: "manual", Col: "id"})}
	tests := map[string]Node[node, rel, ftype]{
		"no sorts":             {NodeName: nodeItems, Table: itemsTable{}},
		"underscore display":   {NodeName: nodeItems, Table: itemsTable{}, SortByOptions: sorts, Fields: []Field[ftype]{{Type: ftype(TEXT), FieldName: "a_b", DisplayName: "a_b"}}},
		"two fields":           {NodeName: nodeItems, Table: itemsTable{}, SortByOptions: sorts, Fields: []Field[ftype]{{Type: ftype(TEXT), FieldName: "a"}, {Type: ftype(TEXT), FieldName: "a"}}},
		"reserved prefix":      {NodeName: nodeItems, Table: itemsTable{}, SortByOptions: sorts, Fields: []Field[ftype]{{Type: ftype(TEXT), FieldName: "cf_a"}}},
		"unregistered target":  {NodeName: nodeItems, Table: itemsTable{}, SortByOptions: sorts, Relationships: []Rel[node, rel]{{RelName: relParent, NodeName: "OTHER"}}},
		"field named like rel": {NodeName: nodeItems, Table: itemsTable{}, SortByOptions: sorts, Fields: []Field[ftype]{{Type: ftype(TEXT), FieldName: "parent"}}, Relationships: []Rel[node, rel]{{RelName: relParent, NodeName: nodeItems}}},
		"no kind":              {NodeName: nodeItems, Table: itemsTable{}, SortByOptions: sorts, Fields: []Field[ftype]{{Type: "BOGUS", FieldName: "a"}}},
	}
	custom := Custom[node, rel, op]{
		Prefix:   customText,
		Supports: func(node) bool { return true },
		Resolve:  func(psql.Session, []CustomFilter[node, rel, op]) ([]CustomField[rel, op], error) { return nil, nil },
	}
	valid := Node[node, rel, ftype]{NodeName: nodeItems, Table: itemsTable{}, SortByOptions: sorts}
	if _, err := NewSchema(Config[node, rel, ftype, op]{Nodes: []Node[node, rel, ftype]{valid}, Custom: custom}); err != nil {
		t.Fatalf("expected a valid node, got %v", err)
	}
	for name, n := range tests {
		if _, err := NewSchema(Config[node, rel, ftype, op]{Nodes: []Node[node, rel, ftype]{n}, Custom: custom}); err == nil {
			t.Errorf("%s: expected NewSchema to reject the node", name)
		}
	}
	for name, c := range map[string]Custom[node, rel, op]{
		"no Supports": {Prefix: customText, Resolve: custom.Resolve},
		"no Resolve":  {Prefix: customText, Supports: custom.Supports},
	} {
		if _, err := NewSchema(Config[node, rel, ftype, op]{Nodes: []Node[node, rel, ftype]{valid}, Custom: c}); err == nil {
			t.Errorf("%s: expected NewSchema to reject custom fields", name)
		}
	}
	if _, err := NewSchema(Config[node, rel, ftype, op]{Nodes: []Node[node, rel, ftype]{valid, valid}, Custom: custom}); err == nil {
		t.Error("expected NewSchema to reject two nodes of one name")
	}

	// defaults fill in the schema's nodes, not the caller's
	fields := []Field[ftype]{{FieldName: "title", Type: ftype(TEXT), ColumnName: "title"}}
	rels := []Rel[node, rel]{{RelName: relParent, NodeName: nodeItems}}
	given := valid
	given.Fields, given.Relationships = fields, rels
	schema, err := NewSchema(Config[node, rel, ftype, op]{Nodes: []Node[node, rel, ftype]{given}, Custom: custom})
	if err != nil {
		t.Fatal(err)
	}
	if fields[0].DisplayName != "" || rels[0].DisplayName != "" {
		t.Error("expected the caller's fields and relationships untouched")
	}
	if n, _ := schema.Node(nodeItems); n.Fields[0].DisplayName != "Title" || n.Relationships[0].DisplayName != "Parent" {
		t.Error("expected the schema's node to have its display names")
	}
}

func TestSchemaNodes(t *testing.T) {
	t.Parallel()
	schema := testSchema(t, nil)
	items, ok := schema.Node(nodeItems)
	if !ok || items.DisplayName != "Items" {
		t.Fatalf("expected the default display name, got %q", items.DisplayName)
	}
	if field, ok := items.Field("description"); !ok || field.DisplayName != "Description" {
		t.Errorf("expected the description field, got %+v", field)
	}
	if rel, ok := items.Rel(relParent); !ok || rel.DisplayName != "Parent" {
		t.Errorf("expected the parent relationship, got %+v", rel)
	}
	if _, ok := items.Field("bogus"); ok {
		t.Error("expected no bogus field")
	}
	if node, ok := schema.NodeAt(nodeItems, []rel{relParent, relParent}); !ok || node.NodeName != nodeItems {
		t.Error("expected a path of parents to end at items")
	}
	named, err := NewSchema(Config[node, rel, ftype, op]{Nodes: []Node[node, rel, ftype]{{
		NodeName: nodeItems, Table: itemsTable{}, DisplayName: "Things",
		SortByOptions: []SortByOption{SortByColumn(itemsTable{}, SortByColumnInput{Display: "Manual", Value: "manual", Col: "id"})},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := named.Node(nodeItems); n.DisplayName != "Things" {
		t.Errorf("expected a node's own display name kept, got %q", n.DisplayName)
	}

	for sortBy, want := range map[string]string{"": "manual", "most_recent": "most_recent"} {
		option, err := schema.SortOption(testQuery{RootNodeName: nodeItems, SortBy: sortBy})
		if err != nil || option.Value != want {
			t.Errorf("sort %q: expected %s, got %s (%v)", sortBy, want, option.Value, err)
		}
	}
	if _, err := schema.SortOption(testQuery{RootNodeName: nodeItems, SortBy: "bogus"}); err == nil || err.Error() != `invalid sortBy "bogus" for node "ITEMS"` {
		t.Errorf("expected an unknown sort rejected, got %v", err)
	}
	if _, err := schema.SortOption(testQuery{RootNodeName: "BOGUS"}); err == nil {
		t.Error("expected an unknown root rejected")
	}
}

func TestQueryJSON(t *testing.T) {
	t.Parallel()
	q := testQuery{RootNodeName: nodeItems, Filters: []testFilter{{Id: "1", RelationshipPath: []rel{relParent}, FieldName: "title", Op: op(EQ), Value: []byte(`"x"`), Not: true}}, SortBy: "manual"}
	encoded, err := json.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"root":"ITEMS","filters":[{"id":"1","r":["PARENT"],"f":"title","o":"EQ","v":"x","not":true}],"search":"","matchesAny":false,"sortBy":"manual","pagination":{}}`
	if string(encoded) != want {
		t.Fatalf("expected %s, got %s", want, encoded)
	}
}

// The statements a query makes, whole: a change to how the package writes SQL shows here first
func TestSQLShape(t *testing.T) {
	t.Parallel()
	schema := testSchema(t, nil)
	page := func(sortBy string, direction string) pagination.Request {
		return pagination.Request{
			Next:      omit.From(10),
			Cursor:    omit.From(mustEncodeCursor(t, pagination.Cursor{SortBy: sortBy, Val: "01900000-0000-7000-8000-000000000001"})),
			Direction: direction,
		}
	}
	lead := Lead{
		Row: func(root_alias string) (func(psql.Joinable) psql.Joinable, psql.Expr) {
			return func(q psql.Joinable) psql.Joinable { return q }, psql.QI(root_alias, "parent_id").IsNull()
		},
		Cursor: func(cursor_val string) psql.Expr { return psql.Raw("true") },
	}
	tests := []struct {
		name  string
		query testQuery
		lead  *Lead
		sql   string
	}{
		{name: "search", query: testQuery{RootNodeName: nodeItems, Search: "bolt"}, sql: `select distinct on (items_1.id) items_1.id, items_1.parent_id, items_1.title, items_1.type, items_1.description from items items_1 where (items_1.title ilike $1) order by items_1.id asc nulls last limit 302`},
		{name: "matches any", query: testQuery{RootNodeName: nodeItems, MatchesAny: true, Filters: []testFilter{
			{FieldName: "title", Op: op(EQ), Value: []byte(`"x"`)},
			{RelationshipPath: []rel{relParent}, FieldName: "title", Op: op(EQ), Value: []byte(`"y"`)},
		}}, sql: `select distinct on (items_1.id) items_1.id, items_1.parent_id, items_1.title, items_1.type, items_1.description from items items_1 where ((select exists (select 1 from items items_2 where items_2.title = $1 and (items_2.id) = (items_1.id))) or (select exists (select 1 from items items_3 join items items_4 on items_4.id = items_3.parent_id where items_4.title = $2 and (items_3.id) = (items_1.id)))) order by items_1.id asc nulls last limit 302`},
		{name: "backward cursor", query: testQuery{RootNodeName: nodeItems, SortBy: "manual", Pagination: page("manual", pagination.DirectionBackward)}, sql: `select distinct on (items_1.id) items_1.id, items_1.parent_id, items_1.title, items_1.type, items_1.description from items items_1 where (items_1.id) <= ($1) order by items_1.id desc nulls last limit 12`},
		{name: "order key cursor", query: testQuery{RootNodeName: nodeItems, SortBy: "title", Pagination: page("title", pagination.DirectionForward)}, sql: `select distinct on (items_1.title, items_1.id) items_1.id, items_1.parent_id, items_1.title, items_1.type, items_1.description from items items_1 where (items_1.title, items_1.id) >= (select items_2.title, items_2.id from items items_2 where items_2.id = $1) order by items_1.title asc nulls last, items_1.id asc nulls last limit 12`},
		{name: "order key cursor backward", query: testQuery{RootNodeName: nodeItems, SortBy: "title", Pagination: page("title", pagination.DirectionBackward)}, sql: `select distinct on (items_1.title, items_1.id) items_1.id, items_1.parent_id, items_1.title, items_1.type, items_1.description from items items_1 where (items_1.title, items_1.id) <= (select items_2.title, items_2.id from items items_2 where items_2.id = $1) order by items_1.title desc nulls last, items_1.id desc nulls last limit 12`},
		{name: "status priority cursor", query: testQuery{RootNodeName: nodeItems, SortBy: "status_priority", Pagination: page("status_priority", pagination.DirectionForward)}, sql: `select distinct on ( case  when items_1.type = $1 then 1 else 0 end , items_1.id) items_1.id, items_1.parent_id, items_1.title, items_1.type, items_1.description from items items_1 where ( case  when items_1.type = $2 then 1 else 0 end , items_1.id) <= (select  case  when items_2.type = $3 then 1 else 0 end , items_2.id from items items_2 where items_2.id = $4) order by  case  when items_1.type = $5 then 1 else 0 end  desc nulls last, items_1.id desc nulls last limit 12`},
		{name: "lead", query: testQuery{RootNodeName: nodeItems, SortBy: "manual"}, lead: &lead, sql: `select distinct on (items_1.parent_id is null , items_1.id) items_1.id, items_1.parent_id, items_1.title, items_1.type, items_1.description from items items_1 order by items_1.parent_id is null  desc nulls last, items_1.id asc nulls last limit 302`},
		{name: "lead with cursor", query: testQuery{RootNodeName: nodeItems, SortBy: "manual", Pagination: page("manual", pagination.DirectionForward)}, lead: &lead, sql: `select distinct on (items_1.parent_id is null , items_1.id) items_1.id, items_1.parent_id, items_1.title, items_1.type, items_1.description from items items_1 where ((not (items_1.parent_id is null ) and (true)) or ((items_1.parent_id is null ) = (true) and (items_1.id) >= ($1))) order by items_1.parent_id is null  desc nulls last, items_1.id asc nulls last limit 12`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			prepared, err := schema.Prepare(fakeSession{}, test.query)
			if err != nil {
				t.Fatal(err)
			}
			if test.lead != nil {
				prepared = prepared.WithLead(*test.lead)
			}
			built := psql.Build(prepared.ToExpr(itemsTable{}.Alias("i")))
			if built.Sql != test.sql {
				t.Errorf("expected\n%s\ngot\n%s", test.sql, built.Sql)
			}
		})
	}
}

// rows of one id column, as a database would send them
type fakeRows struct {
	ids []uuid.UUID
	at  int
}

func (r *fakeRows) Close()                        {}
func (r *fakeRows) Err() error                    { return nil }
func (r *fakeRows) CommandTag() pgconn.CommandTag { return pgconn.CommandTag{} }
func (r *fakeRows) FieldDescriptions() []pgconn.FieldDescription {
	return []pgconn.FieldDescription{{Name: "id"}}
}
func (r *fakeRows) Next() bool { r.at++; return r.at <= len(r.ids) }
func (r *fakeRows) Scan(dest ...any) error {
	*dest[0].(*uuid.UUID) = r.ids[r.at-1]
	return nil
}
func (r *fakeRows) Values() ([]any, error) { return []any{r.ids[r.at-1]}, nil }
func (r *fakeRows) RawValues() [][]byte    { return nil }
func (r *fakeRows) Conn() *pgx.Conn        { return nil }

type fakeQuerier struct {
	rows []uuid.UUID
	sql  []string
}

func (q *fakeQuerier) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	q.sql = append(q.sql, sql)
	return &fakeRows{ids: q.rows}, nil
}
func (q *fakeQuerier) QueryRow(context.Context, string, ...any) pgx.Row { panic("unused") }
func (q *fakeQuerier) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	panic("unused")
}

type querierSession struct{ querier *fakeQuerier }

func (s querierSession) Context() context.Context { return context.Background() }
func (s querierSession) Querier() psql.Querier    { return s.querier }

func TestList(t *testing.T) {
	t.Parallel()
	schema := testSchema(t, nil)
	ids := []uuid.UUID{
		uuid.MustParse("01900000-0000-7000-8000-000000000001"),
		uuid.MustParse("01900000-0000-7000-8000-000000000002"),
		uuid.MustParse("01900000-0000-7000-8000-000000000003"),
	}
	querier := &fakeQuerier{rows: ids}
	prepared, err := schema.Prepare(querierSession{querier}, testQuery{
		RootNodeName: nodeItems, SortBy: "manual", Pagination: pagination.Request{Next: omit.From(2)},
	})
	if err != nil {
		t.Fatal(err)
	}
	type row struct{ Id uuid.UUID }
	page, err := List(querierSession{querier}, prepared, itemsTable{}.Alias("i"), func(r row) item { return item{Id: r.Id} })
	if err != nil {
		t.Fatal(err)
	}
	// one statement: the page and the rows either side of it
	if len(querier.sql) != 1 || !strings.HasSuffix(querier.sql[0], "order by items_1.id asc nulls last limit 4") {
		t.Fatalf("expected one statement for the page, got %q", querier.sql)
	}
	if len(page.Items) != 2 || page.Items[0].Id != ids[0] || page.Items[1].Id != ids[1] || !page.HasNextPage || page.HasPreviousPage {
		t.Fatalf("unexpected page %+v", page)
	}
	next, err := pagination.DecodeCursor(page.NextCursor)
	if err != nil || next.SortBy != "manual" || next.Val != ids[1].String() {
		t.Fatalf("unexpected next cursor %+v (%v)", next, err)
	}
}
