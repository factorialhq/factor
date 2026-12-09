package psql

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type Built struct {
	Sql  string
	Args []any
}

func Build(e Expr) Built {
	r := &RenderCtx{}
	e.SQL(r)
	return Built{
		Sql:  r.B.String(),
		Args: r.Args,
	}
}

// Querier sends SQL: a pgx.Tx, *pgx.Conn or *pgxpool.Pool
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Session is what a query runs in: its context, and the connection or transaction it's sent on
type Session interface {
	Context() context.Context
	Querier() Querier
}

// Hooks let an app see each query and make constraint violations its own errors. Set them once, at startup, before
// any query runs
type Hooks struct {
	// Context is the context a query runs under. shape renders the statement with its values left out (Shape), for
	// a slow log, say: call it only when it's needed
	Context func(ctx context.Context, shape func() string) context.Context
	// ConstraintError is the error for a constraint violation or a malformed value. message is a sentence a user
	// can read; cause is the *pgconn.PgError, which the error should keep reachable through errors.As
	ConstraintError func(message string, cause error) error
}

var hooks Hooks

func SetHooks(h Hooks) {
	hooks = h
}

// ConstraintError is what a constraint violation comes back as without a Hooks.ConstraintError
type ConstraintError struct {
	Message string
	Err     error
}

func (e *ConstraintError) Error() string { return e.Message }
func (e *ConstraintError) Unwrap() error { return e.Err }

func newConstraintError(message string, cause error) error {
	if hooks.ConstraintError != nil {
		return hooks.ConstraintError(message, cause)
	}
	return &ConstraintError{Message: message, Err: cause}
}

func queryCtx(session Session, q Expr) context.Context {
	if hooks.Context == nil {
		return session.Context()
	}
	return hooks.Context(session.Context(), func() string { return Shape(q) })
}

/*
 * The idea here is you write a struct like type User struct {Id `db:"id"`}
 * Then codegen makes you a type UserScanner struct {Id Expr}
 * with a SQL method to generate the top level columns expression.
 *
 * Then with this function you use your OG struct
 * Scan[User](...) and returns a slice of Users, and the columns
 * are guaranteed to match as long as you use the codegenned UserScanner struct
 * in your query at the top level. This avoid runtime panics because of mismatched
 * struct fields compared to the query.
 */
func Scan[T any](session Session, q Expr) ([]T, error) {
	b := Build(q)
	rows, err := session.Querier().Query(queryCtx(session, q), b.Sql, b.Args...)
	if err != nil {
		return nil, constraintError(err)
	}

	results, err := pgx.CollectRows(rows, pgx.RowToStructByName[T])
	if err != nil {
		return nil, constraintError(err)
	}
	return results, nil
}

// similar to Query, but when you dont need any results back
func Exec(session Session, q Expr) (int64, error) {
	b := Build(q)
	tag, err := session.Querier().Exec(queryCtx(session, q), b.Sql, b.Args...)
	if err != nil {
		return 0, constraintError(err)
	}
	return tag.RowsAffected(), nil
}

// similar to query but returns error if there is not exactly one result
var ErrNotOne = errors.New("unexpected number of rows returned")

func One[T any](session Session, q Expr) (T, error) {
	var zero T
	res, err := Scan[T](session, q)
	if err != nil {
		return zero, err
	}

	if len(res) != 1 {
		return zero, ErrNotOne
	}

	return res[0], nil
}

func Scalar[T any](session Session, q Expr) (T, error) {
	var zero T
	var result T
	b := Build(q)
	err := session.Querier().QueryRow(queryCtx(session, q), b.Sql, b.Args...).Scan(&result)
	if err != nil {
		return zero, constraintError(err)
	}
	return result, nil
}

func constraintError(err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return err
	}

	// the pg error stays the cause, so callers can still tell which constraint failed
	switch pgErr.Code {
	case "23505":
		return newConstraintError(fmt.Sprintf("%s must be unique.", uniqueFields(pgErr)), err)
	case "23514":
		// a check a function raises (mbom_check_cycles, say) puts the sentence for the user in its hint
		if pgErr.Hint != "" {
			return newConstraintError(pgErr.Hint, err)
		}
		// <table>_<field>_not_blank, e.g. steps_title_not_blank
		if strings.HasSuffix(pgErr.ConstraintName, "_not_blank") {
			field := strings.TrimSuffix(strings.TrimPrefix(pgErr.ConstraintName, pgErr.TableName+"_"), "_not_blank")
			return newConstraintError(fmt.Sprintf("%s must not be blank.", sentence(strings.ReplaceAll(field, "_", " "))), err)
		}
		return newConstraintError(fmt.Sprintf("%s is invalid.", constraintSubject(pgErr)), err)
	case "22P02", "22003", "22007", "22008": // malformed or out of range input values, e.g. a non-uuid filter value
		return newConstraintError(fmt.Sprintf("Invalid value: %s.", pgErr.Message), err)
	default:
		return err
	}
}

func uniqueFields(pgErr *pgconn.PgError) string {
	const prefix = "Key ("
	if strings.HasPrefix(pgErr.Detail, prefix) {
		if end := strings.Index(pgErr.Detail, ")="); end > len(prefix) {
			fields := strings.Split(pgErr.Detail[len(prefix):end], ", ")
			for i := range fields {
				// a case-insensitive index reports lower(email)
				field := strings.TrimSuffix(strings.TrimPrefix(fields[i], "lower("), ")")
				fields[i] = strings.ReplaceAll(field, "_", " ")
			}
			return sentence(strings.Join(fields, " and "))
		}
	}
	return constraintSubject(pgErr)
}

func constraintSubject(pgErr *pgconn.PgError) string {
	name := strings.TrimPrefix(pgErr.ConstraintName, pgErr.TableName+"_")
	name = strings.TrimSuffix(strings.TrimSuffix(name, "_key"), "_check")
	name = strings.ReplaceAll(name, "_", " ")
	if name == "" {
		return "Value"
	}
	return sentence(name)
}

func sentence(value string) string {
	return strings.ToUpper(value[:1]) + value[1:]
}
