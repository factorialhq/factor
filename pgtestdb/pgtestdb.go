/*
Package pgtestdb gives each test its own Postgres database, copied from a migrated template in milliseconds.

The pattern: migrate one template database per test run, then CREATE DATABASE ... TEMPLATE it for every test that
needs isolation. Names carry the run's pid (RunPrefix), so concurrent runs sharing a server never touch each other's
databases, and DropRuns can sweep what a crashed run left behind.
*/
package pgtestdb

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// MaxNameBytes is postgres' NAMEDATALEN-1. Longer names are silently truncated, so two names sharing their
// first 63 bytes would be the same database
const MaxNameBytes = 63

/*
AfterDrop runs after a database is dropped, for cluster-wide objects tied to it that dropping a database leaves
behind, like a role made per database by a migration. nil means nothing to clean up.
*/
type AfterDrop func(ctx context.Context, conn *pgx.Conn, database string) error

// RunPrefix names the databases this test process makes and drops itself (templates and their copies):
// <base>_<kind><pid>. The pid keeps runs sharing a base (an IDE run during a full test run) off each other's
// databases, and lets DropRuns tell a crashed run's leftovers from a live run's
func RunPrefix(base, kind string) string {
	return base + "_" + kind + strconv.Itoa(os.Getpid())
}

// RunName is prefix_suffix, cut to MaxNameBytes. The prefix and the suffix's first 7 bytes always fit,
// so a suffix that starts with a counter stays unique
func RunName(prefix, suffix string) string {
	if len(prefix) > MaxNameBytes-8 {
		panic(fmt.Sprintf("test database prefix %q is too long, shorten its base", prefix))
	}
	return truncate(prefix+"_"+suffix, MaxNameBytes)
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// Clone drops name and creates it again as a copy of template. A copy doesn't inherit database settings
// (alter database ... set), so it also gets template's, like statement timeouts set by a migration. Nobody may be
// connected to template. file_copy copies the files; the default writes the whole copy to the WAL too, which on an
// in-memory test server is that much more memory.
func Clone(ctx context.Context, conn *pgx.Conn, name, template string, afterDrop AfterDrop) error {
	if err := Drop(ctx, conn, name, afterDrop); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, "create database "+pgx.Identifier{name}.Sanitize()+" template "+pgx.Identifier{template}.Sanitize()+" strategy file_copy"); err != nil {
		return fmt.Errorf("creating database %s from %s: %w", name, template, err)
	}
	rows, err := conn.Query(ctx, `select setting
		from pg_db_role_setting s join pg_database d on d.oid = s.setdatabase, unnest(s.setconfig) setting
		where d.datname = $1 and s.setrole = 0`, template)
	if err != nil {
		return fmt.Errorf("reading settings of %s: %w", template, err)
	}
	settings, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("reading settings of %s: %w", template, err)
	}
	for _, setting := range settings {
		key, value, _ := strings.Cut(setting, "=")
		// list settings (search_path = a, b) are stored flattened, and quoting one as a whole would make it a single
		// element. Refuse rather than copy one wrong
		if strings.Contains(value, ",") {
			return fmt.Errorf("can't copy list setting %q from %s to %s", setting, template, name)
		}
		sql := "alter database " + pgx.Identifier{name}.Sanitize() + " set " + key + " = '" + strings.ReplaceAll(value, "'", "''") + "'"
		if _, err := conn.Exec(ctx, sql); err != nil {
			return fmt.Errorf("copying %s to %s: %w", setting, name, err)
		}
	}
	return nil
}

// Drop drops name if it exists, disconnecting anyone still on it, then runs afterDrop
func Drop(ctx context.Context, conn *pgx.Conn, name string, afterDrop AfterDrop) error {
	if err := drop(ctx, conn, name); err != nil {
		return err
	}
	if afterDrop == nil {
		return nil
	}
	return afterDrop(ctx, conn, name)
}

func drop(ctx context.Context, conn *pgx.Conn, name string) error {
	if _, err := conn.Exec(ctx, "drop database if exists "+pgx.Identifier{name}.Sanitize()+" with (force)"); err != nil {
		return fmt.Errorf("dropping database %s: %w", name, err)
	}
	return nil
}

// DropRuns drops every kind database (see RunPrefix) whose process isn't running anymore, whatever its base: a run
// killed under a base nobody uses again would otherwise leave its databases on the server forever. With includeOwn it
// also drops this process' own, under base. Liveness is a pid check on this machine, so every run sharing the
// database server must share this pid namespace: a run in a container would sweep the host's live databases, and the
// host the container's.
//
// afterDrop runs once all of them are dropped, since copies of a template may share what it cleans up
func DropRuns(ctx context.Context, conn *pgx.Conn, base, kind string, includeOwn bool, afterDrop AfterDrop) error {
	pattern := regexp.MustCompile("^(.*)_" + regexp.QuoteMeta(kind) + `(\d+)(_|$)`)
	rows, err := conn.Query(ctx, "select datname from pg_database where strpos(datname, $1) > 0", "_"+kind)
	if err != nil {
		return fmt.Errorf("listing test databases: %w", err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("listing test databases: %w", err)
	}
	var errs []error
	var dropped []string
	for _, name := range names {
		match := pattern.FindStringSubmatch(name)
		if match == nil {
			continue
		}
		pid, err := strconv.Atoi(match[2])
		if err != nil {
			continue
		}
		if pid == os.Getpid() {
			if !includeOwn || match[1] != base {
				continue
			}
		} else if processAlive(pid) {
			continue
		}
		if err := drop(ctx, conn, name); err != nil {
			errs = append(errs, err)
		} else {
			dropped = append(dropped, name)
		}
	}
	if afterDrop != nil {
		for _, name := range dropped {
			errs = append(errs, afterDrop(ctx, conn, name))
		}
	}
	return errors.Join(errs...)
}

/*
Stale says why the database conn is connected to can't be used as it is, "" when it can. A database migrated by
another checkout of the code, with migrations this one doesn't have, is the usual case.
*/
type Stale func(ctx context.Context, conn *pgx.Conn) (string, error)

// DropIfStale connects to name and drops it when stale gives a reason, which it returns, so the run builds it again
// rather than fail on it. A database that doesn't exist yet is left alone. Only for test databases: it's dropped even
// while another run is connected to it.
func DropIfStale(ctx context.Context, conn *pgx.Conn, name string, stale Stale, afterDrop AfterDrop) (string, error) {
	config := conn.Config().Copy()
	config.Database = name
	target, err := pgx.ConnectConfig(ctx, config)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "3D000" { // invalid_catalog_name: not made yet
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("connecting to %s: %w", name, err)
	}
	reason, err := stale(ctx, target)
	target.Close(ctx)
	if err != nil || reason == "" {
		return "", err
	}
	return reason, Drop(ctx, conn, name, afterDrop)
}

func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
