package seed

import (
	"container/heap"
	"time"
)

// Timeline runs actions in simulated time order, ties in the order they were queued. Actions can queue more actions
// (a job queues its next step when the current one finishes), so work happening at the same time interleaves.
type Timeline struct {
	queue eventQueue
	seq   int
}

type event struct {
	at  time.Time
	seq int
	fn  func()
}

type eventQueue []event

func (q eventQueue) Len() int { return len(q) }
func (q eventQueue) Less(i, j int) bool {
	if !q[i].at.Equal(q[j].at) {
		return q[i].at.Before(q[j].at)
	}
	return q[i].seq < q[j].seq
}
func (q eventQueue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }
func (q *eventQueue) Push(x any)   { *q = append(*q, x.(event)) }
func (q *eventQueue) Pop() any {
	old := *q
	item := old[len(old)-1]
	*q = old[:len(old)-1]
	return item
}

// At queues fn to run at t
func (tl *Timeline) At(t time.Time, fn func()) {
	tl.seq++
	heap.Push(&tl.queue, event{at: t, seq: tl.seq, fn: fn})
}

// Len is how many actions are queued
func (tl *Timeline) Len() int { return tl.queue.Len() }

// Run runs the timeline to its end, moving clock to each action's time first. after, when not nil, runs behind every
// action, still at the action's time, for what the app does at the end of a write.
func (tl *Timeline) Run(clock *Clock, after func()) error {
	for tl.queue.Len() > 0 {
		e := heap.Pop(&tl.queue).(event)
		if err := clock.Set(e.at); err != nil {
			return err
		}
		e.fn()
		if after != nil {
			after()
		}
	}
	return nil
}
