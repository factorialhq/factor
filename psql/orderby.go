package psql

type OrderByClause struct {
	left Expr
	cols []Order
}

func (s OrderByClause) SQL(r *RenderCtx) {
	s.left.SQL(r)
	if len(s.cols) == 0 {
		return
	}
	r.B.WriteString(" order by ")
	for i, c := range s.cols {

		if c.Expr == nil {
			continue
		}
		c.Expr.SQL(r)
		order := " asc"
		if c.Desc {
			order = " desc"
		}
		// NOTE: the postgres default unspecified behavior is nulls first when DESC and nulls last otherwise
		// 	the default for us will always be nulls last
		if c.NullFirst {
			order += " nulls first"
		} else {
			order += " nulls last"
		}
		r.B.WriteString(order)
		if i < len(s.cols)-1 {
			r.B.WriteString(", ")
		}
	}
}

type Order struct {
	Expr      Expr
	Desc      bool // defaults false, so defaults to asc, same as postgres
	NullFirst bool // NullFirst b/c wanted default to be nulls last
}

func (s FromClause) OrderBy(order_by ...Order) OrderByClause {
	return OrderByClause{left: s, cols: order_by}
}

func (s JoinClause) OrderBy(order_by ...Order) OrderByClause {
	return OrderByClause{left: s, cols: order_by}
}

func (s WhereClause) OrderBy(order_by ...Order) OrderByClause {
	return OrderByClause{left: s, cols: order_by}
}

func (s GroupByClause) OrderBy(order_by ...Order) OrderByClause {
	return OrderByClause{left: s, cols: order_by}
}
