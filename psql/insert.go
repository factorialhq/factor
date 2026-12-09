package psql

type InsertClause struct {
	prefix       Expr
	table        string
	alias        string
	cols         []string
	select_query Expr
}

func (s InsertClause) SQL(r *RenderCtx) {
	if s.prefix != nil {
		s.prefix.SQL(r)
		r.B.WriteString(" ")
	}
	r.B.WriteString("insert into ")
	alias := ""
	if s.alias != "" {
		alias = " as " + s.alias
	}
	r.B.WriteString(s.table)
	r.B.WriteString(alias)
	r.B.WriteString(" ")
	exprs := make([]Expr, 0)
	for _, c := range s.cols {
		exprs = append(exprs, Raw(c))
	}
	g := Wrap(GroupSep{Sep: ", ", Exprs: exprs})
	g.SQL(r)

	if s.select_query != nil {
		s.select_query.SQL(r)
	}
}

func Insert(table string, cols ...string) InsertClause {
	return InsertClause{table: table, cols: cols}
}

// Better name
func InsertAs(alias Aliasable, cols ...string) InsertClause {
	return InsertClause{
		table: alias.Table(),
		alias: alias.Alias(),
		cols:  cols,
	}
}

func (s WithClause) InsertAs(alias Aliasable, cols ...string) InsertClause {
	return InsertClause{
		prefix: s,
		table:  alias.Table(),
		alias:  alias.Alias(),
		cols:   cols,
	}
}

// this function improves reusability of selects
// the intention is to support something like insert into ... select ...
// where the select query is assigned to a variable instead of forcing to
// chain into the select method and getting into too many type shenanigans
func (s InsertClause) SelectQuery(expr Expr) InsertClause {
	s.select_query = expr
	return s
}
