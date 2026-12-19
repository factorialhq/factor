// Package migrations is the app's schema: declarative SQL in schema/, listed in schema_order.yaml (pkg/auth's copied
// in by cmd/authgen), and the numbered migrations in sql/ that cmd/migrationgen writes from it.
package migrations

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"strings"

	"github.com/factorialhq/factor/auth"
	"github.com/factorialhq/factor/migrate"
	"github.com/factorialhq/factor/psql"

	"github.com/jackc/pgx/v5"
)

const (
	// SCHEMA is the Postgres schema the app's tables are in, and every connection's search_path
	SCHEMA = "app"
	// SCHEMA_ORDER lists the declarative schema's files, relative to the module root
	SCHEMA_ORDER = "internal/migrations/schema/schema_order.yaml"
	// AUTH_DIR holds authgen's copy of pkg/auth's schema, relative to SCHEMA_ORDER's directory
	AUTH_DIR = "auth"
	// SQL_DIR holds the numbered migrations, relative to the module root
	SQL_DIR = "internal/migrations/sql"
	// APP_ROLE is the role the app's connections switch to: no table's owner, no superuser, no BYPASSRLS, so row level
	// security holds it to the transaction's org. schema/app/app_role.sql grants it the tables. Roles are the server's,
	// not a database's: another app on the same server needs another name, or each could read the other's tables.
	APP_ROLE = "scaffold_app"
)

//go:embed sql/*.sql
var sqlFS embed.FS

// Files are the migrations this build runs
func Files() fs.FS {
	files, err := fs.Sub(sqlFS, "sql")
	if err != nil {
		panic(err)
	}
	return files
}

// Run migrates database, on the server databaseURL points at, with files. createDatabase makes it first if missing:
// local development and tests only. A bootstrapUserEmail other than "" is added as a user if missing, so someone can
// sign in to a new database. after, when not nil, runs last, in the migrations' transaction and as their user.
func Run(ctx context.Context, files fs.FS, databaseURL, database string, createDatabase bool, bootstrapUserEmail string, after func(context.Context, pgx.Tx) error) error {
	// outside local development the URL's own database may be closed to this user, and the app's exists
	roleDatabase := database
	if createDatabase {
		roleDatabase = ""
	}
	if err := ensureAppRole(ctx, databaseURL, roleDatabase); err != nil {
		return fmt.Errorf("creating role %s: %w", APP_ROLE, err)
	}
	return migrate.Run(ctx, databaseURL, database, migrate.Config{
		Files:          files,
		Schema:         SCHEMA,
		CreateDatabase: createDatabase,
		After: func(ctx context.Context, tx pgx.Tx) error {
			// the migrations grant APP_ROLE each table, but not the schema they're in
			if _, err := tx.Exec(ctx, fmt.Sprintf("grant usage on schema %s to %s", pgx.Identifier{SCHEMA}.Sanitize(), pgx.Identifier{APP_ROLE}.Sanitize())); err != nil {
				return err
			}
			if bootstrapUserEmail != "" {
				if err := bootstrapUser(txSession{ctx, tx}, bootstrapUserEmail); err != nil {
					return err
				}
			}
			if after == nil {
				return nil
			}
			return after(ctx, tx)
		},
	})
}

/*
ensureAppRole creates APP_ROLE on the server databaseURL points at, unless it's there, and makes the user it connects as
a member, so the app's connections, which sign in as that user too, can switch to it. It connects to database, or to the
URL's own when that's "". Without CREATEROLE, have an administrator create the role and grant it first; also when another
user created it (staging and production on one server), as CREATEROLE only grants roles that user made.
*/
func ensureAppRole(ctx context.Context, databaseURL, database string) (err error) {
	connConfig, err := pgx.ParseConfig(databaseURL)
	if err != nil {
		return err
	}
	if database != "" {
		connConfig.Database = database
	}
	conn, err := pgx.ConnectConfig(ctx, connConfig)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, conn.Close(context.Background())) }()
	// parallel test runs make it at once: the loser's create fails on the role the winner made. APP_ROLE is a plain
	// lowercase name, as is in a literal and an identifier alike
	_, err = conn.Exec(ctx, fmt.Sprintf(`do $$
begin
	if not exists (select 1 from pg_roles where rolname = '%[1]s') then
		begin
			create role %[1]s nologin;
		exception when duplicate_object or unique_violation then null;
		end;
	end if;
	if not pg_has_role(current_user, '%[1]s', 'set') then
		execute format('grant %[1]s to %%I', current_user);
	end if;
end
$$`, APP_ROLE))
	return err
}

// bootstrapUser adds a user with email if missing. One that's there but inactive is left so, with a warning: it may have
// been deactivated, or signed up by someone else with a password of theirs (see app.Signup).
func bootstrapUser(session txSession, email string) error {
	store := auth.Postgres{}
	user, err := store.UserByEmail(session, email)
	if err == nil && !user.Active {
		log.Printf("the bootstrap user %s exists but is inactive, so they can't sign in", user.Email)
	}
	if !errors.Is(err, auth.ErrUserNotFound) {
		return err
	}
	_, err = store.UsersCreate(session, []auth.UserCreate{{Email: strings.TrimSpace(email)}})
	return err
}

type txSession struct {
	ctx context.Context
	tx  pgx.Tx
}

func (s txSession) Context() context.Context { return s.ctx }
func (s txSession) Querier() psql.Querier    { return s.tx }
