package psql

func As(expr Expr, alias string) BinaryOpClause {
	return BinaryOpClause{
		left:  expr,
		op:    " ",
		right: Raw(alias),
	}
}
func Cast(expr Expr, pg_type string) BinaryOpClause {
	return BinaryOpClause{left: expr, op: "::", right: Raw(pg_type)}
}

func Any(expr Expr) BinaryOpClause {
	return BinaryOpClause{left: Raw(""), op: " any ", right: Wrap(expr)}
}

type BinaryOpClause struct {
	left  Expr
	op    string
	right Expr
}

func (s BinaryOpClause) SQL(r *RenderCtx) {
	s.left.SQL(r)
	r.B.WriteString(s.op)
	s.right.SQL(r)
}

// parenthesized like Or(), so it keeps its meaning wherever it is nested
func (s BinaryOpClause) Or(right Expr) Expr {
	return Or(s, right)
}

// parenthesized like And(), so it keeps its meaning wherever it is nested
func (s BinaryOpClause) And(right Expr) Expr {
	return And(s, right)
}

func (s BinaryOpClause) EQ(right Expr) BinaryOpClause {
	return BinaryOpClause{left: s, right: right, op: " = "}
}

func (s BinaryOpClause) NEQ(expr Expr) BinaryOpClause {
	return BinaryOpClause{left: s, op: " != ", right: expr}
}

func (s BinaryOpClause) Plus(right Expr) BinaryOpClause {
	return BinaryOpClause{left: s, right: right, op: " + "}
}

func (s BinaryOpClause) LT(expr Expr) BinaryOpClause {
	return BinaryOpClause{left: s, op: " < ", right: expr}
}

func (s BinaryOpClause) GT(expr Expr) BinaryOpClause {
	return BinaryOpClause{left: s, op: " > ", right: expr}
}

func (s BinaryOpClause) LTE(expr Expr) BinaryOpClause {
	return BinaryOpClause{left: s, op: " <= ", right: expr}
}

func (s BinaryOpClause) GTE(expr Expr) BinaryOpClause {
	return BinaryOpClause{left: s, op: " >= ", right: expr}
}
