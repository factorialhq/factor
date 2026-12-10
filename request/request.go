/*
Package request is the core of a unit of work: a Session (a context, the transaction it runs in, who acts, and the
request's id) and the hooks a write runs in its transaction before it commits.

The app picks its own actor type, and builds on Session for what else its writes carry. What every write must check or
react to (plugin hooks, approval rules, validations) it pushes to the session's Queues, and runs as FinishHooks once
the write's own work is done. Nothing here
enforces that: the code that commits the write must call FinishWrite first, and a write committed without it skips them.
*/
package request

import (
	"context"
	"errors"
	"fmt"

	"github.com/factorialhq/factor/pgtx"
	"github.com/factorialhq/factor/psql"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Session is what queries run in (a psql.Session), with who they run for, the id of the request they belong to, and
// the queues its writes add to for the FinishHooks.
type Session[A any] struct {
	Ctx    context.Context
	Tx     pgx.Tx
	Actor  A
	ReqId  uuid.UUID
	Queues *Queues
}

// New starts a session in tx, with no actor yet, under ctx's request id or a new one, with an empty queue for each key.
func New[A any](ctx context.Context, tx pgx.Tx, queues ...queueKey) Session[A] {
	ctx = WithID(ctx)
	return Session[A]{Ctx: ctx, Tx: tx, ReqId: ID(ctx), Queues: NewQueues(queues...)}
}

// Context and Querier make a Session the psql.Session queries run in
func (s Session[A]) Context() context.Context { return s.Ctx }
func (s Session[A]) Querier() psql.Querier    { return s.Tx }

/*
AfterCommit runs fn once the session's transaction commits, never when it rolls back or is refused. Only a transaction
pgtx.Run began runs them; in any other (a savepoint, a test's transaction that never commits) fn never runs. For what
must only happen once the write is real. It runs once the connection is back in the pool, so it may open a transaction
of its own, but before the response goes out and with its errors reaching no one: keep it cheap, and to work that can
be lost.
*/
func (s Session[A]) AfterCommit(fn func()) {
	if committer, ok := s.Tx.(pgtx.AfterCommitter); ok {
		committer.AfterCommit(fn)
	}
}

type idKey struct{}

// WithID gives ctx a request id, one per HTTP request or background execution, unless it has one. Derived contexts
// and further sessions keep it.
func WithID(ctx context.Context) context.Context {
	if ID(ctx) != uuid.Nil {
		return ctx
	}
	return context.WithValue(ctx, idKey{}, uuid.Must(uuid.NewV7()))
}

// ID is ctx's request id, uuid.Nil when it has none
func ID(ctx context.Context) uuid.UUID {
	id, _ := ctx.Value(idKey{}).(uuid.UUID)
	return id
}

// FinishHook is work a write queues on its session S, run in the write's transaction once its own work is done and
// before it commits.
type FinishHook[S any] struct {
	// Pending reports whether s has work queued for the hook
	Pending func(s S) bool
	// Run does that work. It may queue more, for this hook or another
	Run func(s S) error
}

// ErrTooManyRounds is FinishWrite giving up on hooks that kept queueing work for each other, a cycle most likely
var ErrTooManyRounds = errors.New("write hooks still had work queued")

/*
FinishWrite runs each hook with work pending on s, in order, and again while any has more, for at most maxRounds rounds.
A hook that queues work for an earlier one gets it run next round; one that queues for a later one, this round. The
first error stops it: the write should roll back.
*/
func FinishWrite[S any](s S, maxRounds int, hooks ...FinishHook[S]) error {
	for round := 0; pending(s, hooks); round++ {
		if round >= maxRounds {
			return fmt.Errorf("%w after %d rounds", ErrTooManyRounds, maxRounds)
		}
		for _, hook := range hooks {
			if !hook.Pending(s) {
				continue
			}
			if err := hook.Run(s); err != nil {
				return err
			}
		}
	}
	return nil
}

func pending[S any](s S, hooks []FinishHook[S]) bool {
	for _, hook := range hooks {
		if hook.Pending(s) {
			return true
		}
	}
	return false
}
