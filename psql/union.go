package psql

type UnionClause struct {
	union_name string
	left       Expr
}

func (s UnionClause) SQL(r *RenderCtx) {
	s.left.SQL(r)
	r.B.WriteString(s.union_name)
}

func (s SelectClause) Union() UnionClause  { return UnionClause{left: s, union_name: " union "} }
func (s WrapClause) Union() UnionClause    { return UnionClause{left: s, union_name: " union "} }
func (s JoinClause) Union() UnionClause    { return UnionClause{left: s, union_name: " union "} }
func (s LimitClause) Union() UnionClause   { return UnionClause{left: s, union_name: " union "} }
func (s GroupByClause) Union() UnionClause { return UnionClause{left: s, union_name: " union "} }
func (s FromClause) Union() UnionClause    { return UnionClause{left: s, union_name: " union "} }
func (s WhereClause) Union() UnionClause   { return UnionClause{left: s, union_name: " union "} }
func (s OrderByClause) Union() UnionClause { return UnionClause{left: s, union_name: " union "} }

func (s SelectClause) UnionAll() UnionClause  { return UnionClause{left: s, union_name: " union all  "} }
func (s WrapClause) UnionAll() UnionClause    { return UnionClause{left: s, union_name: " union all "} }
func (s JoinClause) UnionAll() UnionClause    { return UnionClause{left: s, union_name: " union all "} }
func (s LimitClause) UnionAll() UnionClause   { return UnionClause{left: s, union_name: " union all "} }
func (s GroupByClause) UnionAll() UnionClause { return UnionClause{left: s, union_name: " union all "} }
func (s FromClause) UnionAll() UnionClause    { return UnionClause{left: s, union_name: " union all "} }
func (s WhereClause) UnionAll() UnionClause   { return UnionClause{left: s, union_name: " union all "} }
func (s OrderByClause) UnionAll() UnionClause { return UnionClause{left: s, union_name: " union all "} }
