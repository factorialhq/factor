package psql

type WhenClause struct {
	cond Expr
	val  Expr
}

func (s WhenClause) SQL(r *RenderCtx) {
	r.B.WriteString(" when ")
	s.cond.SQL(r)
	r.B.WriteString(" then ")
	s.val.SQL(r)
}

func When(cond Expr, val Expr) WhenClause {
	return WhenClause{cond: cond, val: val}
}

type CaseClause struct {
	conds   []WhenClause
	elseVal Expr
}

func (s CaseClause) SQL(r *RenderCtx) {
	r.B.WriteString(" case ")
	for _, c := range s.conds {
		c.SQL(r)
	}
	if s.elseVal != nil {
		r.B.WriteString(" else ")
		s.elseVal.SQL(r)
	}
	r.B.WriteString(" end ")
}

func Case(when ...WhenClause) CaseClause {
	return CaseClause{conds: when}
}

func (s CaseClause) Else(val Expr) CaseClause {
	s.elseVal = val
	return s
}
