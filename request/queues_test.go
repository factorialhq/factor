package request

import (
	"context"
	"slices"
	"testing"
)

var (
	numbers = NewQueueKey[int]("numbers")
	words   = NewQueueKey[string]("words")
)

func TestQueuesAreSharedBySessionCopies(t *testing.T) {
	s := New[string](context.Background(), nil, numbers, words)
	copied := s
	numbers.In(copied.Queues).Push(1, 2)
	if got := numbers.In(s.Queues).Items(); !slices.Equal(got, []int{1, 2}) {
		t.Fatalf("original sees %v, want what its copy pushed", got)
	}
	if got := numbers.In(s.Queues).Take(); !slices.Equal(got, []int{1, 2}) || numbers.In(copied.Queues).Len() != 0 {
		t.Fatalf("took %v, left %d", got, numbers.In(copied.Queues).Len())
	}
}

func TestSwapGivesOnlyTheCopyItsOwnQueue(t *testing.T) {
	s := New[string](context.Background(), nil, numbers, words)
	copied := s
	own := &Queue[int]{}
	copied.Queues = numbers.Swap(copied.Queues, own)
	numbers.In(copied.Queues).Push(1)
	words.In(copied.Queues).Push("shared")
	if numbers.In(s.Queues).Len() != 0 || own.Len() != 1 {
		t.Fatalf("swapped queue leaked: original %d, copy's own %d", numbers.In(s.Queues).Len(), own.Len())
	}
	if got := words.In(s.Queues).Items(); !slices.Equal(got, []string{"shared"}) {
		t.Fatalf("queues not swapped stopped being shared: %v", got)
	}

	dropped := numbers.Swap(s.Queues, nil)
	if q := numbers.In(dropped); q != nil || q.Len() != 0 || q.Items() != nil {
		t.Fatalf("swapping in nil left %v", q)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("pushing to a queue the session doesn't have didn't panic")
		}
	}()
	numbers.In(dropped).Push(1)
}
