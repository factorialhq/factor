package psql

type OnConflictClause struct {
	left       Expr
	col_names  []string
	do_nothing bool
}

func (s OnConflictClause) SQL(r *RenderCtx) {
	s.left.SQL(r)
	r.B.WriteString(" on conflict ")
	if len(s.col_names) > 0 {
		exprs := make([]Expr, 0, len(s.col_names))
		for _, c := range s.col_names {
			exprs = append(exprs, Raw(c))
		}
		Wrap(GroupSep{Sep: ", ", Exprs: exprs}).SQL(r)
	}
	r.B.WriteString(" do ")
	if s.do_nothing {
		r.B.WriteString(" nothing ")
	}
}

func (s OnConflictClause) DoNothing() OnConflictClause {
	s.do_nothing = true
	return s
}

func (s ValuesClause) OnConflict(col_names ...string) OnConflictClause {
	return OnConflictClause{left: s, col_names: col_names}
}

func (s LimitClause) OnConflict(col_names ...string) OnConflictClause {
	return OnConflictClause{left: s, col_names: col_names}
}

func (s OrderByClause) OnConflict(col_names ...string) OnConflictClause {
	return OnConflictClause{left: s, col_names: col_names}
}

func (s GroupByClause) OnConflict(col_names ...string) OnConflictClause {
	return OnConflictClause{left: s, col_names: col_names}
}

func (s WhereClause) OnConflict(col_names ...string) OnConflictClause {
	return OnConflictClause{left: s, col_names: col_names}
}

func (s FromClause) OnConflict(col_names ...string) OnConflictClause {
	return OnConflictClause{left: s, col_names: col_names}
}
