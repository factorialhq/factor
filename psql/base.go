package psql

import (
	"fmt"
	"strings"
)

type RenderCtx struct {
	Args []any
	B    strings.Builder
	// Shape renders the statement's shape instead of what is sent: variable-length lists
	// fold and literals are masked. See Shape.
	Shape bool
}

type Expr interface {
	SQL(r *RenderCtx)
}

type Scannable interface {
	Expr
	ScannableMarker()
}

type Tableable interface {
	Table() string
	Cols() []string
	Exprs() []Expr
}

type AliasableTable[T Aliasable] interface {
	Tableable
	Alias(alias string) T
}

// our codegen generates helpers with this shape
type Aliasable interface {
	Tableable
	Alias() string
	PKs() []Expr
	New(alias string) Aliasable

	Select() FromClause
	SelectExists() FromClause
	SelectDistinct() FromClause
	SelectDistinctOn(distinct_on []Expr) FromClause
}

func WithAlias(a Aliasable, alias string) Aliasable {
	return a.New(alias)
}

type Column interface {
	Name() string
}

type Col struct {
	name string
}

func NewCol(name string) Col {
	return Col{name: name}
}

func (s Col) Name() string {
	return s.name
}

type ArgStruct struct {
	val any
}

func (s ArgStruct) SQL(r *RenderCtx) {
	r.Args = append(r.Args, s.val)
	fmt.Fprintf(&r.B, "$%d", len(r.Args))
}

func Arg(arg any) Expr {
	return ArgStruct{
		val: arg,
	}
}

// Shape renders the statement the way the slow log groups it: a list whose items all render
// alike (an in list, the rows of an insert) folds to its first item and ", ...", so the text
// doesn't change with the number of items, and Quote literals are masked so no values are
// kept. Placeholders are numbered in the order they appear in the shape.
func Shape(e Expr) string {
	r := &RenderCtx{Shape: true}
	e.SQL(r)
	return r.B.String()
}

// ListClause is a list whose length comes from the input: an in list, or the rows of an insert.
// It renders like GroupSep with ", ", and folds when rendering a Shape.
type ListClause struct {
	Exprs []Expr
}

func (s ListClause) SQL(r *RenderCtx) {
	if r.Shape && len(s.Exprs) > 0 && alike(s.Exprs) {
		s.Exprs[0].SQL(r)
		r.B.WriteString(", ...")
		return
	}
	GroupSep{Sep: ", ", Exprs: s.Exprs}.SQL(r)
}

// alike reports whether every item has the same shape. Each is rendered on its own, so
// their placeholders compare by position, not by number.
func alike(exprs []Expr) bool {
	if len(exprs) == 1 {
		return true
	}
	first := Shape(exprs[0])
	for _, e := range exprs[1:] {
		if Shape(e) != first {
			return false
		}
	}
	return true
}

type GroupSep struct {
	Sep   string
	Exprs []Expr
}

func (s GroupSep) SQL(r *RenderCtx) {
	for i, e := range s.Exprs {
		e.SQL(r)
		if i < len(s.Exprs)-1 {
			r.B.WriteString(s.Sep)
		}
	}
}

// LogicalGroup joins conditions with and/or. With more than one condition it renders in
// parentheses, so nesting it in a Where (an and), in Not, or in the other operator keeps its
// meaning: Not(And(a, b)) is "not (a and b)", never "not a and b".
type LogicalGroup struct {
	Sep   string
	Exprs []Expr
}

func (s LogicalGroup) SQL(r *RenderCtx) {
	group := GroupSep{Sep: s.Sep, Exprs: s.Exprs}
	if len(s.Exprs) > 1 {
		Wrap(group).SQL(r)
		return
	}
	group.SQL(r)
}

func And(exprs ...Expr) Expr {
	return LogicalGroup{Sep: " and ", Exprs: exprs}
}

func Or(exprs ...Expr) Expr {
	return LogicalGroup{Sep: " or ", Exprs: exprs}
}

type WrapClause struct {
	inner       Expr
	alias       string
	col_aliases []string
}

func (s WrapClause) SQL(r *RenderCtx) {
	r.B.WriteString("(")
	s.inner.SQL(r)
	r.B.WriteString(")")
	if s.alias != "" {
		r.B.WriteString(" ")
		r.B.WriteString(s.alias)
	}

	if s.col_aliases != nil {
		cols := make([]Expr, 0, len(s.col_aliases))
		for _, c := range s.col_aliases {
			cols = append(cols, Raw(c))
		}
		Wrap(GroupSep{Sep: ", ", Exprs: cols}).SQL(r)
	}
}

func Wrap(expr Expr) WrapClause {
	return WrapClause{inner: expr}
}

func (s WrapClause) As(alias string) WrapClause {
	s.alias = alias
	return s
}

func (s WrapClause) AsTable(alias string, cols ...string) WrapClause {
	s.alias = alias
	s.col_aliases = cols
	return s
}

func (s WrapClause) EQ(expr Expr) BinaryOpClause {
	return BinaryOpClause{left: s, op: " = ", right: expr}
}

func (s WrapClause) GTE(expr Expr) BinaryOpClause {
	return BinaryOpClause{left: s, op: " >= ", right: expr}
}
