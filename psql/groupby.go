package psql

type GroupByClause struct {
	left Expr
	cols []Expr
}

func (s FromClause) GroupBy(cols ...Expr) GroupByClause {
	return GroupByClause{left: s, cols: cols}
}
func (s JoinClause) GroupBy(cols ...Expr) GroupByClause {
	return GroupByClause{left: s, cols: cols}
}
func (s WhereClause) GroupBy(cols ...Expr) GroupByClause {
	return GroupByClause{left: s, cols: cols}
}

func (s GroupByClause) SQL(r *RenderCtx) {
	s.left.SQL(r)
	r.B.WriteString(" group by ")
	cols_str := GroupSep{Sep: ", ", Exprs: s.cols}
	cols_str.SQL(r)
}

type HavingClause struct {
	prev Expr
	next []Expr
}

func (s GroupByClause) Having(expr ...Expr) HavingClause {
	return HavingClause{prev: s, next: expr}
}

func (s HavingClause) SQL(r *RenderCtx) {
	s.prev.SQL(r)
	r.B.WriteString(" having ")
	having_clause := GroupSep{Sep: " and ", Exprs: s.next}
	having_clause.SQL(r)
}
