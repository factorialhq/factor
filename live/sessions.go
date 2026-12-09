package live

import (
	"log"
	"slices"
	"sync"
	"time"
)

// Sessions tracks the login session behind each open live stream, so one lookup per interval re-checks all of them
// instead of one per viewer (see Loop). A stream on a session that's gone ends: its page reconnects, fails
// authentication and is sent to log in.
type Sessions struct {
	// closed when the server starts shutting down, see Config.Stopping
	stopping <-chan struct{}
	mu       sync.Mutex
	// session key -> end signal of each stream open on it
	ends map[string]map[chan struct{}]struct{}
}

func newSessions(stopping <-chan struct{}) *Sessions {
	return &Sessions{stopping: stopping, ends: make(map[string]map[chan struct{}]struct{})}
}

// add registers a stream on key. The channel closes once the session is gone, the func drops the stream.
func (l *Sessions) add(key string) (<-chan struct{}, func()) {
	end := make(chan struct{})
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ends[key] == nil {
		l.ends[key] = make(map[chan struct{}]struct{})
	}
	l.ends[key][end] = struct{}{}
	return end, func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		// already gone if end closed it
		if streams, ok := l.ends[key]; ok {
			delete(streams, end)
			if len(streams) == 0 {
				delete(l.ends, key)
			}
		}
	}
}

// open are the sessions with a stream open
func (l *Sessions) open() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	keys := make([]string, 0, len(l.ends))
	for key := range l.ends {
		keys = append(keys, key)
	}
	return keys
}

// end closes every stream open on keys, a logout's say
func (l *Sessions) end(keys []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, key := range keys {
		for end := range l.ends[key] {
			close(end)
		}
		delete(l.ends, key)
	}
}

// reauth ends the streams whose session no longer authenticates. validKeys returns which keys still do. A failed
// lookup (a database blip) ends nothing, or every live viewer would be sent to log in at once.
func (l *Sessions) reauth(validKeys func([]string) ([]string, error)) {
	keys := l.open()
	if len(keys) == 0 {
		return
	}
	valid, err := validKeys(keys)
	if err != nil {
		log.Printf("live sessions reauth failed, streams kept: %v", err)
		return
	}
	stillValid := make(map[string]bool, len(valid))
	for _, key := range valid {
		stillValid[key] = true
	}
	// only keys from this snapshot: a stream added since was just authenticated on connect
	l.end(slices.DeleteFunc(keys, func(key string) bool { return stillValid[key] }))
}

// Loop re-checks the open streams' sessions every interval (see reauth), for good. validKeys may keep the sessions it
// finds alive, sliding their expiry while their pages are open.
func (l *Sessions) Loop(interval time.Duration, validKeys func([]string) ([]string, error)) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-l.stopping:
			return
		case <-ticker.C:
		}
		// a panic (in validKeys, say) skips the check, not every check after it
		if err := guard(func() { l.reauth(validKeys) }); err != nil {
			log.Printf("live sessions reauth failed, streams kept: %v\n%s", err, err.(*batchPanic).stack)
		}
	}
}
