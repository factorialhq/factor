/*
Package query turns a filter query a person or a script sends (a root node, filters through relationships, search,
sort and a cursor page) into one psql statement, against a schema of query nodes an app declares once.

Node, relationship, field type and operator names are the app's own types (enums, say), so queries keep them as they
are on the wire. Field types and operators say what they mean to SQL through QueryKind and QueryOp.
*/
package query

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/factorialhq/factor/pagination"
	"github.com/factorialhq/factor/psql"

	"github.com/google/uuid"
)

// Op is what an operator means to SQL
type Op string

const (
	EQ        Op = "EQ"
	NEQ       Op = "NEQ"
	IN        Op = "IN"
	NOTIN     Op = "NOTIN"
	LIKE      Op = "LIKE"
	ILIKE     Op = "ILIKE"
	NOTLIKE   Op = "NOTLIKE"
	NOTILIKE  Op = "NOTILIKE"
	GT        Op = "GT"
	GTE       Op = "GTE"
	LT        Op = "LT"
	LTE       Op = "LTE"
	ISNULL    Op = "ISNULL"
	ISNOTNULL Op = "ISNOTNULL"
)

// Kind is what a field's column holds, which says what values a filter on it may compare
type Kind string

// kinds is every Kind
var kinds = []Kind{BOOL, NUMBER, TEXT, DATE, ENUM, UUID}

const (
	BOOL   Kind = "BOOL"
	NUMBER Kind = "NUMBER"
	TEXT   Kind = "TEXT"
	DATE   Kind = "DATE"
	ENUM   Kind = "ENUM"
	UUID   Kind = "UUID"
)

// Name is a node or relationship name
type Name interface {
	comparable
	fmt.Stringer
}

// Operator is the app's operator type
type Operator interface {
	Name
	QueryOp() Op
}

// FieldType is the app's field type, saying what it is to SQL
type FieldType interface {
	Name
	QueryKind() Kind
}

// What one query may ask for. Every relationship is a join and to-many joins multiply each other's rows, so
// without these a single query could hold a pool connection until the database gives up on it.
const (
	MaxFilters           = 16
	MaxRelationshipDepth = 4
	MaxInValues          = 1000
)

type Filter[R Name, O Operator] struct {
	Id               string          `json:"id"` // This is just useful for the frontend as a stable identifier
	RelationshipPath []R             `json:"r"`
	FieldName        string          `json:"f"`
	Op               O               `json:"o"`
	Value            json.RawMessage `json:"v"`
	// Not excludes root rows where any related row matches, e.g. tasks without a given tag.
	Not bool `json:"not,omitempty"`
}

type Query[N Name, R Name, O Operator] struct {
	RootNodeName N                  `json:"root"`
	Filters      []Filter[R, O]     `json:"filters"`
	Search       string             `json:"search"`
	MatchesAny   bool               `json:"matchesAny"` // default is matches all (bool defaults to false)
	SortBy       string             `json:"sortBy"`
	Pagination   pagination.Request `json:"pagination"`
}

type Result[T any] = pagination.Result[T]

// Scope adds conditions on the root row, the ones every query of a list has (tenant, not archived)
type Scope func(root_alias string) []psql.Expr

// Item is a row a list returns: cursors hold its id
type Item interface {
	GetIdFromItem() uuid.UUID
}

// Hooks let an app make the errors a query is rejected with its own. Set them once, at startup
type Hooks struct {
	// Invalid is the error for a query a person got wrong; message is a sentence they can read. Default: *InvalidError
	Invalid func(message string) error
	// Log sees an error before it is answered with a message of the package's own (a cursor that didn't decode, say).
	// Default: log.Println
	Log func(err error)
}

var hooks Hooks

func SetHooks(h Hooks) {
	hooks = h
}

// InvalidError is what a query is rejected with without a Hooks.Invalid
type InvalidError struct {
	Message string
}

func (e *InvalidError) Error() string { return e.Message }

func invalid(message string) error {
	if hooks.Invalid != nil {
		return hooks.Invalid(message)
	}
	return &InvalidError{Message: message}
}

func logErr(err error) {
	if hooks.Log != nil {
		hooks.Log(err)
		return
	}
	log.Println(err)
}

// panics with invalid(message), for input that reached compilation without being validated
func assertValid(cond bool, message string) {
	if !cond {
		panic(invalid(message))
	}
}

func assertNoErr(err error, message string) {
	if err != nil {
		logErr(err)
		panic(invalid(message))
	}
}

// panics for what can't happen once the schema and query are valid
func assertInternal(cond bool, message string) {
	if !cond {
		panic(errors.New(message))
	}
}

// StringValue is the filter's value, its values joined for IN and NOTIN. It panics with Hooks.Invalid's error when
// the value isn't a string
func (f Filter[R, O]) StringValue() string {
	var val string
	switch f.Op.QueryOp() {
	case ISNULL, ISNOTNULL:
		return ""
	case IN, NOTIN:
		return strings.Join(f.StringListValue(), ", ")
	default:
		err := json.Unmarshal(f.Value, &val)
		assertNoErr(err, "Filter value is invalid. Must be a string value.")
		return val
	}
}

// StringListValue is an IN or NOTIN filter's values. It panics with Hooks.Invalid's error when they aren't strings
func (f Filter[R, O]) StringListValue() []string {
	var vals []string
	err := json.Unmarshal(f.Value, &vals)
	assertNoErr(err, "Filter list value is invalid. Must be a list of strings.")
	return vals
}

func (f Filter[R, O]) valsToPsqlArgs() []psql.Expr {
	var vals []string
	switch f.Op.QueryOp() {
	case IN, NOTIN:
		vals = f.StringListValue()
	default:
		vals = []string{f.StringValue()}
	}
	args := make([]psql.Expr, 0, len(vals))
	for _, val := range vals {
		args = append(args, psql.Arg(val))
	}
	return args
}

// WhereCond compares col with the filter's op and value(s)
func (filter Filter[R, O]) WhereCond(col psql.RawClause) psql.Expr {
	switch filter.Op.QueryOp() {
	case ISNULL:
		return col.IsNull()
	case ISNOTNULL:
		return col.IsNotNull()
	}

	args := filter.valsToPsqlArgs()
	assertInternal(len(args) > 0, "expected at least 1 value in filter")
	arg := args[0]
	var where_cond psql.Expr
	switch filter.Op.QueryOp() {
	case IN:
		where_cond = col.In(args...)
	case NOTIN:
		where_cond = col.NotIn(args...)
	case EQ:
		where_cond = col.EQ(arg)
	case NEQ:
		where_cond = col.NEQ(arg)
	case LIKE:
		where_cond = col.Like(arg)
	case ILIKE:
		where_cond = col.ILike(arg)
	case NOTLIKE:
		where_cond = col.NotLike(arg)
	case NOTILIKE:
		where_cond = col.NotILike(arg)
	case GT:
		where_cond = col.GT(arg)
	case GTE:
		where_cond = col.GTE(arg)
	case LT:
		where_cond = col.LT(arg)
	case LTE:
		where_cond = col.LTE(arg)
	default:
		assertValid(false, fmt.Sprintf("Invalid op type '%s'", filter.Op.String()))
	}
	return where_cond
}
