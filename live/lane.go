package live

import (
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/factorialhq/factor/sse"

	"github.com/jackc/pgx/v5/pgxpool"
)

/*
The fast lane carries a small patch to exactly the live pages showing something, right after the write that changed it
commits, with no page render. It's how a part's changes reach a live page between ticks: a page's tick renders a part
only when its generation moves (see Parts), and sends it empty otherwise.

  - A fast message goes to a key naming what it updates, like a table's rows ("table:<id>"). Keys mean nothing here.
  - The live loop knows which keys each topic's page shows from what it read (see Page.Parts and PresenceKeyer), and
    tracks them here as it renders. A publisher finds the topics of a key without a query.
  - Each live connection has a short queue beside its tick notifications, written by its own goroutine only (see
    streamTopic). A queued message is replaced by a newer one with the same coalesce key (a cell's latest value wins).
    A connection too slow to keep up is closed: its page reconnects and catches up as a viewer joining does (see
    refreshJoinedParts).
  - A tick frame rendering a part read it at some point, and a message published after may already have been
    written: the frame would take it back. So the lane keeps each key's latest messages for FAST_REPLAY_WINDOW, at most
    FAST_REPLAY_MAX_PER_KEY, and a connection writes those published after the part was read again after the frame
    (see replay). A message published before was for a write committed before, which the part has.

One process serves the pages of a database, so the fast lane is in memory.
*/

// FAST_QUEUE_SIZE is the most messages a live connection holds waiting to be written. More is a connection that can't
// keep up, which is closed for its page to reconnect.
const FAST_QUEUE_SIZE = 64

// FAST_REPLAY_WINDOW is how long the lane keeps a key's latest messages for a tick frame to replay, well past the time
// from a tick's read of a part to a connection writing its frame
const FAST_REPLAY_WINDOW = 10 * time.Second

// FAST_REPLAY_MAX_PER_KEY is the most messages the lane keeps of a key for replay, which bounds its memory: a key's
// messages published past it are refreshed instead, its part rendered again on the next tick (see keep)
const FAST_REPLAY_MAX_PER_KEY = 256

// FastMessage is a patch for whatever shows Key, see NewFastPatch.
type FastMessage struct {
	Key string
	// a message of Key still queued or kept for replay with the same coalesce key is replaced by this one
	Coalesce string
	frame    []byte
	// when it was published, see replay
	at time.Time
}

/*
NewFastPatch is a message patching the element selector finds with html, as mode says (outer, append...). A page that
has no such element ignores it, so a selector must find nothing rather than the wrong element on a page that's behind.
*/
func NewFastPatch(key string, coalesce string, selector string, mode string, html string) FastMessage {
	return FastMessage{Key: key, Coalesce: coalesce, frame: sse.PatchElementsHTML(selector, mode, html)}
}

// FastLane is the index from keys to the topics showing them, see the comment above.
type FastLane struct {
	mu   sync.Mutex
	keys map[string]map[*topic]struct{}
	// each topic's keys, to drop when it shows them no more
	topics map[*topic]map[string]struct{}
	// each shown key's latest messages by coalesce key, see replay
	recent map[string]map[string]FastMessage
	// renders a key's part again on the next tick, when the replay of its messages can't be kept (see keep): its
	// Server's Parts.Refresh
	refresh func(key string)
	// the database a publisher reads what it sends from, once a Server is made on the lane (see Pool)
	pool atomic.Pointer[pgxpool.Pool]
	now  func() time.Time
	// a *sync.Mutex per key its publishers take turns on, see PublishLock
	publishing sync.Map
	// each page's presence by its tab, see presence.go
	tabs map[string]*tabPresence
	// runs f after d, see leaveTab
	later func(d time.Duration, f func())
}

// NewFastLane is a lane for a Server (see Config.Lane), which sets what it publishes from: the pool, and the parts it
// refreshes (see keep)
func NewFastLane() *FastLane {
	return &FastLane{keys: map[string]map[*topic]struct{}{}, topics: map[*topic]map[string]struct{}{},
		recent: map[string]map[string]FastMessage{}, refresh: func(string) {}, now: time.Now, tabs: map[string]*tabPresence{},
		later: func(d time.Duration, f func()) { time.AfterFunc(d, f) }}
}

/*
Pool is the database a publisher reads what it sends from after its write committed, outside the write's transaction.
Nil until a Server is made on the lane, which a key needs to have topics: a key with none sends nothing, so has nothing
to read.
*/
func (l *FastLane) Pool() *pgxpool.Pool {
	return l.pool.Load()
}

/*
PublishLock is the key's publishers' turn. A publisher reads what it sends after its write committed, and holds it from
the read through Publish, so publishes go out in the order they read: the last one read after every write before it
committed, and leaves the latest value. Unordered, one that read before a later write could publish after it, and
leave its older value on every page. One per key a write published.
*/
func (l *FastLane) PublishLock(key string) *sync.Mutex {
	lock, _ := l.publishing.LoadOrStore(key, &sync.Mutex{})
	return lock.(*sync.Mutex)
}

