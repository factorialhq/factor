package psql

type ReturningClause struct {
	left Expr
	cols []Expr
}

func (s ReturningClause) SQL(r *RenderCtx) {
	s.left.SQL(r)
	r.B.WriteString(" returning ")
	GroupSep{Sep: ", ", Exprs: s.cols}.SQL(r)
}

func (s ValuesClause) Returning(cols ...Expr) ReturningClause {
	return ReturningClause{left: s, cols: cols}
}

func (s LimitClause) Returning(cols ...Expr) ReturningClause {
	return ReturningClause{left: s, cols: cols}
}
func (s GroupByClause) Returning(cols ...Expr) ReturningClause {
	return ReturningClause{left: s, cols: cols}
}
func (s OrderByClause) Returning(cols ...Expr) ReturningClause {
	return ReturningClause{left: s, cols: cols}
}
func (s WhereClause) Returning(cols ...Expr) ReturningClause {
	return ReturningClause{left: s, cols: cols}
}
func (s FromClause) Returning(cols ...Expr) ReturningClause {
	return ReturningClause{left: s, cols: cols}
}
func (s DeleteClause) Returning(cols ...Expr) ReturningClause {
	return ReturningClause{left: s, cols: cols}
}
func (s UpdateClause) Returning(cols ...Expr) ReturningClause {
	return ReturningClause{left: s, cols: cols}
}

func (s OnConflictClause) Returning(cols ...Expr) ReturningClause {
	return ReturningClause{left: s, cols: cols}
}

// insert into ... select ... returning ...
func (s InsertClause) Returning(cols ...Expr) ReturningClause {
	return ReturningClause{left: s, cols: cols}
}
