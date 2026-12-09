package psql

type CTEClause struct {
	cte_name      string
	named_columns []string
	inner         Expr
}

func (s CTEClause) SQL(r *RenderCtx) {
	r.B.WriteString(s.cte_name)
	cols := make([]Expr, 0, len(s.named_columns))
	for _, c := range s.named_columns {
		cols = append(cols, Raw(c))
	}
	if len(s.named_columns) > 0 {
		Wrap(GroupSep{Sep: ", ", Exprs: cols}).SQL(r)
	}
	r.B.WriteString(" as ")
	Wrap(s.inner).SQL(r)
}

func CTE(cte_name string, named_columns ...string) CTEClause {
	return CTEClause{cte_name: cte_name, named_columns: named_columns}
}

func (s CTEClause) As(inner Expr) CTEClause {
	s.inner = inner
	return s
}

type WithClause struct {
	recursive bool
	ctes      []CTEClause
}

func (s WithClause) SQL(r *RenderCtx) {
	r.B.WriteString("with ")
	if s.recursive {
		r.B.WriteString(" recursive ")
	}
	exprs := make([]Expr, 0, len(s.ctes))
	for _, c := range s.ctes {
		exprs = append(exprs, c)
	}
	GroupSep{Sep: ",\n", Exprs: exprs}.SQL(r)
}

func With(ctes ...CTEClause) WithClause {
	return WithClause{ctes: ctes}
}

func WithRecursive(ctes ...CTEClause) WithClause {
	return WithClause{ctes: ctes, recursive: true}
}
