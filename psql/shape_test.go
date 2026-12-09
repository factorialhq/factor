package psql

import "testing"

func TestShapeFoldsListsWhateverTheirLength(t *testing.T) {
	in := func(ids ...any) Expr {
		items := make([]Expr, 0, len(ids))
		for _, id := range ids {
			items = append(items, Arg(id))
		}
		return And(Raw("p.id").In(items...), Raw("p.org").EQ(Arg("o")))
	}
	want := "(p.id in ($1, ...) and p.org = $2)"
	for _, q := range []Expr{in(1), in(1, 2), in(1, 2, 3, 4)} {
		if got := Shape(q); got != want {
			t.Fatalf("Shape = %q, want %q", got, want)
		}
	}
	if got := Build(in(1, 2)).Sql; got != "(p.id in ($1, $2) and p.org = $3)" {
		t.Fatalf("Build changed: %q", got)
	}
}

func TestShapeFoldsRowsOnlyWhenAlike(t *testing.T) {
	row := func(a, b any) Expr { return Tuple(Arg(a), Arg(b), Raw("default")) }
	two := Values(row(1, 2), row(3, 4))
	three := Values(row(1, 2), row(3, 4), row(5, 6))
	if Shape(two) != " values ($1, $2, default), ..." || Shape(two) != Shape(three) {
		t.Fatalf("expected alike rows to fold: %q, %q", Shape(two), Shape(three))
	}
	mixed := Values(row(1, 2), Tuple(Arg(3), Arg(4), Arg(5)))
	if got := Shape(mixed); got != " values ($1, $2, default), ($3, $4, $5)" {
		t.Fatalf("expected rows of different shapes to stay: %q", got)
	}
}

func TestShapeFoldsNestedListsAndTupleIn(t *testing.T) {
	q := Tuple(Raw("a"), Raw("b")).In(Tuple(Arg(1), Arg(2)), Tuple(Arg(3), Arg(4)))
	if got := Shape(q); got != "(a, b) in (($1, $2), ...)" {
		t.Fatalf("Shape = %q", got)
	}
	nested := Values(Tuple(Arg(1), Raw("x").In(Arg(2), Arg(3))), Tuple(Arg(4), Raw("x").In(Arg(5))))
	if got := Shape(nested); got != " values ($1, x in ($2, ...)), ..." {
		t.Fatalf("Shape = %q", got)
	}
}

func TestShapeMasksLiterals(t *testing.T) {
	q := Raw("status").EQ(Quote("WO_TODO"))
	if got := Shape(q); got != "status = '?'" {
		t.Fatalf("Shape = %q", got)
	}
	if got := Build(q).Sql; got != "status = 'WO_TODO'" {
		t.Fatalf("Build changed: %q", got)
	}
}
