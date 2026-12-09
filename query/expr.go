package query

import (
	"fmt"
	"strconv"

	"github.com/factorialhq/factor/pagination"
	"github.com/factorialhq/factor/psql"
)

func applyJoins[N Name, R Name, F FieldType, O Operator](
	s *Schema[N, R, F, O],
	filter Filter[R, O],
	tracker AliasSuffixTracker,
	root_expr psql.Joinable,
	root_node Node[N, R, F],
	root_alias string,
	resolved resolvedField[R, O],
) applyJoinsOutput {
	expr := root_expr
	node := root_node
	alias := root_alias
	// apply all the joins to expr
	for _, rel_name := range filter.RelationshipPath {
		rel, ok := node.Rel(rel_name)
		assertInternal(ok, fmt.Sprintf("relationship '%s' on '%s' should be validated before this", rel_name, node.NodeName.String()))
		node, ok = s.Node(rel.NodeName)
		assertInternal(ok, "unexpected invalid rel node name, schema must be incorrect") // shouldnt hit
		joins := rel.Joins(tracker, alias, expr)
		alias = joins.OutputAlias
		expr = joins.NewExpr
	}

	return resolved.compile(tracker, alias, expr, filter)
}

func exprKey(expr psql.Expr) string {
	r := psql.RenderCtx{}
	expr.SQL(&r)
	return r.B.String()
}

func dedupeExprs(exprs []psql.Expr) []psql.Expr {
	seen := map[string]bool{}
	out := make([]psql.Expr, 0, len(exprs))
	for _, expr := range exprs {
		if expr == nil {
			continue
		}
		key := exprKey(expr)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, expr)
	}
	return out
}

// correlatedExists renders the filter as its own subquery correlated back to the root row:
// (select exists (select 1 from users users_2 ... where ... and users_2.id=users_1.id))
// Negated filters render as (not (select exists (...))).
func correlatedExists[N Name, R Name, F FieldType, O Operator](
	s *Schema[N, R, F, O],
	filter Filter[R, O],
	tracker AliasSuffixTracker,
	node Node[N, R, F],
	root_table psql.Aliasable,
	resolved resolvedField[R, O],
) psql.Expr {
	filter_table := psql.WithAlias(root_table, tracker.UniqueAlias(root_table))
	filter_root := psql.Select(psql.Raw("1")).FromAs(filter_table)
	output := applyJoins(s, filter, tracker, filter_root, node, filter_table.Alias(), resolved)
	subquery := output.newExpr.Where(
		output.whereCond,
		psql.Tuple(filter_table.PKs()...).EQ(psql.Tuple(root_table.PKs()...)), // correlate to root table
	)
	var exists psql.Expr = psql.Wrap(psql.SelectExists(psql.Wrap(subquery)))
	if resolved.custom {
		exists = psql.Exists(subquery)
	}
	if filter.Not {
		return psql.Wrap(psql.Not(exists))
	}
	return exists
}

