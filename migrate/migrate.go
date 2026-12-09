/*
Package migrate runs numbered SQL migrations against Postgres.

Migrations are files named <version>_<name>.sql. Each runs once, in version order, in its own transaction, and is
recorded in a db_migrations table. An advisory lock keyed on the database name lets many processes start at once:
one migrates, the rest wait and find nothing to do.
*/
package migrate

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type Config struct {
	// Files holds the migrations, <version>_<name>.sql, at its root
	Files fs.FS
	// Schema is created if missing, holds db_migrations, and is the search_path migrations run under. "public" if empty
	Schema string
	// CreateDatabase creates the database first if it's missing: for local development and tests. Production databases
	// should be provisioned, so a typo in a URL doesn't make an empty one
	CreateDatabase bool
	// BeforeEach runs in each migration's transaction, before its SQL
	BeforeEach func(ctx context.Context, tx pgx.Tx) error
	// After runs once every migration has, in the last one's transaction: seeding a first user, say
	After func(ctx context.Context, tx pgx.Tx) error
	// Logf reports progress. log.Printf if nil
	Logf func(format string, args ...any)
}

type Migration struct {
	Version int
	Name    string
	SQL     string
}

// Run migrates database, on the server databaseURL points at, to the newest file in cfg.Files
func Run(ctx context.Context, databaseURL, database string, cfg Config) (err error) {
	if cfg.Schema == "" {
		cfg.Schema = "public"
	}
	if cfg.Logf == nil {
		cfg.Logf = log.Printf
	}
	migrations, err := Read(cfg.Files)
	if err != nil {
		return err
	}
	connConfig, err := pgx.ParseConfig(databaseURL)
	if err != nil {
		return fmt.Errorf("parsing database url: %w", err)
	}
	if cfg.CreateDatabase {
		if err := createDatabase(ctx, connConfig, database); err != nil {
			return err
		}
	}

	connConfig.Database = database
	if connConfig.RuntimeParams == nil {
		connConfig.RuntimeParams = map[string]string{}
	}
	connConfig.RuntimeParams["search_path"] = cfg.Schema
	conn, err := pgx.ConnectConfig(ctx, connConfig)
	if err != nil {
		return fmt.Errorf("connecting to %s: %w", database, err)
	}
	defer func() { err = errors.Join(err, conn.Close(context.Background())) }()

	// a session lock, so it's held across every migration's transaction
	lock := "running_migrations_" + database
	if _, err := conn.Exec(ctx, "select pg_advisory_lock(hashtext($1))", lock); err != nil {
		return fmt.Errorf("taking the migration lock: %w", err)
	}
	defer func() {
		_, unlockErr := conn.Exec(context.Background(), "select pg_advisory_unlock(hashtext($1))", lock)
		err = errors.Join(err, unlockErr)
	}()

	schema := pgx.Identifier{cfg.Schema}.Sanitize()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, fmt.Sprintf(`
		create schema if not exists %[1]s;
		set search_path to %[1]s;
		create table if not exists db_migrations(
			version bigint not null primary key,
			started_at timestamp without time zone not null default now(),
			completed_at timestamp without time zone not null default clock_timestamp(),
			name text not null
		);`, schema)); err != nil {
		return fmt.Errorf("creating db_migrations: %w", err)
	}
	latest, err := readLatest(ctx, tx, "db_migrations")
	if err != nil {
		return err
	}
	if why := mismatch(latest, migrations, false); why != "" {
		return fmt.Errorf("refusing to migrate %s: %s; don't renumber migrations that have run, number a new one above the latest", database, why)
	}
	dbVersion := latest.Version
	if last := migrations[len(migrations)-1].Version; dbVersion >= last {
		cfg.Logf("No migrations required for %s.%s", database, cfg.Schema)
	} else {
		cfg.Logf("Migrating %s.%s from %v to %v", database, cfg.Schema, dbVersion, last)
	}

	for _, m := range migrations {
		if m.Version <= dbVersion {
			continue
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
		// not assigned to tx on failure: Begin returns a nil Tx then, which the deferred Rollback would panic on
		next, err := conn.Begin(ctx)
		if err != nil {
			return err
		}
		tx = next
		cfg.Logf("running %v", m.Name)
		if cfg.BeforeEach != nil {
			if err := cfg.BeforeEach(ctx, tx); err != nil {
				return fmt.Errorf("before %s: %w", m.Name, err)
			}
		}
		if _, err := tx.Exec(ctx, m.SQL); err != nil {
			return fmt.Errorf("running %s: %w", m.Name, err)
		}
		if _, err := tx.Exec(ctx, `insert into db_migrations (version, name) values ($1, $2)`, m.Version, m.Name); err != nil {
			return fmt.Errorf("recording %s: %w", m.Name, err)
		}
		// a migration that sets session timeouts mustn't leak them into the next; other settings take set local
		if _, err := tx.Exec(ctx, `reset statement_timeout; reset lock_timeout;`); err != nil {
			return err
		}
	}
	if cfg.After != nil {
		if err := cfg.After(ctx, tx); err != nil {
			return fmt.Errorf("after migrating: %w", err)
		}
	}
	return tx.Commit(ctx)
}

