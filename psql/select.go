package psql

type SelectClause struct {
	left             Expr
	Cols             []Expr
	exists           bool
	distinct         bool // this is only for distinct, not distinct on
	distinct_on_cols []Expr
}

func (s SelectClause) SQL(r *RenderCtx) {
	if s.left != nil {
		s.left.SQL(r)
		r.B.WriteString(" ")
	}
	sep := GroupSep{Sep: ", ", Exprs: s.Cols}
	r.B.WriteString("select ")
	if s.exists {
		r.B.WriteString("exists ")
	}
	if s.distinct {
		r.B.WriteString("distinct ")
	}
	if s.distinct_on_cols != nil {
		r.B.WriteString("distinct on ")
		d := WrapClause{inner: GroupSep{Sep: ", ", Exprs: s.distinct_on_cols}}
		d.SQL(r)
		r.B.WriteString(" ")
	}
	sep.SQL(r)
}

func Select(cols ...Expr) SelectClause {
	return SelectClause{Cols: cols}
}

func (s InsertClause) Select(cols ...Expr) SelectClause {
	return SelectClause{left: s, Cols: cols}
}

func (s UnionClause) Select(cols ...Expr) SelectClause {
	return SelectClause{left: s, Cols: cols}
}

func (s WithClause) Select(cols ...Expr) SelectClause {
	return SelectClause{left: s, Cols: cols}
}

func SelectExists(cols ...Expr) SelectClause {
	return SelectClause{Cols: cols, exists: true}
}

func (s InsertClause) SelectExists(cols ...Expr) SelectClause {
	return SelectClause{left: s, Cols: cols, exists: true}
}
func (s UnionClause) SelectExists(cols ...Expr) SelectClause {
	return SelectClause{left: s, Cols: cols, exists: true}
}
func (s WithClause) SelectExists(cols ...Expr) SelectClause {
	return SelectClause{left: s, Cols: cols, exists: true}
}

func SelectDistinct(cols ...Expr) SelectClause {
	return SelectClause{Cols: cols, distinct: true}
}

func (s InsertClause) SelectDistinct(cols ...Expr) SelectClause {
	return SelectClause{left: s, Cols: cols, distinct: true}
}
func (s UnionClause) SelectDistinct(cols ...Expr) SelectClause {
	return SelectClause{left: s, Cols: cols, distinct: true}
}
func (s WithClause) SelectDistinct(cols ...Expr) SelectClause {
	return SelectClause{left: s, Cols: cols, distinct: true}
}

func SelectDistinctOn(distinct_on []Expr, cols ...Expr) SelectClause {
	return SelectClause{Cols: cols, distinct_on_cols: distinct_on}
}

func (s InsertClause) SelectDistinctOn(distinct_on []Expr, cols ...Expr) SelectClause {
	return SelectClause{left: s, Cols: cols, distinct_on_cols: distinct_on}
}
func (s UnionClause) SelectDistinctOn(distinct_on []Expr, cols ...Expr) SelectClause {
	return SelectClause{left: s, Cols: cols, distinct_on_cols: distinct_on}
}
func (s WithClause) SelectDistinctOn(distinct_on []Expr, cols ...Expr) SelectClause {
	return SelectClause{left: s, Cols: cols, distinct_on_cols: distinct_on}
}