// ToExpr compiles the query on root_table, which must be its root node's table, with scopes' conditions on the root
// row. It selects a page and two rows more (see Paginate)
func (prepared Prepared[N, R, F, O]) ToExpr(root_table psql.Aliasable, scopes ...Scope) psql.Expr {
	s := prepared.schema
	query := prepared.query
	assertInternal(s != nil, "query not prepared")
	node, ok := s.Node(query.RootNodeName)
	assertInternal(ok, "unexpected invalid query node name. should be validated before this")
	assertInternal(root_table.Table() == node.Table.Table(),
		fmt.Sprintf("expected node '%s' to match alias table name '%s'", node.Table.Table(), root_table.Table()))

	tracker := NewAliasSuffixTracker()
	root_table = psql.WithAlias(root_table, tracker.UniqueAlias(root_table)) // immediately put in alias we control

	option, err := sortOption(node, query)
	assertInternal(err == nil, "sort option should be validated before this")

	sort_joins, order_by_clauses := option.OrderBy(tracker, root_table.Alias())
	backward := query.Pagination.PageDirection() == pagination.DirectionBackward
	if backward {
		for i := range order_by_clauses {
			order_by_clauses[i].Desc = !order_by_clauses[i].Desc
		}
	}
	// the lead's rows first (true sorts after false), last when paging backward
	var lead_join func(psql.Joinable) psql.Joinable
	var lead_row psql.Expr
	if prepared.lead != nil {
		lead_join, lead_row = prepared.lead.Row(root_table.Alias())
		order_by_clauses = append([]psql.Order{{Expr: lead_row, Desc: !backward}}, order_by_clauses...)
	}

	// EVALUATE LATER:
	// For now I'm just appending the pks to the end of every distinct on
	// 	not sure how the planner will manage that, but with just Exprs you can't
	// 	tell if which pk(s) have been already in the order_by_conds
	order_exprs := make([]psql.Expr, len(order_by_clauses))
	for i, cond := range order_by_clauses {
		order_exprs[i] = cond.Expr
	}
	distinct_exprs := append(order_exprs, root_table.PKs()...)

	var final_statement psql.Joinable = root_table.SelectDistinctOn(dedupeExprs(distinct_exprs))
	if sort_joins != nil {
		final_statement = sort_joins(root_table.Alias(), final_statement)
	}
	if lead_join != nil {
		final_statement = lead_join(final_statement)
	}

	where_conds := make([]psql.Expr, 0)
	for _, scope := range scopes {
		where_conds = append(where_conds, scope(root_table.Alias())...)
	}
	if query.Search != "" && node.Search != nil {
		statment_with_search_joins, search_where_conditions := node.Search(
			tracker, root_table.Alias(), final_statement, query.Search,
		)
		for _, search_where_condition := range search_where_conditions {
			where_conds = append(where_conds, psql.Wrap(search_where_condition))
		}
		final_statement = statment_with_search_joins
	}
	// Examples in TestQueryExecute should illuminate the difference in approach between MatchesAny vs !MatchesAny
	if query.MatchesAny {
		// each filter makes its own subquery, joined together with 'or' and correlates back to the root
		// like this:
		/*
			select distinct on (id), name, email...
			from users u
			where exists (select 1 from users1 ... where ... u.id=users1.id) or (select 1 from users2 ... u.id=users2.id)
		*/
		any_conds := []psql.Expr{}
		for i, filter := range query.Filters {
			resolved := prepared.fields[i]
			if resolved.custom && len(filter.RelationshipPath) == 0 {
				cond := resolved.compile(tracker, root_table.Alias(), final_statement, filter).whereCond
				if filter.Not {
					cond = psql.Wrap(psql.Not(cond))
				}
				any_conds = append(any_conds, cond)
			} else {
				any_conds = append(any_conds, correlatedExists(s, filter, tracker, node, root_table, resolved))
			}
		}
		if len(any_conds) > 0 {
			where_conds = append(where_conds, psql.Or(any_conds...))
		}
	} else {
		// Add all the joins to the root query, then add all the where clauses joined together with 'and'
		// 	like this: select distinct on (id) * from users join ... on ... where roles.name='..' and user.name like '...'
		for i, filter := range query.Filters {
			resolved := prepared.fields[i]
			if resolved.custom && len(filter.RelationshipPath) == 0 {
				cond := resolved.compile(tracker, root_table.Alias(), final_statement, filter).whereCond
				if filter.Not {
					cond = psql.Wrap(psql.Not(cond))
				}
				where_conds = append(where_conds, cond)
				continue
			}
			if filter.Not {
				// joining would only drop the matching related rows, not the root row
				where_conds = append(where_conds, correlatedExists(s, filter, tracker, node, root_table, resolved))
				continue
			}
			output := applyJoins(s, filter, tracker, final_statement, node, root_table.Alias(), resolved)
			final_statement = output.newExpr
			where_conds = append(where_conds, output.whereCond)
		}
	}
	// Handle cursor
	raw_cursor, _ := query.Pagination.Cursor.Get()
	if raw_cursor != "" {
		// Prepare validated the direction, the cursor and its sort
		decoded_cursor, err := pagination.DecodeCursor(raw_cursor)
		assertInternal(err == nil, "cursor should be validated before this")
		// NewSchema checks that these are not omit vals
		cursor_lte, ok := option.CursorLte.Get()
		assertInternal(ok, "Sort option has no cursor direction.")
		if backward {
			cursor_lte = !cursor_lte
		}
		cursor_conds := []psql.Expr{}
		if option.CursorValToCond != nil {
			cursor_conds = option.CursorValToCond(
				tracker,
				root_table.Alias(),
				decoded_cursor.Val,
				cursor_lte,
			)
		} else {
			pk_cols := psql.Tuple(root_table.PKs()...)
			cursor_val := psql.Tuple(psql.Arg(decoded_cursor.Val))
			if cursor_lte {
				cursor_conds = append(cursor_conds, pk_cols.LTE(cursor_val))
			} else {
				cursor_conds = append(cursor_conds, pk_cols.GTE(cursor_val))
			}
		}
		// with a lead, the sort's own cursor applies among rows on the cursor's side of it; the other side is past it
		// (rows out of the lead going forward, rows in it going backward)
		if prepared.lead != nil {
			row, at := psql.Wrap(lead_row), psql.Wrap(prepared.lead.Cursor(decoded_cursor.Val))
			past := psql.And(psql.Not(row), at)
			if backward {
				past = psql.And(row, psql.Not(at))
			}
			cursor_conds = []psql.Expr{psql.Or(past, psql.And(append([]psql.Expr{row.EQ(at)}, cursor_conds...)...))}
		}
		where_conds = append(where_conds, cursor_conds...)
	}

	limit_num := query.Pagination.PageSize() + 2
	return final_statement.
		Where(where_conds...).
		OrderBy(order_by_clauses...).
		Limit(psql.Raw(strconv.Itoa(limit_num)))
}
