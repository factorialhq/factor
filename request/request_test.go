package request

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/factorialhq/factor/psql"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type queues struct {
	a, b *int
	ran  *[]string
}

func newQueues() queues {
	a, b := 0, 0
	return queues{a: &a, b: &b, ran: &[]string{}}
}

// hook drains its queue, and while more is left queues one item for next
func hook(name string, own func(queues) *int, next func(queues) *int) FinishHook[queues] {
	return FinishHook[queues]{
		Pending: func(q queues) bool { return *own(q) > 0 },
		Run: func(q queues) error {
			*q.ran = append(*q.ran, name)
			*own(q)--
			if next != nil && *own(q) > 0 {
				*next(q)++
			}
			return nil
		},
	}
}

func a(q queues) *int { return q.a }
func b(q queues) *int { return q.b }

func TestFinishWriteRunsHooksInOrderUntilNoneQueued(t *testing.T) {
	q := newQueues()
	*q.a = 2
	if err := FinishWrite(q, 5, hook("a", a, b), hook("b", b, nil)); err != nil {
		t.Fatal(err)
	}
	// round one: a queues for b, which runs the same round; round two: a's last
	if want := []string{"a", "b", "a"}; !slices.Equal(*q.ran, want) {
		t.Fatalf("ran %v, want %v", *q.ran, want)
	}
}

func TestFinishWriteSkipsHooksWithNothingPending(t *testing.T) {
	q := newQueues()
	if err := FinishWrite(q, 1, hook("a", a, nil)); err != nil {
		t.Fatal(err)
	}
	if len(*q.ran) != 0 {
		t.Fatalf("ran %v with nothing queued", *q.ran)
	}
}

func TestFinishWriteStopsAHookCycle(t *testing.T) {
	q := newQueues()
	*q.a = 1
	cycle := []FinishHook[queues]{
		{Pending: func(q queues) bool { return *q.a > 0 }, Run: func(q queues) error { *q.a--; *q.b++; return nil }},
		{Pending: func(q queues) bool { return *q.b > 0 }, Run: func(q queues) error { *q.b--; *q.a++; return nil }},
	}
	if err := FinishWrite(q, 3, cycle...); !errors.Is(err, ErrTooManyRounds) {
		t.Fatalf("got %v, want ErrTooManyRounds", err)
	}
}

func TestFinishWriteStopsAtTheFirstError(t *testing.T) {
	q := newQueues()
	*q.a, *q.b = 1, 1
	failed := errors.New("refused")
	refuse := FinishHook[queues]{Pending: func(q queues) bool { return *q.a > 0 }, Run: func(queues) error { return failed }}
	if err := FinishWrite(q, 5, refuse, hook("b", b, nil)); !errors.Is(err, failed) {
		t.Fatalf("got %v, want the hook's error", err)
	}
	if len(*q.ran) != 0 {
		t.Fatalf("ran %v after an error", *q.ran)
	}
}

func TestNewKeepsTheRequestId(t *testing.T) {
	ctx := WithID(context.Background())
	s := New[string](ctx, nil)
	if s.ReqId == uuid.Nil || s.ReqId != ID(ctx) || ID(s.Ctx) != s.ReqId {
		t.Fatalf("session request id %v, context's %v", s.ReqId, ID(ctx))
	}
	if fresh := New[string](context.Background(), nil); fresh.ReqId == uuid.Nil || fresh.ReqId == s.ReqId {
		t.Fatalf("a context without a request id got %v", fresh.ReqId)
	}
}

func TestFinishRegistryRunsItsHooksAndWrapsErrors(t *testing.T) {
	failure := errors.New("refused")
	r := NewFinishRegistry[queues](2, func(err error) error { return errors.Join(failure, err) })
	if r.Registered() {
		t.Fatal("a new registry has no hooks")
	}
	r.Register(hook("a", a, b))
	r.Register(hook("b", b, nil))
	q := newQueues()
	*q.a = 2
	if err := r.Finish(q); err != nil || !slices.Equal(*q.ran, []string{"a", "b", "a"}) {
		t.Fatalf("ran %v: %v", *q.ran, err)
	}
	// nothing left: finishing again does nothing
	if err := r.Finish(q); err != nil || len(*q.ran) != 3 {
		t.Fatalf("a finished write ran %v again: %v", *q.ran, err)
	}
	*q.a = 9
	if err := r.Finish(q); !errors.Is(err, failure) || !errors.Is(err, ErrTooManyRounds) {
		t.Fatalf("got %v, want ErrTooManyRounds wrapped", err)
	}
}

func TestLastQueuedFromIsSharedBySwappedHandles(t *testing.T) {
	s := New[string](context.Background(), nil, numbers, words)
	if _, ok := LastQueuedFrom[Session[string]](s.Queues); ok {
		t.Fatal("nothing was queued yet")
	}
	copied := s
	copied.Actor = "copy"
	copied.Queues = numbers.Swap(copied.Queues, &Queue[int]{})
	copied.Queues.QueuedFrom(copied)
	if from, ok := LastQueuedFrom[Session[string]](s.Queues); !ok || from.Actor != "copy" {
		t.Fatalf("got %v, %v: want the copy that queued", from.Actor, ok)
	}
	if _, ok := LastQueuedFrom[int](s.Queues); ok {
		t.Fatal("a session of another type")
	}
}

// appSession is an app's own session type, built on Session
type appSession struct {
	Session[string]
	Extra int
}

// registerSummer is a plugins package's hooks, written without knowing the app's session type: it reaches its queue
// through QueueSet and the write's context and transaction through Context and Querier, and Registers on the registry
// the app hands it
func registerSummer[S QueueSource](r *FinishRegistry[S], sum *int, reqId *uuid.UUID, querier *psql.Querier) {
	r.Register(FinishHook[S]{
		Pending: func(s S) bool { return numbers.In(s.QueueSet()).Len() > 0 },
		Run: func(s S) error {
			for _, n := range numbers.In(s.QueueSet()).Take() {
				*sum += n
			}
			*reqId, *querier = ID(s.Context()), s.Querier()
			return nil
		},
	})
}

func TestGenericHooksReachTheQueuesAndTransactionOfAnAppSession(t *testing.T) {
	r := NewFinishRegistry[appSession](2, nil)
	sum, reqId := 0, uuid.Nil
	var querier psql.Querier
	registerSummer(r, &sum, &reqId, &querier)
	var tx pgx.Tx = fakeTx{}
	s := appSession{Session: New[string](context.Background(), tx, numbers)}
	numbers.In(s.Queues).Push(1, 2, 3)
	if err := r.Finish(s); err != nil || sum != 6 || numbers.In(s.Queues).Len() != 0 {
		t.Fatalf("sum %d, left %d: %v", sum, numbers.In(s.Queues).Len(), err)
	}
	if reqId != s.ReqId || querier != tx {
		t.Fatalf("the hook got request %v and querier %v, want the session's", reqId, querier)
	}
}

// fakeTx is a transaction that's never used, only compared
type fakeTx struct{ pgx.Tx }
