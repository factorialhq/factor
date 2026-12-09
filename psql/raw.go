package psql

func Raw(s string) RawClause {
	return RawClause{raw: s}
}

// qualify an identifier with an alias
func QI(alias string, column string) RawClause {
	return Raw(alias + "." + column)
}

func Quote(lit string) RawClause {
	return RawClause{raw: "'" + lit + "'", literal: true}
}

func (s RawClause) Cast(pg_type string) BinaryOpClause {
	return BinaryOpClause{left: s, op: "::", right: Raw(pg_type)}
}

type RawClause struct {
	raw     string
	literal bool // from Quote: masked in a Shape
}

func (s RawClause) SQL(r *RenderCtx) {
	if r.Shape && s.literal {
		r.B.WriteString("'?'")
		return
	}
	r.B.WriteString(s.raw)
}

func (s RawClause) As(alias string) BinaryOpClause {
	return BinaryOpClause{left: s, op: " ", right: Raw(alias)}
}

func (s RawClause) EQ(right Expr) BinaryOpClause {
	return BinaryOpClause{left: s, right: right, op: " = "}
}

func (s RawClause) NEQ(expr Expr) BinaryOpClause {
	return BinaryOpClause{left: s, op: " != ", right: expr}
}

// parenthesized like Or(), so it keeps its meaning wherever it is nested
func (s RawClause) Or(right Expr) Expr {
	return Or(s, right)
}

// parenthesized like And(), so it keeps its meaning wherever it is nested
func (s RawClause) And(right Expr) Expr {
	return And(s, right)
}

func (s RawClause) Plus(right Expr) BinaryOpClause {
	return BinaryOpClause{left: s, right: right, op: " + "}
}

func (s RawClause) In(items ...Expr) BinaryOpClause {
	return BinaryOpClause{left: s, op: " in ", right: Wrap(ListClause{Exprs: items})}
}

func (s RawClause) NotIn(items ...Expr) BinaryOpClause {
	return BinaryOpClause{left: s, op: " not in ", right: Wrap(ListClause{Exprs: items})}
}

func (s RawClause) IsDistinctFrom(expr Expr) BinaryOpClause {
	return BinaryOpClause{left: s, op: " is distinct from ", right: expr}
}

func (s RawClause) IsNotDistinctFrom(expr Expr) BinaryOpClause {
	return BinaryOpClause{left: s, op: " is not distinct from ", right: expr}
}

func (s RawClause) IsNull() BinaryOpClause {
	return BinaryOpClause{left: s, op: " is null ", right: Raw("")}
}

func (s RawClause) IsNotNull() BinaryOpClause {
	return BinaryOpClause{left: s, op: " is not null ", right: Raw("")}
}

func (s RawClause) LT(expr Expr) BinaryOpClause {
	return BinaryOpClause{left: s, op: " < ", right: expr}
}

func (s RawClause) GT(expr Expr) BinaryOpClause {
	return BinaryOpClause{left: s, op: " > ", right: expr}
}

func (s RawClause) LTE(expr Expr) BinaryOpClause {
	return BinaryOpClause{left: s, op: " <= ", right: expr}
}

func (s RawClause) GTE(expr Expr) BinaryOpClause {
	return BinaryOpClause{left: s, op: " >= ", right: expr}
}

func (s RawClause) Like(right Expr) BinaryOpClause {
	return BinaryOpClause{left: s, right: right, op: " like "}
}

func (s RawClause) ILike(right Expr) BinaryOpClause {
	return BinaryOpClause{left: s, right: right, op: " ilike "}
}

func (s RawClause) NotLike(right Expr) BinaryOpClause {
	return BinaryOpClause{left: s, right: right, op: " not like "}
}

func (s RawClause) NotILike(right Expr) BinaryOpClause {
	return BinaryOpClause{left: s, right: right, op: " not ilike "}
}

func Not(expr Expr) BinaryOpClause {
	return BinaryOpClause{left: Raw(""), op: "not ", right: expr}
}

func (s RawClause) Concat(expr Expr) BinaryOpClause {
	return BinaryOpClause{left: s, op: " || ", right: expr}
}

func (s RawClause) Mul(right Expr) BinaryOpClause {
	return BinaryOpClause{left: s, right: right, op: " * "}
}
