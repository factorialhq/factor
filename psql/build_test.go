package psql

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestConstraintError(t *testing.T) {
	tests := []struct {
		name        string
		pgErr       *pgconn.PgError
		wantMessage string
	}{
		{
			name: "unique",
			pgErr: &pgconn.PgError{
				Code:           "23505",
				TableName:      "plugins",
				ConstraintName: "plugins_namespace_version_key",
				Detail:         "Key (namespace, version)=(example, 1) already exists.",
			},
			wantMessage: "Namespace and version must be unique.",
		},
		{
			name: "unique whatever the case",
			pgErr: &pgconn.PgError{
				Code:           "23505",
				TableName:      "users",
				ConstraintName: "users_lower_email_key",
				Detail:         "Key (lower(email))=(a@b.com) already exists.",
			},
			wantMessage: "Email must be unique.",
		},
		{
			name: "check",
			pgErr: &pgconn.PgError{
				Code:           "23514",
				TableName:      "plugins",
				ConstraintName: "plugins_namespace_check",
			},
			wantMessage: "Namespace is invalid.",
		},
		{
			name: "not blank check",
			pgErr: &pgconn.PgError{
				Code:           "23514",
				TableName:      "steps",
				ConstraintName: "steps_title_not_blank",
			},
			wantMessage: "Title must not be blank.",
		},
		{
			name: "invalid text representation",
			pgErr: &pgconn.PgError{
				Code:    "22P02",
				Message: `invalid input syntax for type uuid: "papercuts"`,
			},
			wantMessage: `Invalid value: invalid input syntax for type uuid: "papercuts".`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := constraintError(tt.pgErr)
			var constraintErr *ConstraintError
			if !errors.As(err, &constraintErr) {
				t.Fatalf("expected ConstraintError, got %T", err)
			}
			if constraintErr.Error() != tt.wantMessage {
				t.Fatalf("expected %q, got %q", tt.wantMessage, constraintErr.Error())
			}
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr != tt.pgErr {
				t.Fatalf("expected the pg error to stay reachable, got %v", pgErr)
			}
		})
	}
}

type appError struct{ message string }

func (e appError) Error() string { return e.message }

func TestConstraintErrorHookMakesTheAppsError(t *testing.T) {
	SetHooks(Hooks{ConstraintError: func(message string, cause error) error { return appError{message} }})
	t.Cleanup(func() { SetHooks(Hooks{}) })
	err := constraintError(&pgconn.PgError{Code: "23514", TableName: "steps", ConstraintName: "steps_title_not_blank"})
	if want := (appError{"Title must not be blank."}); err != want {
		t.Fatalf("got %v, want %v", err, want)
	}
}

func TestConstraintErrorLeavesOtherErrorsAlone(t *testing.T) {
	want := errors.New("unexpected")
	if got := constraintError(want); got != want {
		t.Fatalf("expected original error, got %v", got)
	}
}

func renderSQL(t *testing.T, expr Expr) string {
	t.Helper()
	r := &RenderCtx{}
	expr.SQL(r)
	return r.B.String()
}

// And/Or keep their meaning wherever they are nested, they never rely on operator precedence.
func TestLogicalGroupsNest(t *testing.T) {
	a, b, c := Raw("a"), Raw("b"), Raw("c")
	for _, tc := range []struct {
		expr Expr
		want string
	}{
		{Or(a, b), "(a or b)"},
		{Or(a), "a"},
		{Not(And(a, b)), "not (a and b)"},
		{And(a, Or(b, c)), "(a and (b or c))"},
		{Not(Or(a, And(b, c))), "not (a or (b and c))"},
		{Raw("a").Or(b), "(a or b)"},
		{Not(Raw("a").And(b)), "not (a and b)"},
		{And(a, Raw("b").EQ(c).Or(a)), "(a and (b = c or a))"},
	} {
		if got := renderSQL(t, tc.expr); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

func TestPercentileCont(t *testing.T) {
	got := renderSQL(t, Cast(PercentileCont(0.95, QI("q", "duration_ms")), "int"))
	if want := "percentile_cont(0.95) within group (order by q.duration_ms)::int"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
