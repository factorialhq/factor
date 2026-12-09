/*
Package migrationgen writes migrations from a declarative schema. The schema is SQL files that build the database as
it should be. A scratch database is built from the migrations, diffed against them with pg-schema-diff (which the
calling module needs as a tool: go get -tool github.com/stripe/pg-schema-diff/cmd/pg-schema-diff), and the difference
written as the next migration. Comments, which pg-schema-diff ignores, are diffed here.

It's for a project's own command, and fails by panicking:

	func main() { migrationgen.Main(migrationgen.Config{...}, os.Args[1:]) }
*/
package migrationgen

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

type Config struct {
	// DatabaseURL connects to an admin database on the server the scratch databases are made on
	DatabaseURL string
	// MigrationsDir is where migrations are, <version>_<name>.sql, and the next one is written
	MigrationsDir string
	// SchemaOrder lists the schema's files, as "- <path>" lines relative to its own directory, in the order they run
	SchemaOrder string
	// Schemas are the database schemas diffed
	Schemas []string
	// SearchPath is the search_path schema files and migrations run under
	SearchPath string
	// DiffDatabase is a scratch database, dropped and rebuilt from the migrations each run. Name it per checkout if
	// several share a server
	DiffDatabase string
	// Migrate runs the migrations into database, creating it
	Migrate func(databaseURL, database string) error
}

const migrationNameRegex = `^[a-z0-9][a-z0-9_]*$`

