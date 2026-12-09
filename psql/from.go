package psql

type FromClause struct {
	prev        Expr
	from        Expr
	table_alias string
	col_aliases []string
}

func (s FromClause) As(alias string) FromClause {
	s.table_alias = alias
	return s
}

func (s FromClause) AsTable(table_alias string, cols ...string) FromClause {
	s.table_alias = table_alias
	s.col_aliases = cols
	return s
}

func (s FromClause) SQL(r *RenderCtx) {
	if s.col_aliases != nil {
		s.from = Wrap(s.from)
	}
	alias := ""
	if s.table_alias != "" {
		alias = " " + s.table_alias
	}
	s.prev.SQL(r)
	r.B.WriteString(" from ")
	s.from.SQL(r)
	r.B.WriteString(alias)

	if s.col_aliases != nil {
		cols := make([]Expr, 0, len(s.col_aliases))
		for _, c := range s.col_aliases {
			cols = append(cols, Raw(c))
		}
		Wrap(GroupSep{Sep: ", ", Exprs: cols}).SQL(r)
	}
}

func (s SelectClause) From(table Expr) FromClause {
	return FromClause{from: table, prev: s}
}

func (s UpdateClause) From(table Expr) FromClause {
	return FromClause{from: table, prev: s}
}

func (s SelectClause) FromAs(alias Aliasable) FromClause {
	return FromClause{
		prev:        s,
		from:        Raw(alias.Table()),
		table_alias: alias.Alias(),
	}
}

func (s UpdateClause) FromAs(alias Aliasable) FromClause {
	return FromClause{
		prev:        s,
		from:        Raw(alias.Table()),
		table_alias: alias.Alias(),
	}
}
