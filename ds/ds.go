/*
Package ds builds Datastar expressions from Go with the types kept: an Expr[T] is JavaScript that evaluates to a T,
and a Signal[T] is a signal path holding one.

	name := ds.Signal[string]{Path: "_form.name"}
	ds.Obj[Payload](ds.F("name", name.Expr()), ds.F("count", ds.Lit(3))).JS() // {name:$_form.name,count:3}

Lit embeds Go values as JSON escaped for Datastar (see JSONExpr), so user text can't become an action call.
Signal structs are usually generated from Go structs, so a signal's path and type come from one definition.
*/
package ds

import (
	"encoding/json"
	"strings"

	"github.com/aarondl/opt/omit"
)

// Types for building JS Objects out of Go
type Expr[T any] struct {
	js string
}

func (e Expr[T]) MarshalJSON() ([]byte, error) {
	return json.Marshal(e.js)
}

func (e Expr[T]) JS() string {
	if e.js == "" {
		return "\"\""
	}
	return e.js
}

func (e Expr[T]) IsZero() bool {
	return e.js == ""
}

type Field struct {
	Key       string
	Val       jsExpr
	OmitEmpty bool
}

type jsExpr interface {
	JS() string
}

type exprZeroer interface {
	IsZero() bool
}

func Obj[T any](fields ...Field) Expr[T] {
	parts := make([]string, 0, len(fields))

	for _, f := range fields {
		if f.OmitEmpty {
			if e, ok := f.Val.(exprZeroer); ok && e.IsZero() {
				continue
			}
		}
		parts = append(parts, f.Key+":"+f.Val.JS())
	}

	return Raw[T]("{" + strings.Join(parts, ",") + "}")
}

func ExtendObj[R any, T any](base Expr[T], fields ...Field) Expr[R] {
	parts := []string{"..." + base.JS()}

	for _, f := range fields {
		if f.OmitEmpty {
			if e, ok := f.Val.(exprZeroer); ok && e.IsZero() {
				continue
			}
		}
		parts = append(parts, f.Key+":"+f.Val.JS())
	}

	return Raw[R]("{" + strings.Join(parts, ",") + "}")
}

func F[T any](key string, val Expr[T]) Field {
	return Field{Key: key, Val: val}
}

func OptionalF[T any](key string, val Expr[T]) Field {
	return Field{Key: key, Val: val, OmitEmpty: true}
}

func Arr[T any](items ...Expr[T]) Expr[[]T] {
	parts := make([]string, 0, len(items))

	for _, item := range items {
		parts = append(parts, item.JS())
	}

	return Raw[[]T]("[" + strings.Join(parts, ",") + "]")
}

// ArrMap is the array of f applied to each of items
func ArrMap[A any, T any](items []A, f func(A) Expr[T]) Expr[[]T] {
	exprs := make([]Expr[T], len(items))
	for i, item := range items {
		exprs[i] = f(item)
	}
	return Arr(exprs...)
}

func Raw[T any](v string) Expr[T] {
	return Expr[T]{js: v}
}

func Lit[T any](v T) Expr[T] {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return Expr[T]{js: JSONExpr(b)}
}

// JSONExpr makes JSON safe to embed in a Datastar expression. Datastar rewrites every `@name(` into an action call,
// even inside string literals, so a user's text containing `@patch(` would break the expression and the whole page.
// Its statement splitter also misreads a string ending in an escaped backslash. In JSON both characters only occur
// inside strings, where the \u escapes decode to the same text.
func JSONExpr(b []byte) string {
	return jsonExprReplacer.Replace(string(b))
}

var jsonExprReplacer = strings.NewReplacer("@", `\u0040`, `\\`, `\u005c`)

func OmitFrom[T any](v Expr[T]) Expr[omit.Val[T]] {
	return Raw[omit.Val[T]](v.JS())
}

// Types for building type safe datastar signals out of Go
type Signal[T any] struct {
	Path string
	t    T // needed for reflection to grab the generic type T, reflection is only at codegen time
}

func (s Signal[T]) Expr() Expr[T] {
	return Raw[T]("$" + s.Path)
}

func (s Signal[T]) Name() Expr[T] {
	return Raw[T](s.Path)
}
func (s Signal[T]) JS() string {
	return "$" + s.Path
}

func (s Signal[T]) JSName() string {
	return s.Path
}

// soon go will allow generic method receivers and we could convert to any type
// this is useful
func (s Signal[T]) ToStringSignal() Signal[string] {
	return Signal[string]{
		Path: s.Path,
	}
}

type InitField struct {
	Key string
	Val jsExpr
}

func Init[T any](s Signal[T], val Expr[T]) InitField {
	return InitField{
		Key: s.Name().JS(),
		Val: val,
	}
}

func Signals[T any](fields ...InitField) Expr[T] {
	objFields := make([]Field, 0, len(fields))

	for _, f := range fields {
		objFields = append(objFields, Field{
			Key: f.Key,
			Val: f.Val,
		})
	}

	return Obj[T](objFields...)
}
