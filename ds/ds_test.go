package ds

import (
	"encoding/json"
	"strings"
	"testing"
)

type payload struct{}

func TestObjAndSignals(t *testing.T) {
	name := Signal[string]{Path: "_form.name"}
	got := Obj[payload](F("name", name.Expr()), F("count", Lit(3)), OptionalF("skip", Expr[int]{})).JS()
	if want := `{name:$_form.name,count:3}`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	if got := Signals[payload](Init(name, Lit("x"))).JS(); got != `{_form.name:"x"}` {
		t.Fatalf("Signals: %s", got)
	}
}

// Datastar rewrites `@name(` into an action call even inside a string literal, and misreads a string ending in an
// escaped backslash. Both come out as \u escapes, which decode to the same text.
func TestLitCantBecomeAnAction(t *testing.T) {
	for _, input := range []string{`@patch('/x') \`, `ends in a backslash \`, `a\\b "q" \n @`} {
		got := Lit(input).JS()
		if strings.Contains(got, "@") || strings.Contains(got, `\\`) {
			t.Fatalf("%s still has an @ or an escaped backslash", got)
		}
		var decoded string
		if err := json.Unmarshal([]byte(got), &decoded); err != nil || decoded != input {
			t.Fatalf("%s decodes to %q (%v), want %q", got, decoded, err, input)
		}
	}
}

func TestZeroExprIsAnEmptyString(t *testing.T) {
	if got := (Expr[string]{}).JS(); got != `""` {
		t.Fatalf("got %s", got)
	}
}
