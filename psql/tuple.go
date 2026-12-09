package psql

type TupleClause struct {
	inner Expr
}

func (s TupleClause) SQL(r *RenderCtx) {
	s.inner.SQL(r)
}

func Tuple(items ...Expr) TupleClause {
	g := GroupSep{Exprs: items, Sep: ", "}
	return TupleClause{inner: WrapClause{inner: g}}
}

func (s TupleClause) In(items ...Expr) BinaryOpClause {
	return BinaryOpClause{left: s, op: " in ", right: Wrap(ListClause{Exprs: items})}
}

func (s TupleClause) NotIn(items ...Expr) BinaryOpClause {
	return BinaryOpClause{left: s, op: " not in ", right: Wrap(ListClause{Exprs: items})}
}

func (s TupleClause) EQ(item Expr) BinaryOpClause {
	return BinaryOpClause{left: s, op: " = ", right: item}
}

func (s TupleClause) LT(item Expr) BinaryOpClause {
	return BinaryOpClause{left: s, op: " < ", right: item}
}

func (s TupleClause) GT(item Expr) BinaryOpClause {
	return BinaryOpClause{left: s, op: " > ", right: item}
}

func (s TupleClause) GTE(item Expr) BinaryOpClause {
	return BinaryOpClause{left: s, op: " >= ", right: item}
}

func (s TupleClause) LTE(item Expr) BinaryOpClause {
	return BinaryOpClause{left: s, op: " <= ", right: item}
}

type Tupleable interface {
	Tuple() Expr
}

func ToTuples[T Tupleable](tuples []T) []Expr {
	result := make([]Expr, 0, len(tuples))
	for _, t := range tuples {
		result = append(result, t.Tuple())
	}
	return result
}