// Main runs migrationgen with args: <name> writes the next migration, --check fails when one is needed
func Main(c Config, args []string) {
	flags := flag.NewFlagSet("migrationgen", flag.ExitOnError)
	check := flags.Bool("check", false, "fail when migrations and declarative schema differ")
	if err := flags.Parse(args); err != nil {
		panic(err)
	}
	if *check && flags.NArg() != 0 {
		panic("usage: migrationgen --check")
	}
	if !*check && flags.NArg() != 1 {
		panic("usage: migrationgen <migration_name>")
	}
	name := ""
	if !*check {
		name = flags.Arg(0)
	}
	if !*check && !regexp.MustCompile(migrationNameRegex).MatchString(name) {
		panic("migration name must contain only lowercase letters, digits, and underscores")
	}
	if c.DatabaseURL == "" {
		panic("migrationgen needs a DatabaseURL")
	}

	c.rebuildSchemaDiffDatabase()
	plan := c.buildPlan(c.DiffDatabase, c.schemaDirectories())
	if *check {
		if len(bytes.TrimSpace(plan)) != 0 {
			_, _ = os.Stderr.Write(plan)
			panic("migrations and declarative schema are out of sync; generate and commit a migration")
		}
		fmt.Println("migrations and declarative schema are in sync")
		return
	}
	if len(bytes.TrimSpace(plan)) == 0 {
		fmt.Println("schema matches expected; no migration generated")
		return
	}

	output := c.nextMigrationPath(name)
	tmp, err := os.CreateTemp(filepath.Dir(output), ".migration-*.sql")
	if err != nil {
		panic(err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(plan); err != nil {
		panic(err)
	}
	if err := tmp.Close(); err != nil {
		panic(err)
	}
	if err := os.Rename(tmpName, output); err != nil {
		panic(err)
	}
	fmt.Println("generated", output)
}

func (c Config) rebuildSchemaDiffDatabase() {
	dropDatabase(c.DatabaseURL, c.DiffDatabase)
	if err := c.Migrate(c.DatabaseURL, c.DiffDatabase); err != nil {
		panic(err)
	}
}

func adminDatabase(bootstrapDBURL string) string {
	adminConfig, err := pgx.ParseConfig(bootstrapDBURL)
	if err != nil {
		panic(err)
	}
	return adminConfig.Database
}

func adminExec(bootstrapDBURL string, sql string) {
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, bootstrapDBURL)
	if err != nil {
		panic(err)
	}
	defer admin.Close(ctx)
	if _, err := admin.Exec(ctx, sql); err != nil {
		panic(err)
	}
}

func dropDatabase(bootstrapDBURL string, name string) {
	if adminDatabase(bootstrapDBURL) == name {
		panic("DATABASE_URL must connect to an admin database, not " + name)
	}
	adminExec(bootstrapDBURL, fmt.Sprintf("drop database if exists %s with (force)", pgx.Identifier{name}.Sanitize()))
}

// createDatabase drops and recreates name, copying template when it is not empty.
func createDatabase(bootstrapDBURL string, name string, template string) {
	dropDatabase(bootstrapDBURL, name)
	sql := fmt.Sprintf("create database %s", pgx.Identifier{name}.Sanitize())
	if template != "" {
		sql += fmt.Sprintf(" template %s", pgx.Identifier{template}.Sanitize())
	}
	adminExec(bootstrapDBURL, sql)
}

// buildPlan returns the migration from fromDb to the schema files.
//
// pg-schema-diff ignores comments, and dbgen reads column comments for nullability and primary
// keys. Analytics also exposes view comments. Compare both separately: fromDb with
// the plan applied against a database built from the schema files. Postgres parses both sides, so no SQL is parsed here.
func (c Config) buildPlan(fromDb string, directories []string) []byte {
	bootstrapDBURL := c.DatabaseURL
	// Postgres silently truncates longer names, which could make these databases collide.
	if len(fromDb+"_applied") > 63 {
		panic("database name " + fromDb + "_applied exceeds Postgres's 63 byte limit; shorten DiffDatabase")
	}
	targetDb := fromDb + "_target"
	createDatabase(bootstrapDBURL, targetDb, "")
	defer dropDatabase(bootstrapDBURL, targetDb)
	targetDSN := c.schemaDSN(targetDb)
	applySchemaFiles(targetDSN, directories)

	adminDSN := c.schemaDSN(adminDatabase(bootstrapDBURL))
	plan := c.generatePlan(c.schemaDSN(fromDb), adminDSN, directories)

	appliedDb := fromDb + "_applied"
	createDatabase(bootstrapDBURL, appliedDb, fromDb)
	defer dropDatabase(bootstrapDBURL, appliedDb)
	appliedDSN := c.schemaDSN(appliedDb)
	if err := execInTx(appliedDSN, string(plan)); err != nil {
		_, _ = os.Stderr.Write(plan)
		panic(fmt.Sprintf("generated plan above fails inside a transaction, so it would fail as a migration too; split the schema change across migrations: %v", err))
	}

	target := c.schemaComments(targetDSN)
	fixes := commentStatements(c.schemaComments(appliedDSN), target)
	if len(fixes) != 0 {
		if err := execInTx(appliedDSN, strings.Join(fixes, "\n")); err != nil {
			panic(fmt.Sprintf("applying generated comment statements:\n%s\n%v", strings.Join(fixes, "\n"), err))
		}
		if remaining := commentStatements(c.schemaComments(appliedDSN), target); len(remaining) != 0 {
			panic("schema comments still differ after applying the generated comment statements:\n" + strings.Join(remaining, "\n"))
		}
	}
	var out bytes.Buffer
	out.Write(plan)
	for _, fix := range fixes {
		out.WriteString("\n" + fix + "\n")
	}

	// plan validation is disabled in pg-schema-diff, so check the migration converges here
	if remaining := c.generatePlan(appliedDSN, adminDSN, directories); len(bytes.TrimSpace(remaining)) != 0 {
		_, _ = os.Stderr.Write(out.Bytes())
		panic("schema still differs after applying the generated migration above; remaining plan:\n" + string(remaining))
	}
	return out.Bytes()
}

// applySchemaFiles builds a database the way pg-schema-diff builds its --to-dir one: paths in the
// given order (schema_order.yaml's), each .sql file run as one statement batch. A directory path
// runs its files in lexical order, but schema_order.yaml only lists files.
func applySchemaFiles(dsn string, directories []string) {
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		panic(err)
	}
	defer conn.Close(ctx)
	for _, dir := range directories {
		err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
			if err != nil || strings.ToLower(filepath.Ext(info.Name())) != ".sql" {
				return err
			}
			contents, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if _, err := conn.Exec(ctx, string(contents)); err != nil {
				return fmt.Errorf("running %s: %w", path, err)
			}
			// pg-schema-diff runs files on pooled connections, so no file may rely on another's session state
			if _, err := conn.Exec(ctx, "discard all"); err != nil {
				return fmt.Errorf("resetting session after %s: %w", path, err)
			}
			return nil
		})
		if err != nil {
			panic(err)
		}
	}
}

func execInTx(dsn string, sql string) error {
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, sql)
		return err
	})
}

type columnKey struct {
	schema   string
	relation string
	column   string
}