/*
track records the keys a topic's page shows, replacing what it showed before, and sends its pages the presence on the
keys it shows now (see presenceShownBy). A topic gone (see forget) isn't tracked again.
*/
func (l *FastLane) track(t *topic, keys []string) {
	queued := map[*subscriber][]FastMessage{}
	defer pushQueued(queued)
	l.mu.Lock()
	defer l.mu.Unlock()
	if t.gone {
		return
	}
	had := l.topics[t]
	if len(keys) == 0 && len(had) == 0 {
		return
	}
	for key := range had {
		if !slices.Contains(keys, key) {
			l.untrack(t, key)
		}
	}
	shows := make(map[string]struct{}, len(keys))
	added := []string{}
	for _, key := range keys {
		shows[key] = struct{}{}
		topics := l.keys[key]
		if topics == nil {
			topics = map[*topic]struct{}{}
			l.keys[key] = topics
		}
		if _, ok := topics[t]; !ok {
			added = append(added, key)
		}
		topics[t] = struct{}{}
	}
	if len(shows) == 0 {
		delete(l.topics, t)
	} else {
		l.topics[t] = shows
	}
	for _, key := range added {
		l.presenceShownBy(queued, t, key)
	}
}

func (l *FastLane) untrack(t *topic, key string) {
	topics := l.keys[key]
	if topics == nil {
		return
	}
	delete(topics, t)
	if len(topics) == 0 {
		delete(l.keys, key)
		delete(l.recent, key)
	}
}

// forget drops a topic its last viewer left, for good: a tick still rendering it can't track it again
func (l *FastLane) forget(t *topic) {
	l.mu.Lock()
	defer l.mu.Unlock()
	t.gone = true
	for key := range l.topics[t] {
		l.untrack(t, key)
	}
	delete(l.topics, t)
}

// Publish queues the messages on every connection of the topics showing their keys. Call it once the change committed
// (see pgtx.AfterCommit): a message for a change rolled back would show what never happened.
func (l *FastLane) Publish(messages ...FastMessage) {
	var subscribers []*subscriber
	queued := map[*subscriber][]FastMessage{}
	func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		now := l.now()
		for _, m := range messages {
			topics := l.keys[m.Key]
			if topics == nil {
				continue
			}
			m.at = now
			l.keep(m)
			for t := range topics {
				t.clients.RLock()
				for sub := range t.clients.subscribers {
					if _, ok := queued[sub]; !ok {
						subscribers = append(subscribers, sub)
					}
					queued[sub] = append(queued[sub], m)
				}
				t.clients.RUnlock()
			}
		}
	}()
	for _, sub := range subscribers {
		if sub.fast.push(queued[sub]...) {
			sub.kick()
		}
	}
}

/*
keep holds a published message for replay, dropping the key's messages older than FAST_REPLAY_WINDOW. Past
FAST_REPLAY_MAX_PER_KEY it drops them all and refreshes the key's part instead: a frame whose part was read before may
take a dropped message back, until the next tick's frame renders the part again.
*/
func (l *FastLane) keep(m FastMessage) {
	kept := l.recent[m.Key]
	if kept == nil {
		kept = map[string]FastMessage{}
		l.recent[m.Key] = kept
	}
	for coalesce, old := range kept {
		if m.at.Sub(old.at) > FAST_REPLAY_WINDOW {
			delete(kept, coalesce)
		}
	}
	if m.Coalesce == "" {
		return
	}
	if _, ok := kept[m.Coalesce]; !ok && len(kept) >= FAST_REPLAY_MAX_PER_KEY {
		clear(kept)
		l.refresh(m.Key)
	}
	kept[m.Coalesce] = m
}

/*
replay is the key's messages published after since, oldest first: a frame whose part was read at since would take
them back, so a connection writes them again after it. Writing one again patches in what it already showed.
*/
func (l *FastLane) replay(key string, since time.Time) []FastMessage {
	l.mu.Lock()
	defer l.mu.Unlock()
	messages := []FastMessage{}
	for _, m := range l.recent[key] {
		if m.at.After(since) {
			messages = append(messages, m)
		}
	}
	slices.SortFunc(messages, func(a, b FastMessage) int { return a.at.Compare(b.at) })
	return messages
}

// fastQueue is a connection's messages waiting to be written, see the comment above
type fastQueue struct {
	mu       sync.Mutex
	messages []FastMessage
	// it fell behind: it takes no more messages, and its connection closes
	overflowed bool
	// signalled when messages are queued, read by the connection's goroutine
	ready chan struct{}
}

func newFastQueue() *fastQueue {
	return &fastQueue{ready: make(chan struct{}, 1)}
}

// push queues the messages, saying whether the queue overflowed: a connection that can't keep up, whose queue is then
// emptied for good (see subscriber.kick)
func (q *fastQueue) push(messages ...FastMessage) (overflowed bool) {
	q.mu.Lock()
	for _, m := range messages {
		if i := q.queuedAt(m); i >= 0 {
			q.messages[i] = m
			continue
		}
		if q.overflowed || len(q.messages) >= FAST_QUEUE_SIZE {
			q.overflowed = true
			q.messages = nil
			break
		}
		q.messages = append(q.messages, m)
	}
	overflowed = q.overflowed
	q.mu.Unlock()
	select {
	case q.ready <- struct{}{}:
	default:
	}
	return overflowed
}

// where a message the new one replaces is queued, -1 when none is
func (q *fastQueue) queuedAt(m FastMessage) int {
	if m.Coalesce == "" {
		return -1
	}
	for i, queued := range q.messages {
		if queued.Key == m.Key && queued.Coalesce == m.Coalesce {
			return i
		}
	}
	return -1
}

func (q *fastQueue) take() []FastMessage {
	q.mu.Lock()
	defer q.mu.Unlock()
	taken := q.messages
	q.messages = nil
	return taken
}