func createDatabase(ctx context.Context, connConfig *pgx.ConnConfig, database string) (err error) {
	conn, err := pgx.ConnectConfig(ctx, connConfig)
	if err != nil {
		return fmt.Errorf("connecting to create %s: %w", database, err)
	}
	defer func() { err = errors.Join(err, conn.Close(context.Background())) }()
	var exists bool
	if err := conn.QueryRow(ctx, "select exists(select 1 from pg_database where datname=$1)", database).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return nil
	}
	_, err = conn.Exec(ctx, "create database "+pgx.Identifier{database}.Sanitize())
	// another process created it first
	if pgErr := (*pgconn.PgError)(nil); errors.As(err, &pgErr) && pgErr.Code == "42P04" {
		return nil
	}
	return err
}

// readLatest returns the newest migration table records, a zero Migration if it's empty
func readLatest(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, table string) (Migration, error) {
	var m Migration
	err := q.QueryRow(ctx, "select version, name from "+table+" order by version desc limit 1").Scan(&m.Version, &m.Name)
	if errors.Is(err, pgx.ErrNoRows) {
		return Migration{}, nil
	}
	if err != nil {
		return Migration{}, fmt.Errorf("reading the latest migration: %w", err)
	}
	return m, nil
}

/*
mismatch says how latest, the newest migration a database ran, disagrees with migrations, "" when it doesn't: its
version's file is now another, as when two branches took the same number and the database ran the other branch's. Only
the newest is compared, so history renumbered or folded below it never matters.

A latest migration with no file is a mismatch only with strict: Run allows it, so a rolled-back build still starts on
a database a newer one migrated.
*/
func mismatch(latest Migration, migrations []Migration, strict bool) string {
	if latest.Version == 0 {
		return ""
	}
	for _, m := range migrations {
		if m.Version == latest.Version {
			if m.Name != latest.Name {
				return fmt.Sprintf("it ran %s as version %d, which is now %s", latest.Name, latest.Version, m.Name)
			}
			return ""
		}
	}
	if strict {
		return fmt.Sprintf("it ran %s, which this build doesn't have", latest.Name)
	}
	return ""
}

// Mismatch says why Run can't migrate the database conn is connected to, "" when it can (or it was never migrated):
// see mismatch, which here also refuses migrations cfg.Files doesn't have. Another branch's checkout sharing a test
// database leaves it so; a test run can start it over instead of failing on it. Only cfg's Files and Schema are read
func Mismatch(ctx context.Context, conn *pgx.Conn, cfg Config) (string, error) {
	if cfg.Schema == "" {
		cfg.Schema = "public"
	}
	table := pgx.Identifier{cfg.Schema, "db_migrations"}.Sanitize()
	var migrated bool
	if err := conn.QueryRow(ctx, "select to_regclass($1) is not null", table).Scan(&migrated); err != nil {
		return "", fmt.Errorf("checking for db_migrations: %w", err)
	}
	if !migrated {
		return "", nil
	}
	latest, err := readLatest(ctx, conn, table)
	if err != nil {
		return "", err
	}
	migrations, err := Read(cfg.Files)
	if err != nil {
		return "", err
	}
	return mismatch(latest, migrations, true), nil
}

// Read returns the migrations in files, in version order
func Read(files fs.FS) ([]Migration, error) {
	entries, err := fs.ReadDir(files, ".")
	if err != nil {
		return nil, fmt.Errorf("reading migrations: %w", err)
	}
	migrations := []Migration{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		version, _, ok := strings.Cut(e.Name(), "_")
		number, err := strconv.Atoi(version)
		if !ok || err != nil {
			return nil, fmt.Errorf("migration %q needs to be named <version>_<name>.sql", e.Name())
		}
		sql, err := fs.ReadFile(files, e.Name())
		if err != nil {
			return nil, err
		}
		migrations = append(migrations, Migration{Version: number, Name: e.Name(), SQL: string(sql)})
	}
	if len(migrations) == 0 {
		return nil, errors.New("no migrations")
	}
	sort.Slice(migrations, func(i, j int) bool { return migrations[i].Version < migrations[j].Version })
	// a repeated version fails its db_migrations insert, or is skipped once a later version has run
	for i := 1; i < len(migrations); i++ {
		if migrations[i].Version == migrations[i-1].Version {
			return nil, fmt.Errorf("migrations %s and %s share version %d; renumber one", migrations[i-1].Name, migrations[i].Name, migrations[i].Version)
		}
	}
	return migrations, nil
}
