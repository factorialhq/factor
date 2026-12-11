package pgtx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/factorialhq/factor/pgtestdb"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// the database these tests share, named by pgtestdb.RunPrefix under this base and kind so a run can sweep what a
// killed one left behind. Each test writes rows under its own name, so they run in parallel
const (
	runBase = "pgtx_test"
	runKind = "pkgrun"
)

// DATABASE_URL's server, and the database on it these tests share
var testURL, testDatabase string

// what the hooks saw for one test: every test's context carries its own, so the hooks, set once for all of them, record
// each test's transactions apart
type recorder struct {
	pool   *pgxpool.Pool
	mu     sync.Mutex
	events []string
}

type recorderKey struct{}

func (r *recorder) add(event string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, event)
}

func (r *recorder) seen() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.events, " ")
}

func recorderOf(ctx context.Context) *recorder {
	r, _ := ctx.Value(recorderKey{}).(*recorder)
	return r
}

func TestMain(m *testing.M) {
	SetHooks(Hooks{
		Scope: func(ctx context.Context) func() {
			r := recorderOf(ctx)
			r.add("scope")
			return func() { r.add(fmt.Sprintf("scope-end(held %d)", r.pool.Stat().AcquiredConns())) }
		},
		Acquired: func(ctx context.Context, conn *pgxpool.Conn) func() {
			r := recorderOf(ctx)
			r.add("acquired")
			return func() { r.add(fmt.Sprintf("acquired-end(held %d)", r.pool.Stat().AcquiredConns())) }
		},
		Failed: func(ctx context.Context, err error) { recorderOf(ctx).add("failed") },
	})
	os.Exit(runTests(m))
}

func runTests(m *testing.M) int {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return m.Run() // each test skips
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	defer conn.Close(ctx)
	if err := pgtestdb.DropRuns(ctx, conn, runBase, runKind, false, nil); err != nil {
		fmt.Println(err)
		return 1
	}
	name := pgtestdb.RunName(pgtestdb.RunPrefix(runBase, runKind), "1")
	if _, err := conn.Exec(ctx, "create database "+pgx.Identifier{name}.Sanitize()); err != nil {
		fmt.Println(err)
		return 1
	}
	defer pgtestdb.Drop(ctx, conn, name, nil)
	config, err := pgx.ParseConfig(url)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	config.Database = name
	testURL, testDatabase = url, name
	setup, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	_, err = setup.Exec(ctx, "create table rows (test text not null)")
	setup.Close(ctx)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	return m.Run()
}

// a pool of maxConns on the test database, and a context whose transactions its recorder sees
func setup(t *testing.T, maxConns int32) (context.Context, *pgxpool.Pool, *recorder) {
	t.Helper()
	if testURL == "" {
		t.Skip("DATABASE_URL isn't set")
	}
	config, err := pgxpool.ParseConfig(testURL)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.Database = testDatabase
	config.MaxConns = maxConns
	pool, err := pgxpool.NewWithConfig(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	// -count=N reruns a test on the same database
	if _, err := pool.Exec(context.Background(), "delete from rows where test = $1", t.Name()); err != nil {
		t.Fatal(err)
	}
	r := &recorder{pool: pool}
	return context.WithValue(context.Background(), recorderKey{}, r), pool, r
}

func insert(ctx context.Context, t *testing.T) func(tx pgx.Tx) (int, error) {
	return func(tx pgx.Tx) (int, error) {
		_, err := tx.Exec(ctx, "insert into rows (test) values ($1)", t.Name())
		return 7, err
	}
}

func count(ctx context.Context, t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, "select count(*) from rows where test = $1", t.Name()).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRunCommitsOnlyWhenAskedAndFnSucceeds(t *testing.T) {
	t.Parallel()
	ctx, pool, r := setup(t, 2)

	got, err := Run(ctx, pool, false, insert(ctx, t))
	if err != nil || got != 7 || count(ctx, t, pool) != 0 {
		t.Fatalf("a run that doesn't commit returns its result and leaves nothing: %d, %v", got, err)
	}
	// the connection is back in the pool before Scope's end runs, and still held when Acquired's does
	if want := "scope acquired acquired-end(held 1) scope-end(held 0)"; r.seen() != want {
		t.Fatalf("hooks ran %q, want %q", r.seen(), want)
	}

	failure := errors.New("write failed")
	_, err = Run(ctx, pool, true, func(tx pgx.Tx) (int, error) {
		_, _ = insert(ctx, t)(tx)
		return 0, failure
	})
	if !errors.Is(err, failure) || count(ctx, t, pool) != 0 {
		t.Fatalf("fn's error is returned and rolls back: %v", err)
	}

	got, err = Run(ctx, pool, true, insert(ctx, t))
	if err != nil || got != 7 || count(ctx, t, pool) != 1 {
		t.Fatalf("a run that commits keeps its write: %d, %v", got, err)
	}
	if strings.Contains(r.seen(), "failed") {
		t.Fatalf("Failed isn't for fn's own error: %q", r.seen())
	}
}

func TestRunRollsBackAPanicAndPassesItOn(t *testing.T) {
	t.Parallel()
	ctx, pool, r := setup(t, 1)
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("fn's panic should go on")
			}
		}()
		_, _ = Run(ctx, pool, true, func(tx pgx.Tx) (int, error) {
			_, _ = insert(ctx, t)(tx)
			panic("write panicked")
		})
	}()
	if count(ctx, t, pool) != 0 {
		t.Fatal("a panicking write rolls back")
	}
	if !strings.HasSuffix(r.seen(), "acquired-end(held 1) scope-end(held 0)") {
		t.Fatalf("a panic still releases the connection: %q", r.seen())
	}
}

