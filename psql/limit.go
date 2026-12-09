package psql

type LimitClause struct {
	limit Expr
}

func (s LimitClause) SQL(r *RenderCtx) {
	s.limit.SQL(r)
}

func (s LimitClause) Offset(expr Expr) BinaryOpClause {
	return BinaryOpClause{left: s, op: " offset ", right: expr}
}

func (s FromClause) Limit(expr Expr) LimitClause {
	return LimitClause{limit: BinaryOpClause{left: s, op: " limit ", right: expr}}
}
func (s JoinClause) Limit(expr Expr) LimitClause {
	return LimitClause{limit: BinaryOpClause{left: s, op: " limit ", right: expr}}
}
func (s WhereClause) Limit(expr Expr) LimitClause {
	return LimitClause{limit: BinaryOpClause{left: s, op: " limit ", right: expr}}
}
func (s GroupByClause) Limit(expr Expr) LimitClause {
	return LimitClause{limit: BinaryOpClause{left: s, op: " limit ", right: expr}}
}
func (s OrderByClause) Limit(expr Expr) LimitClause {
	return LimitClause{limit: BinaryOpClause{left: s, op: " limit ", right: expr}}
}
