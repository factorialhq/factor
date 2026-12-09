package request

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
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