func TestAfterCommitRunsOnlyOnceCommittedInOrder(t *testing.T) {
	t.Parallel()
	ctx, pool, _ := setup(t, 2)
	run := func(commit bool, fail error, fns ...func()) error {
		_, err := Run(ctx, pool, commit, func(tx pgx.Tx) (int, error) {
			for _, fn := range fns {
				tx.(AfterCommitter).AfterCommit(fn)
			}
			return 0, fail
		})
		return err
	}
	var ran []int
	if err := run(true, nil, func() { ran = append(ran, 1) }, func() { panic("after commit") }, func() { ran = append(ran, 3) }); err != nil {
		t.Fatalf("a panicking after commit function doesn't fail the committed write: %v", err)
	}
	if !slices.Equal(ran, []int{1, 3}) {
		t.Fatalf("ran %v", ran)
	}
	ran = nil
	_ = run(false, nil, func() { ran = append(ran, 1) })
	_ = run(true, errors.New("write failed"), func() { ran = append(ran, 2) })
	if len(ran) != 0 {
		t.Fatalf("ran %v without a commit", ran)
	}
}

// before commit functions run in the transaction just before it commits, in order and with any they add; the first
// error rolls the write back and is what Run returns. A run that doesn't commit never runs them.
func TestBeforeCommitRunsInTheTransactionAndItsErrorRollsBack(t *testing.T) {
	t.Parallel()
	ctx, pool, _ := setup(t, 1)
	var ran []string
	before := func(commit bool, fail error) (int, error) {
		return Run(ctx, pool, commit, func(tx pgx.Tx) (int, error) {
			committer := tx.(BeforeCommitter)
			committer.BeforeCommit(func() error {
				ran = append(ran, "first")
				// the transaction is still open: what it writes commits with the rest
				_, err := insert(ctx, t)(tx)
				committer.BeforeCommit(func() error { ran = append(ran, "added"); return nil })
				return err
			})
			committer.BeforeCommit(func() error { ran = append(ran, "second"); return fail })
			committer.BeforeCommit(func() error { ran = append(ran, "after the failure"); return nil })
			return insert(ctx, t)(tx)
		})
	}
	if _, err := before(true, nil); err != nil || count(ctx, t, pool) != 2 {
		t.Fatalf("a run that commits writes what its before commit functions did: %v", err)
	}
	if want := []string{"first", "second", "after the failure", "added"}; !slices.Equal(ran, want) {
		t.Fatalf("ran %v, want %v", ran, want)
	}

	ran = nil
	failure := errors.New("refused at commit")
	if _, err := before(true, failure); !errors.Is(err, failure) || count(ctx, t, pool) != 2 {
		t.Fatalf("a before commit function's error is returned and rolls the write back: %v", err)
	}
	if want := []string{"first", "second"}; !slices.Equal(ran, want) {
		t.Fatalf("ran %v, want %v: the first error stops them", ran, want)
	}

	ran = nil
	if _, err := before(false, nil); err != nil || len(ran) != 0 {
		t.Fatalf("a run that doesn't commit ran %v: %v", ran, err)
	}
}

// an after commit function runs once the connection is back in the pool, so one that starts a transaction of its own
// holds one connection, not two: on a pool of one it would otherwise wait on itself forever
func TestAfterCommitRunsOnceTheConnectionIsBack(t *testing.T) {
	t.Parallel()
	ctx, pool, r := setup(t, 1)
	held := int32(-1)
	_, err := Run(ctx, pool, true, func(tx pgx.Tx) (int, error) {
		tx.(AfterCommitter).AfterCommit(func() {
			held = pool.Stat().AcquiredConns()
			r.add("after-commit")
			_, err := Run(ctx, pool, true, insert(ctx, t))
			if err != nil {
				t.Errorf("a transaction from an after commit function: %v", err)
			}
		})
		return 0, nil
	})
	if err != nil || held != 0 || count(ctx, t, pool) != 1 {
		t.Fatalf("after commit ran holding %d connections: %v", held, err)
	}
	if !strings.HasPrefix(r.seen(), "scope acquired acquired-end(held 1) after-commit") {
		t.Fatalf("after commit runs after the connection is back, before Scope ends: %q", r.seen())
	}
}

func TestRunRefusesMoreThanOneTxOptions(t *testing.T) {
	defer func() {
		if r := recover(); r != "pgtx: at most one pgx.TxOptions" {
			t.Fatalf("two TxOptions should panic, got %v", r)
		}
	}()
	_, _ = Run(context.Background(), nil, false, func(tx pgx.Tx) (int, error) { return 0, nil }, pgx.TxOptions{}, pgx.TxOptions{})
}

func TestRunAcquireWithinGivesUpOnABusyPool(t *testing.T) {
	t.Parallel()
	ctx, pool, r := setup(t, 1)
	held, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	ran := false
	_, err = RunAcquireWithin(ctx, pool, 50*time.Millisecond, true, func(tx pgx.Tx) (int, error) { ran = true; return 0, nil })
	if err == nil || ran {
		t.Fatalf("a busy pool past the wait fails without running fn: %v, ran %v", err, ran)
	}
	// a wait the caller chose to give up on isn't a failure
	if want := "scope scope-end(held 1)"; r.seen() != want {
		t.Fatalf("hooks ran %q, want %q", r.seen(), want)
	}
}

func TestRunReportsAFailedAcquire(t *testing.T) {
	t.Parallel()
	ctx, pool, r := setup(t, 1)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, err := Run(cancelled, pool, true, func(tx pgx.Tx) (int, error) { return 0, nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if want := "scope failed scope-end(held 0)"; r.seen() != want {
		t.Fatalf("hooks ran %q, want %q", r.seen(), want)
	}
}
