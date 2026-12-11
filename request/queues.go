package request

// Queue is a list of what a write's work queued for its FinishHooks, or kept for whoever ran the write (logs, side
// effects). The nil Queue is a session queuing nothing there: it reads as empty, and Push panics.
type Queue[T any] struct{ items []T }

// Push adds items to q
func (q *Queue[T]) Push(items ...T) {
	if q == nil {
		panic("pushed to a queue the session doesn't have; sessions get their queues from NewQueues")
	}
	q.items = append(q.items, items...)
}

// Len is how many items q holds
func (q *Queue[T]) Len() int {
	if q == nil {
		return 0
	}
	return len(q.items)
}

// Items are q's items, in the order they were pushed. Changing one changes it in q.
func (q *Queue[T]) Items() []T {
	if q == nil {
		return nil
	}
	return q.items
}

// Take empties q and returns what it held
func (q *Queue[T]) Take() []T {
	if q == nil {
		return nil
	}
	items := q.items
	q.items = nil
	return items
}

/*
Queues is a session's handle to its queues, one per QueueKey: copies of a session share them, so whatever copy queues
work, the write runs it. A copy that needs one of its own (a script whose logs are kept apart) swaps it in with
QueueKey.Swap, which leaves the other copies' handle as it was.
*/
type Queues struct {
	byKey map[any]any
	// shared by every handle Swap makes from the same NewQueues
	from *queuedFrom
}

type queuedFrom struct{ session any }

// QueueKey names one Queue of T in Queues. Declare each once, as a package variable.
type QueueKey[T any] struct{ name string }

// NewQueueKey names a queue. The name is only for reading.
func NewQueueKey[T any](name string) *QueueKey[T] { return &QueueKey[T]{name: name} }

func (k *QueueKey[T]) String() string { return k.name }

// queueKey is any QueueKey
type queueKey interface{ newQueue() any }

func (k *QueueKey[T]) newQueue() any { return &Queue[T]{} }

// NewQueues makes a handle with an empty Queue for each key. A session's queues are all made up front, so copies
// that swap one still share the rest.
func NewQueues(keys ...queueKey) *Queues {
	qs := &Queues{byKey: make(map[any]any, len(keys)), from: &queuedFrom{}}
	for _, key := range keys {
		qs.byKey[key] = key.newQueue()
	}
	return qs
}

// In is k's Queue in qs, nil when qs is nil or has none
func (k *QueueKey[T]) In(qs *Queues) *Queue[T] {
	if qs == nil {
		return nil
	}
	q, _ := qs.byKey[k].(*Queue[T])
	return q
}

// Swap returns a copy of qs with q as k's Queue, nil for none; it shares qs's other queues. qs itself is unchanged.
func (k *QueueKey[T]) Swap(qs *Queues, q *Queue[T]) *Queues {
	swapped := &Queues{byKey: make(map[any]any, 1), from: &queuedFrom{}}
	if qs != nil {
		swapped.from = qs.from
		for key, queue := range qs.byKey {
			swapped.byKey[key] = queue
		}
	}
	if q == nil {
		delete(swapped.byKey, k)
	} else {
		swapped.byKey[k] = q
	}
	return swapped
}

// QueuedFrom records session as the one work for qs's FinishHooks was last queued from, see LastQueuedFrom. Every
// handle Swap made from the same NewQueues shares it. A nil qs records nothing.
func (qs *Queues) QueuedFrom(session any) {
	if qs != nil && qs.from != nil {
		qs.from.session = session
	}
}

// LastQueuedFrom is the session work was last queued from (QueuedFrom), ok false when none was or it isn't an S: whom
// a write that never said whom it finishes as finishes as.
func LastQueuedFrom[S any](qs *Queues) (session S, ok bool) {
	if qs == nil || qs.from == nil {
		return session, false
	}
	session, ok = qs.from.session.(S)
	return session, ok
}
