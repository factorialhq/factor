package dbgen

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// generate runs sql in a transaction it rolls back, and generates helpers for schema dbgen_test
func generate(t *testing.T, sql string) (string, error) {
	t.Helper()
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL isn't set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "create schema dbgen_test; set local search_path to dbgen_test;"+sql); err != nil {
		t.Fatal(err)
	}
	src, err := Generate(ctx, tx, Config{Schemas: []string{"dbgen_test"}, Package: "models"})
	return string(src), err
}

func TestGenerateTablesAndViews(t *testing.T) {
	src, err := generate(t, `
		create table widgets (id uuid primary key, name text not null, note text, weight numeric(10, 2));
		create view widget_names as select id, name from widgets;
		comment on column widget_names.id is '@primary_key @not_nullable';
	`)
	if err != nil {
		t.Fatal(err)
	}
	// gofmt aligns struct fields, so compare with spaces collapsed
	flat := strings.Join(strings.Fields(src), " ")
	for _, want := range []string{
		"package models",
		`"github.com/factorialhq/factor/psql"`,
		"type WidgetsTable struct",
		// a nullable column can be left out of an insert or set to null
		"Note omitnull.Val[string]",
		"Weight omitnull.Val[decimal.Decimal]",
		"func WidgetsInsert(session psql.Session, inputs []WidgetInsert) ([]Widget, error)",
		"func WidgetsUpdate(session psql.Session, inputs []WidgetUpdate) ([]Widget, error)",
		// a view gets columns and a row struct, and its comment makes id not null
		"type WidgetNamesTable struct",
		"type WidgetName struct { Id uuid.UUID `db:\"id\"` Name null.Val[string] `db:\"name\"` }",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("missing %q in:\n%s", want, src)
		}
	}
	if strings.Contains(src, "func WidgetNamesInsert") {
		t.Error("a view got an insert helper")
	}
}

func TestGenerateRefusesWhatItCantType(t *testing.T) {
	_, err := generate(t, `create table points (at point);`)
	if err == nil || !strings.Contains(err.Error(), "point") {
		t.Fatalf("expected the point column to be refused, got %v", err)
	}
}
