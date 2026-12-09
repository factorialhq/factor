package psql

import "github.com/aarondl/opt/omit"

type WindowClause struct {
	left         Expr
	partition_by omit.Val[BinaryOpClause]
	order_by     omit.Val[BinaryOpClause]
}

func (s WindowClause) SQL(r *RenderCtx) {
	p := s.partition_by.GetOr(BinaryOpClause{left: Raw(""), right: Raw("")})
	o := s.order_by.GetOr(BinaryOpClause{left: Raw(""), right: Raw("")})
	BinaryOpClause{left: s.left, op: " over ", right: Wrap(GroupSep{Sep: "", Exprs: []Expr{p, o}})}.SQL(r)
}

func (s FuncClause) Over() WindowClause {
	return WindowClause{left: s}
}

func (s RawClause) Over() WindowClause {
	return WindowClause{left: s}
}

func (s WindowClause) PartitionBy(cols ...Expr) WindowClause {
	s.partition_by = omit.From(BinaryOpClause{left: Raw(""), op: " partition by ", right: GroupSep{Sep: ", ", Exprs: cols}})
	return s
}

func (s WindowClause) OrderBy(cols ...Expr) WindowClause {
	s.order_by = omit.From(BinaryOpClause{left: Raw(""), op: " order by ", right: GroupSep{Sep: ", ", Exprs: cols}})
	return s
}
