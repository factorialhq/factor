package migrate

import (
	"context"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/factorialhq/factor/pgtestdb"

	"github.com/jackc/pgx/v5"
)

func files(names ...string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for _, name := range names {
		table := strings.TrimSuffix(strings.SplitN(name, "_", 2)[1], ".sql")
		fsys[name] = &fstest.MapFile{Data: []byte("create table " + table + " (id int);")}
	}
	return fsys
}

func TestReadOrdersByVersion(t *testing.T) {
	got, err := Read(files("10_c.sql", "2_b.sql", "1_a.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Name != "1_a.sql" || got[1].Version != 2 || got[2].Version != 10 {
		t.Fatalf("got %+v", got)
	}
}

func TestReadRefusesBadNamesAndSharedVersions(t *testing.T) {
	for _, fsys := range []fstest.MapFS{files("1_a.sql", "1_b.sql"), {"a.sql": {}}, {"x_a.sql": {}}, {}} {
		if _, err := Read(fsys); err == nil {
			t.Errorf("expected %v to be refused", fsys)
		}
	}
}

var databases atomic.Int64

// the databases these tests make are named by pgtestdb.RunPrefix under this base and kind, so a run can sweep what a
// killed one left behind
const (
	runBase = "migrate_test"
	runKind = "pkgrun"
)

var sweep sync.Once

// database is a fresh name on DATABASE_URL's server, dropped after the test
func database(t *testing.T) (url, name string) {
	t.Helper()
	url = os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL isn't set")
	}
	sweep.Do(func() {
		conn, err := pgx.Connect(context.Background(), url)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close(context.Background())
		if err := pgtestdb.DropRuns(context.Background(), conn, runBase, runKind, false, nil); err != nil {
			t.Error(err)
		}
	})
	name = pgtestdb.RunName(pgtestdb.RunPrefix(runBase, runKind), strconv.FormatInt(databases.Add(1), 10))
	t.Cleanup(func() {
		conn, err := pgx.Connect(context.Background(), url)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close(context.Background())
		if _, err := conn.Exec(context.Background(), "drop database if exists "+pgx.Identifier{name}.Sanitize()+" with (force)"); err != nil {
			t.Error(err)
		}
	})
	return url, name
}

func ran(t *testing.T, url, name string) []string {
	t.Helper()
	config, err := pgx.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	config.Database = name
	conn, err := pgx.ConnectConfig(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	rows, _ := conn.Query(context.Background(), "select name from public.db_migrations order by version")
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return names
}

func quiet(string, ...any) {}

func TestRunRunsEachMigrationOnce(t *testing.T) {
	t.Parallel()
	url, name := database(t)
	ctx := context.Background()
	afters := 0
	cfg := Config{CreateDatabase: true, Logf: quiet, After: func(context.Context, pgx.Tx) error { afters++; return nil }}

	cfg.Files = files("1_a.sql", "2_b.sql")
	if err := Run(ctx, url, name, cfg); err != nil {
		t.Fatal(err)
	}
	cfg.Files = files("1_a.sql", "2_b.sql", "3_c.sql")
	// a second run would fail creating a and b again
	if err := Run(ctx, url, name, cfg); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(ran(t, url, name), " "); got != "1_a.sql 2_b.sql 3_c.sql" || afters != 2 {
		t.Fatalf("ran %s, After %d times", got, afters)
	}
}

func TestRunRefusesARenumberedMigration(t *testing.T) {
	t.Parallel()
	url, name := database(t)
	ctx := context.Background()
	if err := Run(ctx, url, name, Config{Files: files("1_a.sql", "3_c.sql"), CreateDatabase: true, Logf: quiet}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		files   fstest.MapFS
		refusal string
	}{
		{files("1_a.sql", "3_d.sql"), "don't renumber"},
	} {
		err := Run(ctx, url, name, Config{Files: c.files, Logf: quiet})
		if err == nil || !strings.Contains(err.Error(), c.refusal) {
			t.Errorf("expected %q, got %v", c.refusal, err)
		}
	}
	// a rolled-back build, missing a migration the database ran, still starts
	if err := Run(ctx, url, name, Config{Files: files("1_a.sql"), Logf: quiet}); err != nil {
		t.Errorf("a build without 3_c.sql should still run on it: %v", err)
	}
}

func TestRunKeepsTheMigrationsBeforeOneThatFails(t *testing.T) {
	t.Parallel()
	url, name := database(t)
	fsys := files("1_a.sql", "3_c.sql")
	fsys["2_b.sql"] = &fstest.MapFile{Data: []byte("select 1/0;")}
	err := Run(context.Background(), url, name, Config{Files: fsys, CreateDatabase: true, Logf: quiet})
	if err == nil || !strings.Contains(err.Error(), "2_b.sql") {
		t.Fatalf("expected 2_b.sql to fail, got %v", err)
	}
	if got := strings.Join(ran(t, url, name), " "); got != "1_a.sql" {
		t.Fatalf("ran %s", got)
	}
}

func TestMismatchSaysWhyRunCantMigrate(t *testing.T) {
	t.Parallel()
	url, name := database(t)
	ctx := context.Background()
	if err := Run(ctx, url, name, Config{Files: files("1_a.sql", "3_c.sql"), CreateDatabase: true, Logf: quiet}); err != nil {
		t.Fatal(err)
	}
	config, err := pgx.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	config.Database = name
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	for _, c := range []struct {
		files fstest.MapFS
		want  string
	}{
		{files("1_a.sql", "3_c.sql", "4_d.sql"), ""},
		{files("1_a.sql", "3_d.sql"), "which is now 3_d.sql"},
		{files("1_a.sql"), "doesn't have"},
	} {
		got, err := Mismatch(ctx, conn, Config{Files: c.files})
		if err != nil {
			t.Fatal(err)
		}
		if c.want == "" && got != "" || !strings.Contains(got, c.want) {
			t.Errorf("want %q, got %q", c.want, got)
		}
	}
}

// only the newest migration a database ran is compared: history renumbered or folded below it doesn't matter
func TestMismatchComparesOnlyTheLatest(t *testing.T) {
	t.Parallel()
	latest := Migration{Version: 5, Name: "5_e.sql"}
	for _, c := range []struct {
		files  []string
		strict bool
		want   string
	}{
		{[]string{"1_renamed.sql", "2_baseline.sql", "5_e.sql", "6_f.sql"}, true, ""},
		{[]string{"4_baseline.sql", "5_e.sql"}, true, ""},
		{[]string{"3_c.sql", "5_other.sql"}, false, "which is now 5_other.sql"},
		{[]string{"3_c.sql", "4_d.sql"}, false, ""},
		{[]string{"3_c.sql", "4_d.sql"}, true, "doesn't have"},
	} {
		migrations := []Migration{}
		for _, name := range c.files {
			version, _, _ := strings.Cut(name, "_")
			n, _ := strconv.Atoi(version)
			migrations = append(migrations, Migration{Version: n, Name: name})
		}
		if got := mismatch(latest, migrations, c.strict); c.want == "" && got != "" || !strings.Contains(got, c.want) {
			t.Errorf("%v strict=%v: want %q, got %q", c.files, c.strict, c.want, got)
		}
	}
	if got := mismatch(Migration{}, []Migration{{Version: 1, Name: "1_a.sql"}}, true); got != "" {
		t.Errorf("a database that never migrated: %q", got)
	}
}
