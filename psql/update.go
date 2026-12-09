package psql

type SetClause struct {
	col  Expr
	expr Expr
}

func (s SetClause) SQL(r *RenderCtx) {
	BinaryOpClause{left: s.col, op: "=", right: s.expr}.SQL(r)
}

func Set(col_name string, val Expr) SetClause {
	return SetClause{col: Raw(col_name), expr: val}
}

func SetAs(col Expr, val Expr) SetClause {
	return SetClause{col: col, expr: val}
}

type UpdateClause struct {
	left       Expr
	table_name string
	alias      string
	set_cols   []SetClause
}

func (s UpdateClause) SQL(r *RenderCtx) {
	if s.left != nil {
		s.left.SQL(r)
	}
	r.B.WriteString(" update ")
	if s.table_name != "" {
		r.B.WriteString(s.table_name)
	}
	r.B.WriteString(" ")
	if s.alias != "" {
		r.B.WriteString(s.alias)
	}
	r.B.WriteString(" set ")
	cols := make([]Expr, 0, len(s.set_cols))
	for _, c := range s.set_cols {
		cols = append(cols, c)
	}
	GroupSep{Sep: ", ", Exprs: cols}.SQL(r)
}

func UpdateAs(table Aliasable, set_cols ...SetClause) UpdateClause {
	return UpdateClause{table_name: table.Table(), alias: table.Alias(), set_cols: set_cols}
}

func Update(table_name string, set_cols ...SetClause) UpdateClause {
	return UpdateClause{table_name: table_name, set_cols: set_cols}
}

func (s WithClause) UpdateAs(table Aliasable, set_cols ...SetClause) UpdateClause {
	return UpdateClause{left: s, table_name: table.Table(), alias: table.Alias(), set_cols: set_cols}
}

func (s WithClause) Update(table_name string, set_cols ...SetClause) UpdateClause {
	return UpdateClause{left: s, table_name: table_name, set_cols: set_cols}
}

func (s OnConflictClause) Update(set_cols ...SetClause) UpdateClause {
	return UpdateClause{left: s, set_cols: set_cols}
}
