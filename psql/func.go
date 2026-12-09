package psql

import (
	"fmt"
	"strconv"
)

type FuncClause struct {
	func_name string
	args      []Expr
}

func (s FuncClause) SQL(r *RenderCtx) {
	r.B.WriteString(s.func_name)
	Wrap(GroupSep{Sep: ", ", Exprs: s.args}).SQL(r)
}

func Func(func_name string, args ...Expr) FuncClause {
	return FuncClause{func_name: func_name, args: args}
}

func Coalesce(exprs ...Expr) FuncClause {
	return Func("coalesce", exprs...)
}

func ArrayAgg(expr Expr) FuncClause {
	return Func("array_agg", expr)
}

func (s FuncClause) GT(right Expr) BinaryOpClause {
	return BinaryOpClause{left: s, right: right, op: " > "}
}

func (s FuncClause) EQ(right Expr) BinaryOpClause {
	return BinaryOpClause{left: s, right: right, op: " = "}
}

func (s FuncClause) ILike(right Expr) BinaryOpClause {
	return BinaryOpClause{left: s, right: right, op: " ilike "}
}

// PercentileContClause renders percentile_cont(fraction) within group (order by expr). The fraction is
// rendered as a literal: an untyped param is ambiguous between the scalar and array overloads.
type PercentileContClause struct {
	fraction float64
	order    Expr
}

func (s PercentileContClause) SQL(r *RenderCtx) {
	r.B.WriteString("percentile_cont(")
	r.B.WriteString(strconv.FormatFloat(s.fraction, 'f', -1, 64))
	r.B.WriteString(") within group (order by ")
	s.order.SQL(r)
	r.B.WriteString(")")
}

func PercentileCont(fraction float64, order Expr) PercentileContClause {
	if fraction < 0 || fraction > 1 {
		panic(fmt.Sprintf("percentile_cont fraction %v out of [0, 1]", fraction))
	}
	return PercentileContClause{fraction: fraction, order: order}
}

// Exists is a predicate, without a scalar SELECT wrapper, so the planner can
// consider semi/anti joins when it appears in a WHERE clause.
func Exists(query Expr) FuncClause { return Func("exists", query) }
