package migrationgen

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestCommentStatements(t *testing.T) {
	statements := commentStatements(
		map[columnKey]string{{"app", "a_view", "id"}: "@not_nullable", {"app", "a_view", "extra"}: "@not_nullable", {"app", "t", "x"}: "same", {"other", "t", "x"}: "a"},
		map[columnKey]string{{"app", "a_view", "id"}: "@primary_key", {"app", "a_view", "name"}: "it's", {"app", "t", "x"}: "same", {"other", "t", "x"}: "b"},
	)
	want := []string{
		`comment on column "app"."a_view"."extra" is null;`,
		`comment on column "app"."a_view"."id" is '@primary_key';`,
		`comment on column "app"."a_view"."name" is 'it''s';`,
		`comment on column "other"."t"."x" is 'b';`,
	}
	if strings.Join(statements, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got:\n%s\nwant:\n%s", strings.Join(statements, "\n"), strings.Join(want, "\n"))
	}
}

func TestQuoteLiteralReadsBackUnderEitherStringSetting(t *testing.T) {
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, databaseURL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	for _, setting := range []string{"on", "off"} {
		if _, err := conn.Exec(ctx, "set standard_conforming_strings = "+setting); err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{"", "plain", "it's", `back\slash`, `\'`, "@not_nullable\nline two", `''\\`} {
			var got string
			if err := conn.QueryRow(ctx, "select "+quoteLiteral(text), pgx.QueryExecModeExec).Scan(&got); err != nil {
				t.Fatalf("standard_conforming_strings=%s, %q: %v", setting, text, err)
			}
			if got != text {
				t.Fatalf("standard_conforming_strings=%s: got %q, want %q", setting, got, text)
			}
		}
	}
}

const oldSchema = `create schema if not exists app;

create table widgets (id int primary key, name text, legacy text);

create index widgets_name_idx on widgets (name);

create view widgets_view as select id, name, legacy from widgets;

comment on column widgets_view.id is '@primary_key @not_nullable';

create view plain_view as select id, legacy from widgets;
`

// Dropping widgets.legacy makes pg-schema-diff recreate both views, which wipes their comments.
// The new comments are written in forms that naive SQL parsing would get wrong, since Postgres
// must be the one reading them.
const newSchema = `create schema if not exists app;

create table widgets (id int primary key, name text);

create index widgets_id_name_idx on widgets (id, name);

comment on column widgets.name is 'table comment';

create view widgets_view as select id, name from widgets;

/* comment on column widgets_view.id is 'not real'; */
COMMENT ON COLUMN app.widgets_view.id IS '@primary_key @not_nullable' ;
comment on column "widgets_view"."name"
    is E'it''s \\ @not_nullable\nline two';

create view plain_view as select id from widgets;
`

func TestBuildPlanKeepsColumnComments(t *testing.T) {
	bootstrapDBURL := databaseURL(t)
	c := Config{DatabaseURL: bootstrapDBURL, Schemas: []string{"app"}, SearchPath: "app"}
	suffix := make([]byte, 4)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatal(err)
	}
	fromDb := "migrationgen_test_" + hex.EncodeToString(suffix)
	t.Cleanup(func() { dropDatabase(bootstrapDBURL, fromDb) })
	createDatabase(bootstrapDBURL, fromDb, "")
	applySchemaFiles(c.schemaDSN(fromDb), []string{writeSchema(t, oldSchema)})
	newDirs := []string{writeSchema(t, newSchema)}

	plan := string(c.buildPlan(fromDb, newDirs))
	if !strings.Contains(plan, `CREATE VIEW "app"."widgets_view"`) || !strings.Contains(plan, `CREATE VIEW "app"."plain_view"`) {
		t.Fatalf("expected both views to be recreated:\n%s", plan)
	}
	for _, want := range []string{
		`comment on column "app"."widgets"."name" is 'table comment';`,
		`comment on column "app"."widgets_view"."id" is '@primary_key @not_nullable';`,
		`comment on column "app"."widgets_view"."name" is E'it''s \\ @not_nullable` + "\n" + `line two';`,
	} {
		if !strings.Contains(plan, want) {
			t.Fatalf("plan missing %q:\n%s", want, plan)
		}
	}
	if strings.Contains(plan, "not real") {
		t.Fatalf("plan picked up a commented out statement:\n%s", plan)
	}
	// Migrations run in a transaction, so index ops must not be concurrent.
	if !strings.Contains(plan, `DROP INDEX "app"."widgets_name_idx"`) || !strings.Contains(plan, `CREATE INDEX widgets_id_name_idx`) {
		t.Fatalf("expected the index to be dropped and the new one created:\n%s", plan)
	}
	// Without CONCURRENTLY, index builds would otherwise get pg-schema-diff's 3s default timeout.
	if !strings.Contains(plan, "SET SESSION statement_timeout = 1200000;\nSET SESSION lock_timeout = 3000;\nCREATE INDEX widgets_id_name_idx") {
		t.Fatalf("expected the index build to get a 20m statement timeout:\n%s", plan)
	}
	if strings.Contains(strings.ToUpper(plan), "CONCURRENTLY") {
		t.Fatalf("plan uses a concurrent index op, which cannot run in a transaction:\n%s", plan)
	}

	if err := execInTx(c.schemaDSN(fromDb), plan); err != nil {
		t.Fatal(err)
	}
	if again := c.buildPlan(fromDb, newDirs); len(strings.TrimSpace(string(again))) != 0 {
		t.Fatalf("expected no plan after applying the migration, got:\n%s", again)
	}

	// A migration that loses a comment must be caught.
	if err := execInTx(c.schemaDSN(fromDb), `comment on column app.widgets_view.id is null`); err != nil {
		t.Fatal(err)
	}
	want := `comment on column "app"."widgets_view"."id" is '@primary_key @not_nullable';`
	if again := strings.TrimSpace(string(c.buildPlan(fromDb, newDirs))); again != want {
		t.Fatalf("got plan:\n%s\nwant:\n%s", again, want)
	}
}

func databaseURL(t *testing.T) string {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL isn't set")
	}
	return url
}

func writeSchema(t *testing.T, sql string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "schema.sql"), []byte(sql), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}
