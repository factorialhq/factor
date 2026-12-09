package live

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
)

type snapshot struct {
	// when the tick that rendered it began reading, see olderThanPage
	readAt        time.Time
	hash          uint64
	liveUsersHash uint64
	sseFrame      []byte
	// the parts the frame shows, at the generation they're named by (see Parts)
	parts map[string]any
	// the parts the frame carries, read at partsReadAt: a connection writes the fast messages published since again
	// after the frame (see FastLane.replay). The others it sends empty, see streamTopic.
	partsOf     []string
	partsReadAt time.Time
}

// subscriber is one live connection to a topic
type subscriber struct {
	topic *topic
	// told when the topic's snapshot changed
	ch chan bool
	// fast messages waiting to be written, see lane.go
	fast *fastQueue
	// closed when the connection fell behind its fast messages, which ends it for its page to reconnect
	kicked   chan struct{}
	kickOnce sync.Once
	// when its page read what it shows, a zero time when unknown, see olderThanPage
	rendered time.Time
	// its page's presence, nil when it didn't name its tab (guarded by the FastLane's lock, see presence.go)
	presence *tabPresence
}

func (s *subscriber) kick() {
	s.kickOnce.Do(func() { close(s.kicked) })
}

type clients struct {
	sync.RWMutex
	subscribers map[*subscriber]Viewer
}

type topic struct {
	snapshot atomic.Pointer[snapshot]
	clients  clients
	// its last viewer left, so the fast lane tracks it no more (guarded by the FastLane's lock)
	gone bool
	// when the oldest page of the viewers joined since the last tick read what it shows, in unix nanoseconds, 0 when
	// none joined (see refreshJoinedParts)
	joinedSince atomic.Int64
	// a connection skipped the snapshot (see streamTopic), so the next tick renders one with every part the topic
	// shows, even when nothing changed: the page's viewers list comes only from a frame
	needsFrame atomic.Bool
}

// joined notes a viewer joining whose page read what it shows at rendered, a zero time when unknown
func (t *topic) joined(rendered time.Time) {
	since := int64(1)
	if !rendered.IsZero() {
		since = max(rendered.UnixNano(), 1)
	}
	for {
		old := t.joinedSince.Load()
		if old != 0 && old <= since || t.joinedSince.CompareAndSwap(old, since) {
			return
		}
	}
}

type subscriptions[ID comparable] struct {
	m map[ID]*topic
	sync.RWMutex
	lane *FastLane
}

func newSubscriptions[ID comparable](lane *FastLane) *subscriptions[ID] {
	return &subscriptions[ID]{m: make(map[ID]*topic), lane: lane}
}

func newTopic() *topic {
	return &topic{clients: clients{subscribers: make(map[*subscriber]Viewer)}}
}

func (t *topic) notifyAllClients() {
	var channels []chan bool
	func() {
		t.clients.RLock()
		defer t.clients.RUnlock()
		channels = make([]chan bool, 0, len(t.clients.subscribers))
		for sub := range t.clients.subscribers {
			channels = append(channels, sub.ch)
		}
	}()
	for _, ch := range channels {
		select {
		case ch <- true:
		default:
		}
	}
}

func (t *topic) subscriberCount() int {
	t.clients.RLock()
	defer t.clients.RUnlock()
	return len(t.clients.subscribers)
}

// subscribe adds a viewer whose page read what it shows at rendered, see topic.joined
func subscribe[ID comparable](s *subscriptions[ID], id ID, viewer Viewer, rendered time.Time) (*subscriber, func()) {
	ch := make(chan bool, 1)
	sub := &subscriber{ch: ch, fast: newFastQueue(), kicked: make(chan struct{}), rendered: rendered}

	s.Lock()
	defer s.Unlock()

	t, ok := s.m[id]
	if !ok {
		t = newTopic()
		s.m[id] = t
	} else {
		// the topic has a frame already: the connection writes it
		ch <- true
	}
	sub.topic = t
	t.joined(rendered)

	t.clients.Lock()
	defer t.clients.Unlock()
	t.clients.subscribers[sub] = viewer

	var once sync.Once
	return sub, func() {
		once.Do(func() {
			unsubscribe(s, id, sub)
		})
	}
}

func unsubscribe[ID comparable](s *subscriptions[ID], id ID, sub *subscriber) {
	s.Lock()
	defer s.Unlock()

	t := s.m[id]
	if t == nil {
		return
	}

	t.clients.Lock()
	delete(t.clients.subscribers, sub)
	empty := len(t.clients.subscribers) == 0
	t.clients.Unlock()

	if empty {
		delete(s.m, id)
		// after the topic's lock is let go: Publish takes the fast lane's lock, then a topic's
		s.lane.forget(t)
	}
	s.lane.leaveTab(sub)
}

func readSubscriptions[ID comparable](s *subscriptions[ID]) map[ID]*topic {
	result := make(map[ID]*topic, 0)
	s.RLock()
	defer s.RUnlock()
	maps.Copy(result, s.m)
	return result
}

// readTopic is the topic's snapshot, only safe for reading, never write to it
func readTopic[ID comparable](s *subscriptions[ID], id ID) *snapshot {
	s.RLock()
	defer s.RUnlock()
	t := s.m[id]
	if t == nil {
		return nil
	}
	return t.snapshot.Load()
}

func viewersKey[ID comparable](id ID) any {
	if keyer, ok := any(id).(ViewersKeyer); ok {
		return keyer.LiveViewersKey()
	}
	return id
}

// readViewersByTopic gives every topic the viewers of all topics sharing its key, see ViewersKeyer
func readViewersByTopic[V Viewer, ID comparable](topics map[ID]*topic) map[ID][]V {
	grouped := make(map[any][]*topic, len(topics))
	for id, t := range topics {
		key := viewersKey(id)
		grouped[key] = append(grouped[key], t)
	}
	byKey := make(map[any][]V, len(grouped))
	for key, group := range grouped {
		byKey[key] = readViewers[V](group...)
	}
	result := make(map[ID][]V, len(topics))
	for id := range topics {
		result[id] = byKey[viewersKey(id)]
	}
	return result
}

// readViewers is the topics' viewers, each once, by name
func readViewers[V Viewer](topics ...*topic) []V {
	byId := make(map[uuid.UUID]V)
	for _, t := range topics {
		func() {
			t.clients.RLock()
			defer t.clients.RUnlock()
			for _, viewer := range t.clients.subscribers {
				byId[viewer.LiveViewer().ID] = viewer.(V)
			}
		}()
	}
	viewers := slices.Collect(maps.Values(byId))
	slices.SortFunc(viewers, func(a, b V) int {
		x, y := a.LiveViewer(), b.LiveViewer()
		if c := cmp.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name)); c != 0 {
			return c
		}
		if c := cmp.Compare(strings.ToLower(x.Email), strings.ToLower(y.Email)); c != 0 {
			return c
		}
		return cmp.Compare(x.ID.String(), y.ID.String())
	})
	return viewers
}

func countSubscribers[ID comparable](topics map[ID]*topic) int {
	n := 0
	for _, t := range topics {
		n += t.subscriberCount()
	}
	return n
}
