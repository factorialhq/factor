package psql

type ValuesClause struct {
	left   Expr
	tuples []Expr
}

func (s ValuesClause) SQL(r *RenderCtx) {
	s.left.SQL(r)
	r.B.WriteString(" values ")
	ListClause{Exprs: s.tuples}.SQL(r)
}

func Values(tuples ...Expr) ValuesClause {
	return ValuesClause{tuples: tuples, left: Raw("")}
}

func (s InsertClause) Values(tuples ...Expr) ValuesClause {
	return ValuesClause{tuples: tuples, left: s}
}