// schemaComments returns column comments and view descriptions in managed schemas.
// An empty column names the view itself.
func (c Config) schemaComments(dsn string) map[columnKey]string {
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		panic(err)
	}
	defer conn.Close(ctx)
	rows, err := conn.Query(ctx, `
		select n.nspname, c.relname, a.attname, d.description
		from pg_description d
		join pg_class c on c.oid = d.objoid
		join pg_namespace n on n.oid = c.relnamespace
		join pg_attribute a on a.attrelid = c.oid and a.attnum = d.objsubid
		where d.classoid = 'pg_class'::regclass
			and n.nspname = any($1)
			and a.attnum > 0
			and not a.attisdropped
        union all
        select n.nspname, c.relname, '', d.description
        from pg_description d
        join pg_class c on c.oid=d.objoid
        join pg_namespace n on n.oid=c.relnamespace
        where d.classoid='pg_class'::regclass and d.objsubid=0
          and c.relkind='v' and n.nspname=any($1)`, c.Schemas)
	if err != nil {
		panic(err)
	}
	comments := map[columnKey]string{}
	for rows.Next() {
		var key columnKey
		var text string
		if err := rows.Scan(&key.schema, &key.relation, &key.column, &text); err != nil {
			panic(err)
		}
		comments[key] = text
	}
	if err := rows.Err(); err != nil {
		panic(err)
	}
	return comments
}

// commentStatements returns the sorted comment on statements that turn actual into expected.
func commentStatements(actual map[columnKey]string, expected map[columnKey]string) []string {
	var statements []string
	for key, want := range expected {
		if got, ok := actual[key]; !ok || got != want {
			statements = append(statements, commentStatement(key, quoteLiteral(want)))
		}
	}
	for key := range actual {
		if _, ok := expected[key]; !ok {
			statements = append(statements, commentStatement(key, "null"))
		}
	}
	sort.Strings(statements)
	return statements
}

func commentStatement(key columnKey, value string) string {
	if key.column == "" {
		return fmt.Sprintf("comment on view %s is %s;", pgx.Identifier{key.schema, key.relation}.Sanitize(), value)
	}
	return fmt.Sprintf("comment on column %s is %s;", pgx.Identifier{key.schema, key.relation, key.column}.Sanitize(), value)
}

// quoteLiteral quotes text the way Postgres's quote_literal does, so the literal reads the same
// whatever standard_conforming_strings is set to.
func quoteLiteral(text string) string {
	quoted := "'" + strings.ReplaceAll(text, "'", "''") + "'"
	if strings.Contains(text, `\`) {
		return "E" + strings.ReplaceAll(quoted, `\`, `\\`)
	}
	return quoted
}

func (c Config) schemaDSN(databaseName string) string {
	parsed, err := url.Parse(c.DatabaseURL)
	if err != nil {
		panic(err)
	}
	parsed.Path = "/" + databaseName
	parsed.RawPath = ""
	query := parsed.Query()
	query.Set("search_path", c.SearchPath)
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

func (c Config) generatePlan(diffDSN string, adminDSN string, directories []string) []byte {
	args := []string{
		"tool", "pg-schema-diff", "plan",
		"--from-dsn", diffDSN,
		"--temp-db-dsn", adminDSN,
		"--disable-plan-validation",
		// migrations run inside a transaction, where concurrent index ops are not allowed
		"--no-concurrent-index-ops",
		// without CONCURRENTLY, index builds get the 3s default timeout; keep the 20m pg-schema-diff gives concurrent builds
		"--statement-timeout-modifier", `pattern="^CREATE (UNIQUE )?INDEX " timeout=20m`,
		"--output-format", "sql"}
	for _, schema := range c.Schemas {
		args = append(args, "--include-schema", schema)
	}
	for _, dir := range directories {
		args = append(args, "--to-dir", dir)
	}
	cmd := exec.Command("go", args...)
	cmd.Stderr = os.Stderr
	output, err := cmd.Output()
	if err != nil {
		panic(err)
	}
	return output
}

func (c Config) schemaDirectories() []string {
	contents, err := os.ReadFile(c.SchemaOrder)
	if err != nil {
		panic(err)
	}
	var directories []string
	for line := range strings.SplitSeq(string(contents), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "- ") {
			directories = append(directories, filepath.Join(filepath.Dir(c.SchemaOrder), strings.TrimSpace(strings.TrimPrefix(line, "- "))))
		}
	}
	if len(directories) == 0 {
		panic("schema order contains no directories")
	}
	return directories
}

func (c Config) nextMigrationPath(name string) string {
	entries, err := os.ReadDir(c.MigrationsDir)
	if err != nil {
		panic(err)
	}
	versions := make([]int, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".sql" {
			continue
		}
		prefix, _, found := strings.Cut(entry.Name(), "_")
		if !found {
			continue
		}
		version, err := strconv.Atoi(prefix)
		if err == nil {
			versions = append(versions, version)
		}
	}
	sort.Ints(versions)
	next := 1
	if len(versions) > 0 {
		next = versions[len(versions)-1] + 1
	}
	return filepath.Join(c.MigrationsDir, fmt.Sprintf("%03d_%s.sql", next, name))
}
