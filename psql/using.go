package psql

type UsingClause struct {
	left  Expr
	table string
	alias string
}

func (s UsingClause) SQL(r *RenderCtx) {
	s.left.SQL(r)
	r.B.WriteString(" using ")
	r.B.WriteString(s.table)
	if s.alias != "" {
		r.B.WriteString(" ")
		r.B.WriteString(s.alias)
		r.B.WriteString(" ")
	}
}

func (s UsingClause) As(alias string) UsingClause {
	s.alias = alias
	return s
}

func (s DeleteClause) Using(table string) UsingClause {
	return UsingClause{left: s, table: table}
}

func (s DeleteClause) UsingAs(alias Aliasable) UsingClause {
	return UsingClause{left: s, table: alias.Table(), alias: alias.Alias()}
}
