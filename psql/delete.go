package psql

type DeleteClause struct {
	left       Expr
	table_name string
	alias      string
}

func (s DeleteClause) SQL(r *RenderCtx) {
	if s.left != nil {
		s.left.SQL(r)
	}
	r.B.WriteString(" delete from ")
	r.B.WriteString(s.table_name)
	if s.alias != "" {
		r.B.WriteString(" ")
		r.B.WriteString(s.alias)
		r.B.WriteString(" ")
	}
}

func Delete(table_name string) DeleteClause {
	return DeleteClause{table_name: table_name}
}

func DeleteAs(table Aliasable) DeleteClause {
	return DeleteClause{table_name: table.Table(), alias: table.Alias()}
}

func (s DeleteClause) As(alias string) DeleteClause {
	s.alias = alias
	return s
}

func (s WithClause) Delete(table_name string) DeleteClause {
	return DeleteClause{left: s, table_name: table_name}
}

func (s WithClause) DeleteAs(table Aliasable) DeleteClause {
	return DeleteClause{left: s, table_name: table.Table(), alias: table.Alias()}
}
