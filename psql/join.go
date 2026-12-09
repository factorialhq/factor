package psql

type Joinable interface {
	Expr
	Join(table Expr) JoinClause
	JoinAs(table Aliasable) JoinClause
	LeftJoin(table Expr) JoinClause
	LeftJoinAs(table Aliasable) JoinClause
	OrderBy(order_by ...Order) OrderByClause

	// this is needed to chain the final where when resolving a query,
	// but you can't return a where clause from a relationship,
	// because WhereClause isn't actually Joinable, while the other clauses in
	// this interface are
	Where(conds ...Expr) WhereClause
}

type JoinClause struct {
	join_type string
	left      Expr
	alias     string
	table     Expr
	conds     []Expr
}

func (s JoinClause) On(conds ...Expr) JoinClause {
	s.conds = conds
	return s
}

func (s JoinClause) As(alias string) JoinClause {
	s.alias = alias
	return s
}

func (s JoinClause) SQL(r *RenderCtx) {
	alias := ""
	if s.alias != "" {
		alias = " " + s.alias
	}

	s.left.SQL(r)
	r.B.WriteString(s.join_type)
	s.table.SQL(r)
	r.B.WriteString(alias)
	if s.conds != nil {
		r.B.WriteString(" on ")
		GroupSep{Sep: " and ", Exprs: s.conds}.SQL(r)
	}
}

func (s FromClause) Join(table Expr) JoinClause {
	return JoinClause{
		join_type: " join ",
		left:      s,
		table:     table,
	}
}

func (s JoinClause) Join(table Expr) JoinClause {
	return JoinClause{
		table:     table,
		join_type: " join ",
		left:      s,
	}
}

func (s UsingClause) Join(table Expr) JoinClause {
	return JoinClause{
		table:     table,
		join_type: " join ",
		left:      s,
	}
}

func (s FromClause) LeftJoin(table Expr) JoinClause {
	return JoinClause{
		join_type: " left join ",
		left:      s,
		table:     table,
	}
}

func (s JoinClause) LeftJoin(table Expr) JoinClause {
	return JoinClause{
		table:     table,
		join_type: " left join ",
		left:      s,
	}
}

func (s UsingClause) LeftJoin(table Expr) JoinClause {
	return JoinClause{
		table:     table,
		join_type: " left join ",
		left:      s,
	}
}

func (s FromClause) CrossJoin(table Expr) JoinClause {
	return JoinClause{
		join_type: " cross join ",
		left:      s,
		table:     table,
	}
}

func (s JoinClause) CrossJoin(table Expr) JoinClause {
	return JoinClause{
		table:     table,
		join_type: " cross join ",
		left:      s,
	}
}

func (s UsingClause) CrossJoin(table Expr) JoinClause {
	return JoinClause{
		table:     table,
		join_type: " cross join ",
		left:      s,
	}
}

func (s FromClause) JoinAs(alias Aliasable) JoinClause {
	return JoinClause{
		alias:     alias.Alias(),
		join_type: " join ",
		left:      s,
		table:     Raw(alias.Table()),
	}
}

func (s JoinClause) JoinAs(alias Aliasable) JoinClause {
	return JoinClause{
		alias:     alias.Alias(),
		join_type: " join ",
		left:      s,
		table:     Raw(alias.Table()),
	}
}

func (s UsingClause) JoinAs(alias Aliasable) JoinClause {
	return JoinClause{
		alias:     alias.Alias(),
		join_type: " join ",
		left:      s,
		table:     Raw(alias.Table()),
	}
}

func (s FromClause) LeftJoinAs(alias Aliasable) JoinClause {
	return JoinClause{
		alias:     alias.Alias(),
		join_type: " left join ",
		left:      s,
		table:     Raw(alias.Table()),
	}
}

func (s JoinClause) LeftJoinAs(alias Aliasable) JoinClause {
	return JoinClause{
		alias:     alias.Alias(),
		join_type: " left join ",
		left:      s,
		table:     Raw(alias.Table()),
	}
}

func (s UsingClause) LeftJoinAs(alias Aliasable) JoinClause {
	return JoinClause{
		alias:     alias.Alias(),
		join_type: " left join ",
		left:      s,
		table:     Raw(alias.Table()),
	}
}

func (s FromClause) CrossJoinAs(alias Aliasable) JoinClause {
	return JoinClause{
		alias:     alias.Alias(),
		join_type: " cross join ",
		left:      s,
		table:     Raw(alias.Table()),
	}
}

func (s JoinClause) CrossJoinAs(alias Aliasable) JoinClause {
	return JoinClause{
		alias:     alias.Alias(),
		join_type: " cross join ",
		left:      s,
		table:     Raw(alias.Table()),
	}
}

func (s UsingClause) CrossJoinAs(alias Aliasable) JoinClause {
	return JoinClause{
		alias:     alias.Alias(),
		join_type: " cross join ",
		left:      s,
		table:     Raw(alias.Table()),
	}
}

// JoinLateral joins a subquery that may read the tables before it, as alias: join lateral (sub) alias. Give it On, true
// when the subquery's where already ties it.
func (s FromClause) JoinLateral(sub Expr, alias string) JoinClause {
	return JoinClause{alias: alias, join_type: " join lateral ", left: s, table: Wrap(sub)}
}

func (s JoinClause) JoinLateral(sub Expr, alias string) JoinClause {
	return JoinClause{alias: alias, join_type: " join lateral ", left: s, table: Wrap(sub)}
}

func (s FromClause) LeftJoinLateral(sub Expr, alias string) JoinClause {
	return JoinClause{alias: alias, join_type: " left join lateral ", left: s, table: Wrap(sub)}
}

func (s JoinClause) LeftJoinLateral(sub Expr, alias string) JoinClause {
	return JoinClause{alias: alias, join_type: " left join lateral ", left: s, table: Wrap(sub)}
}
