package query

import (
	"slices"
	"strings"

	"github.com/factorialhq/factor/psql"
)

// Prepared owns a validated snapshot of a query with its fields resolved. It can compile multiple scoped lists in the
// same transaction without resolving them again (e.g. one live-page batch).
type Prepared[N Name, R Name, F FieldType, O Operator] struct {
	schema *Schema[N, R, F, O]
	query  Query[N, R, O]
	fields []resolvedField[R, O]
	lead   *Lead
}

// resolvedField is how one filter compiles: a static field joins its way to its column, a custom one is a condition
// of its own
type resolvedField[R Name, O Operator] struct {
	custom bool
	// joins is a static field stored on a related table (Field.Joins)
	joins   bool
	compile func(AliasSuffixTracker, string, psql.Joinable, Filter[R, O]) applyJoinsOutput
}

type applyJoinsOutput struct {
	newExpr   psql.Joinable // the query with joins applied to it
	whereCond psql.Expr
}

// Lead puts some root rows before the rest, ahead of the query's own sort, on every page. Row joins what tells them
// (at most one row per root row) and returns the test that is true for them. The test takes no arguments: it is
// repeated in DISTINCT ON and ORDER BY, which must match as written. Cursor tells whether the row a cursor names (by the
// item id it holds) is one of them, so pages keep that order.
type Lead struct {
	Row    func(root_alias string) (join func(psql.Joinable) psql.Joinable, lead psql.Expr)
	Cursor func(cursor_val string) psql.Expr
}

// WithLead is the query with lead's rows first
func (prepared Prepared[N, R, F, O]) WithLead(lead Lead) Prepared[N, R, F, O] {
	prepared.lead = &lead
	return prepared
}

func cloneQuery[N Name, R Name, O Operator](query Query[N, R, O]) Query[N, R, O] {
	query.Filters = slices.Clone(query.Filters)
	for i := range query.Filters {
		query.Filters[i].Value = slices.Clone(query.Filters[i].Value)
		query.Filters[i].RelationshipPath = slices.Clone(query.Filters[i].RelationshipPath)
	}
	return query
}

func staticField[R Name, O Operator, F FieldType](field Field[F]) resolvedField[R, O] {
	return resolvedField[R, O]{
		joins: field.Joins != nil,
		compile: func(tracker AliasSuffixTracker, alias string, expr psql.Joinable, filter Filter[R, O]) applyJoinsOutput {
			if field.Joins != nil {
				joined := field.Joins(tracker, alias, expr)
				expr, alias = joined.NewExpr, joined.OutputAlias
			}
			return applyJoinsOutput{newExpr: expr, whereCond: filter.WhereCond(psql.QI(alias, field.ColumnName))}
		},
	}
}

// Prepare validates the query and resolves its fields. Static fields need no I/O; custom fields' definitions, for
// every filter that names one, come from Custom.Resolve in one call.
func (s *Schema[N, R, F, O]) Prepare(session psql.Session, query Query[N, R, O]) (Prepared[N, R, F, O], error) {
	if err := s.Validate(query); err != nil {
		return Prepared[N, R, F, O]{}, err
	}
	return s.prepare(session, query)
}

// prepare resolves an already validated query. Without a session, custom fields are an error
func (s *Schema[N, R, F, O]) prepare(session psql.Session, query Query[N, R, O]) (Prepared[N, R, F, O], error) {
	prepared := Prepared[N, R, F, O]{schema: s, query: cloneQuery(query), fields: make([]resolvedField[R, O], len(query.Filters))}
	custom := []CustomFilter[N, R, O]{}
	at := []int{}
	for i, filter := range prepared.query.Filters {
		node, _ := s.NodeAt(query.RootNodeName, filter.RelationshipPath)
		if field, ok := node.Field(filter.FieldName); ok {
			prepared.fields[i] = staticField[R, O](field)
			continue
		}
		if session == nil || s.custom.Resolve == nil {
			return Prepared[N, R, F, O]{}, invalid("Custom fields require query preparation with a session.")
		}
		custom = append(custom, CustomFilter[N, R, O]{
			Node: node.NodeName, Key: strings.TrimPrefix(filter.FieldName, s.custom.Prefix), Filter: filter,
		})
		at = append(at, i)
	}
	if len(custom) == 0 {
		return prepared, nil
	}
	resolved, err := s.custom.Resolve(session, custom)
	if err != nil {
		return Prepared[N, R, F, O]{}, err
	}
	assertInternal(len(resolved) == len(custom), "Custom.Resolve must return one field per filter")
	for j, i := range at {
		where := resolved[j].Where
		assertInternal(where != nil, "Custom.Resolve must return a Where for every filter")
		if resolved[j].Value != nil {
			prepared.query.Filters[i].Value = resolved[j].Value
		}
		prepared.fields[i] = resolvedField[R, O]{
			custom: true,
			compile: func(tracker AliasSuffixTracker, alias string, expr psql.Joinable, filter Filter[R, O]) applyJoinsOutput {
				return applyJoinsOutput{newExpr: expr, whereCond: where(tracker, alias, filter)}
			},
		}
	}
	return prepared, nil
}

// FilterConds is each filter's condition on the root row aliased alias, in order, for a caller that combines them
// itself rather than running the query (as a boolean expression's leaves, say). Only for filters on the root's own
// columns: one with a relationship path or on a joined field needs ToExpr.
func (prepared Prepared[N, R, F, O]) FilterConds(tracker AliasSuffixTracker, alias string) []psql.Expr {
	conds := make([]psql.Expr, len(prepared.query.Filters))
	for i, filter := range prepared.query.Filters {
		field := prepared.fields[i]
		assertInternal(len(filter.RelationshipPath) == 0 && !field.joins, "FilterConds takes filters on the root's own columns only.")
		cond := field.compile(tracker, alias, nil, filter).whereCond
		if filter.Not {
			cond = psql.Wrap(psql.Not(cond))
		}
		conds[i] = cond
	}
	return conds
}
