/*
Package pgtx runs a function in a Postgres transaction on a pgxpool connection: it commits when asked and the function
succeeds, rolls back otherwise (an error, a panic, or a read that asked not to commit). What the function queued with
BeforeCommit runs in the transaction just before it commits, and can still roll it back; what it queued with
AfterCommit runs once the commit is through and the connection is back in the pool.

An app sees each transaction through Hooks: to measure it, and to log what failed before the function ran. Connection
setup (a search_path, say) belongs in the pool's config, so every connection has it whether or not a hook ran. pgxpool
never resets a connection, so a transaction changes settings only with SET LOCAL: a plain SET leaks to the next borrower.
*/
package pgtx

import (
	"context"
	"log"
	"runtime/debug"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Hooks let an app see each transaction. Set them once, at startup, before any transaction runs. Each may be nil, but
// the funcs Scope and Acquired return may not
type Hooks struct {
	// Scope wraps the whole transaction. What it returns runs last, once the connection is back in the pool and the
	// after commit functions have run: on commit, rollback and panic alike, and also when no connection was had
	Scope func(ctx context.Context) func()
	// Acquired runs once the transaction holds its connection. What it returns runs just before the connection goes
	// back to the pool
	Acquired func(ctx context.Context, conn *pgxpool.Conn) func()
	// Failed sees what went wrong before the function ran: acquiring the connection or BEGIN. Not the function's own
	// error or the commit's, which the caller gets to handle, and not a wait RunAcquireWithin gave up on
	Failed func(ctx context.Context, err error)
}

var hooks Hooks

func SetHooks(h Hooks) {
	hooks = h
}

// Run runs fn in a transaction on a connection from pool, and commits it if commit is set and fn returns no error.
// options takes at most one, the BEGIN options
func Run[T any](ctx context.Context, pool *pgxpool.Pool, commit bool, fn func(tx pgx.Tx) (T, error), options ...pgx.TxOptions) (T, error) {
	return run(ctx, ctx, pool, commit, fn, options...)
}

// RunAcquireWithin is Run for work that would rather give up than wait on a busy pool: it fails when no connection frees
// up within wait.
func RunAcquireWithin[T any](ctx context.Context, pool *pgxpool.Pool, wait time.Duration, commit bool, fn func(tx pgx.Tx) (T, error), options ...pgx.TxOptions) (T, error) {
	acquireCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	return run(ctx, acquireCtx, pool, commit, fn, options...)
}

func run[T any](ctx context.Context, acquireCtx context.Context, pool *pgxpool.Pool, commit bool, fn func(tx pgx.Tx) (T, error), options ...pgx.TxOptions) (T, error) {
	if len(options) > 1 {
		panic("pgtx: at most one pgx.TxOptions")
	}
	// Deferred first so it runs last, once the connection below is back in the pool: what it does then (writing what
	// the transaction measured, say) gets a connection of its own, never one held beside this one
	if hooks.Scope != nil {
		defer hooks.Scope(ctx)()
	}
	// Deferred next so it runs once the connection is back in the pool, for the same reason: an after commit function
	// that starts a transaction of its own never holds two connections at once
	var hooked *commitTx
	committed := false
	defer func() {
		if committed {
			hooked.runAfterCommit()
		}
	}()
	var zero T
	conn, err := pool.Acquire(acquireCtx)
	// a busy pool outlasting the caller's own wait (RunAcquireWithin) is something it chose to give up on, not a
	// fault: one line, not a failure per request just when the pool is under strain
	if err != nil && ctx.Err() == nil && acquireCtx.Err() != nil {
		log.Printf("no connection free within the caller's wait: %v", err)
		return zero, err
	}
	if err != nil {
		// conn is nil when Acquire fails (cancelled request, exhausted pool), so releasing it here would panic
		// instead of surfacing the error.
		failed(ctx, err)
		return zero, err
	}
	defer conn.Release()
	if hooks.Acquired != nil {
		defer hooks.Acquired(ctx, conn)()
	}
	var txOptions pgx.TxOptions
	if len(options) > 0 {
		txOptions = options[0]
	}
	tx, err := conn.BeginTx(ctx, txOptions)
	if err != nil {
		// tx is nil when Begin fails, same as conn above.
		failed(ctx, err)
		return zero, err
	}
	// rolls back on an error, a panic, or a run that doesn't commit; a no-op once committed
	defer tx.Rollback(ctx)
	hooked = &commitTx{Tx: tx}
	result, err := fn(hooked)
	if err != nil {
		return zero, err
	}
	if !commit {
		return result, nil
	}
	if err = hooked.runBeforeCommit(); err != nil {
		return zero, err
	}
	if err = tx.Commit(ctx); err != nil {
		return zero, err
	}
	committed = true
	return result, nil
}

func failed(ctx context.Context, err error) {
	if hooks.Failed != nil {
		hooks.Failed(ctx, err)
	}
}

/*
BeforeCommitter is the transaction Run hands its function: BeforeCommit queues fn to run in it once the function
returned without error, just before COMMIT, in the order added (one may add more). The first error stops them and rolls
the transaction back, and Run returns it; a panic rolls back too. A transaction Run won't commit never runs them: it rolls
back anyway. Reach it from a pgx.Tx with a type assertion; a savepoint (tx.Begin) isn't one.
*/
type BeforeCommitter interface {
	BeforeCommit(fn func() error)
}

// AfterCommitter is the transaction Run hands its function: AfterCommit queues fn to run once the transaction commits,
// never when it rolls back. Reach it from a pgx.Tx with a type assertion; a savepoint (tx.Begin) isn't one.
type AfterCommitter interface {
	AfterCommit(fn func())
}

/*
commitTx collects what to run just before the transaction commits, and once it has. The after commit ones run on the
committing goroutine, in the order added, after the connection is back in the pool and before Run returns: so a write
handler's response goes out after them, and one may start a transaction of its own.
*/
type commitTx struct {
	pgx.Tx
	beforeCommit []func() error
	afterCommit  []func()
}

func (t *commitTx) BeforeCommit(fn func() error) {
	t.beforeCommit = append(t.beforeCommit, fn)
}

// runs each before commit function, by index: one may queue more, which run after it
func (t *commitTx) runBeforeCommit() error {
	for i := 0; i < len(t.beforeCommit); i++ {
		if err := t.beforeCommit[i](); err != nil {
			return err
		}
	}
	return nil
}

func (t *commitTx) AfterCommit(fn func()) {
	t.afterCommit = append(t.afterCommit, fn)
}

// runs each function, a panicking one only logged: the transaction committed, so failing its caller now would report a
// write that happened as one that didn't
func (t *commitTx) runAfterCommit() {
	for _, fn := range t.afterCommit {
		func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("ERROR: after commit function panicked, the transaction committed: %v\n%s", r, debug.Stack())
				}
			}()
			fn()
		}()
	}
}
