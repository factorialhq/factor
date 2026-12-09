package psql

type WhereClause struct {
	prev   Expr
	next   []Expr
	exists bool
}

func (s WhereClause) SQL(r *RenderCtx) {
	s.prev.SQL(r)
	if len(s.next) == 0 {
		return
	}
	r.B.WriteString(" where ")
	if s.exists {
		r.B.WriteString(" exists ")
	}
	g := GroupSep{Sep: " and ", Exprs: s.next}
	g.SQL(r)
}

func (s FromClause) Where(expr ...Expr) WhereClause {
	return WhereClause{prev: s, next: expr}
}

func (s JoinClause) Where(expr ...Expr) WhereClause {
	return WhereClause{prev: s, next: expr}
}

func (s UpdateClause) Where(expr ...Expr) WhereClause {
	return WhereClause{prev: s, next: expr}
}

func (s DeleteClause) Where(expr ...Expr) WhereClause {
	return WhereClause{prev: s, next: expr}
}

func (s UsingClause) Where(expr ...Expr) WhereClause {
	return WhereClause{prev: s, next: expr}
}

func (s FromClause) WhereExists(expr ...Expr) WhereClause {
	return WhereClause{prev: s, next: expr, exists: true}
}

func (s JoinClause) WhereExists(expr ...Expr) WhereClause {
	return WhereClause{prev: s, next: expr, exists: true}
}

func (s UpdateClause) WhereExists(expr ...Expr) WhereClause {
	return WhereClause{prev: s, next: expr, exists: true}
}

func (s DeleteClause) WhereExists(expr ...Expr) WhereClause {
	return WhereClause{prev: s, next: expr, exists: true}
}

func (s UsingClause) WhereExists(expr ...Expr) WhereClause {
	return WhereClause{prev: s, next: expr, exists: true}
}
