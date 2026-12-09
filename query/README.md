# query

Filter queries a person or a script sends, turned into one [`psql`](../psql) statement. A query names a root node,
filters (each through a path of relationships), a search, a sort and a cursor page. The app declares its nodes once;
the package validates every query against them before any SQL is built, so input can't break a page.

- **Your names.** Nodes, relationships, field types and operators are the app's own types (enums, say), so a query's
  JSON keeps them as they are. A field type says which `Kind` of value it holds with `QueryKind()`, an operator which
  `Op` it is with `QueryOp()`.
- **Relationships.** A filter's path is joins, under `distinct on` the root's keys so rows don't repeat. A negated
  filter, or any filter of a `MatchesAny` query, is its own correlated `exists`, except a custom filter on the root,
  which is a plain condition. Paths, filters and `IN` lists are
  capped (`MaxRelationshipDepth`, `MaxFilters`, `MaxInValues`).
- **Cursor pages.** Each node's sort options say how to compare a cursor. `List` reads a page in one statement, and
  `Paginate` turns the rows into items, cursors and has-next/previous.
- **Custom fields.** Fields named with `Custom.Prefix` are the app's to resolve. `Prepare` hands every one in a query
  to `Custom.Resolve` in a single call, so loading their definitions is one round trip. Each comes back as its
  condition (`Where`) and, when resolving changed it, its value (an option's id for its label, say); the rest of the
  filter stays as asked.
- **Errors.** A rejected query is a sentence a user can read. `Hooks.Invalid` makes it the app's error type.
  `Hooks.Log` gets the underlying error when `Validate` rejects a sort or can't decode a cursor, and when a cursor
  fails to encode.

## Use

```go
// the app's names, each a fmt.Stringer: ColumnType has QueryKind() query.Kind, Comparison has QueryOp() query.Op
type NodeName string // and RelName, ColumnType, Comparison

schema, err := query.NewSchema(query.Config[NodeName, RelName, ColumnType, Comparison]{
	Nodes: []query.Node[NodeName, RelName, ColumnType]{{
		NodeName: "ORDERS",
		Table:    db.Orders(),
		Fields:   []query.Field[ColumnType]{{FieldName: "status", Type: StatusColumn, ColumnName: "status", EnumValues: statuses}},
		Relationships: []query.Rel[NodeName, RelName]{{
			RelName: "CUSTOMER", NodeName: "CUSTOMERS",
			Joins: func(tracker query.AliasSuffixTracker, alias string, q psql.Joinable) query.JoinsOutput {
				c := query.UniqueAliased(tracker, db.Customers())
				return query.JoinsOutput{NewExpr: q.JoinAs(c).On(c.Id().EQ(psql.QI(alias, "customer_id"))), OutputAlias: c.Alias()}
			},
		}},
		SortByOptions: []query.SortByOption{query.SortByColumn(db.Orders(), query.SortByColumnInput{Display: "Newest", Value: "newest", Col: "id", Desc: true})},
	}, customers},
	Custom: query.Custom[NodeName, RelName, Comparison]{Prefix: "cf_", Supports: ..., ValidKey: ..., Resolve: loadCustomFields},
})

// in a request's transaction
prepared, err := schema.Prepare(session, q) // validates, then resolves custom fields once
page, err := query.List(session, prepared, db.Orders(), toOrder, tenantScope)
```

`schema.Validate(q)` checks a query without I/O, for a URL or a saved view before it's used. `schema.Prepare(nil, q)`
works without a session for a query with no custom fields.
`prepared.FilterConds` gives each root-level filter's condition on its own, for a caller combining them some other way
(a boolean expression's leaves, say). `schema.SortOption(q)` is the sort a query names.
