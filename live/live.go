/*
Package live keeps server-rendered pages live over SSE (Datastar's patch-elements), with no client state to sync.

  - A live page connects to a handler made by Handle, which subscribes it to a topic: what it shows, by an id parsed
    from its URL. Viewers of one id share a topic.
  - Every TickInterval a loop per handler reads every topic's data in one transaction, a batch per BatchKey, hashes it,
    and renders again only the topics whose data or viewers changed. A frame is rendered once per topic and written to
    each of its connections. There is no LISTEN/NOTIFY to set up: a write anywhere shows within a tick.
  - The fast lane (FastLane) carries a small patch to exactly the pages showing a key right after the write that changed
    it commits, between ticks and with no page render: a table's cell, say.
  - Parts are heavy pieces of a page, a table's rows, that a tick reads only when their generation moved, and that the
    fast lane patches in between (see Parts).
  - Presence shows where others are on what a page shows, riding the fast lane (see presence.go).
  - Sessions ends the streams of a login session that's gone, re-checking all of them with one lookup per interval.

One process serves the pages of a database (or of a tenant): topics, the fast lane and presence are in memory.
*/
package live

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ViewerInfo is what live pages show of a viewer: in a page's list of who's on it, and on their presence
type ViewerInfo struct {
	ID    uuid.UUID
	Name  string
	Email string
}

// Viewer is the app's user type, as a live page's viewer. A page's render gets its viewers as the app's own type.
type Viewer interface {
	LiveViewer() ViewerInfo
}

// RenderedHeader is when a live page read what it shows, in unix milliseconds, which its live connection sends: a frame
// read before is skipped, it would take the page back (see olderThanPage)
const RenderedHeader = "x-live-rendered"

// TabHeader names the page a live connection is for, see presence.go
const TabHeader = "x-live-tab"

// DefaultTickInterval is how often a handler's loop reads its topics when Config.TickInterval isn't set
const DefaultTickInterval = 2 * time.Second

// Config is a Server's, see New
type Config[V Viewer] struct {
	Pool *pgxpool.Pool
	// how often each handler's loop reads its topics, DefaultTickInterval when 0
	TickInterval time.Duration
	// renders every topic every tick even when nothing changed, to see in development that pages take a patch well
	RenderEveryTick bool
	// closed when the server starts shutting down: every stream ends, its page reconnecting to the next process. Nil
	// never closes.
	Stopping <-chan struct{}
	/*
		Authenticate says who a connecting page's viewer is, and the login session it's on, "" for none (see Sessions).
		An error ends the request: Authenticate has written the response, a redirect to log in say. Write 204 (see
		Reject) for what retrying can't fix, Datastar reconnects on anything else. A panic answers 503, which it
		retries: a database blip doesn't end the page's live updates.
	*/
	Authenticate func(w http.ResponseWriter, r *http.Request) (viewer V, sessionKey string, err error)
	// optional, see Parts
	Parts Parts
	// the fast lane the server's pages are on, a new one when nil. Give one (see NewFastLane) when a publisher must
	// reach it before the server is made. A lane is one server's.
	Lane *FastLane
	// optional: the context each tick runs in, for tracing it. origin names the handler's loop.
	Context func(ctx context.Context, origin string) context.Context
	// logs a line per tick, see Tick
	LogTicks bool
}

// Server is what an app's live pages share: their fast lane, the sessions their streams are on and their loops' stats
type Server[V Viewer] struct {
	cfg      Config[V]
	lane     *FastLane
	sessions *Sessions
	stats    *stats
	// the names of the pages handled, see Page.Name
	names sync.Map
	// done once Config.Stopping closes
	stopping context.Context
}

func New[V Viewer](cfg Config[V]) *Server[V] {
	if cfg.Pool == nil || cfg.Authenticate == nil {
		panic("live: Config needs a Pool and Authenticate")
	}
	if cfg.TickInterval <= 0 {
		cfg.TickInterval = DefaultTickInterval
	}
	lane := cfg.Lane
	if lane == nil {
		lane = NewFastLane()
	}
	if cfg.Parts != nil {
		lane.refresh = cfg.Parts.Refresh
	}
	lane.pool.Store(cfg.Pool)
	stopping := context.Background()
	if cfg.Stopping != nil {
		var stop context.CancelFunc
		stopping, stop = context.WithCancel(stopping)
		go func() {
			<-cfg.Stopping
			stop()
		}()
	}
	return &Server[V]{cfg: cfg, lane: lane, sessions: newSessions(cfg.Stopping), stats: newStats(cfg.LogTicks), stopping: stopping}
}

// claimName refuses a page without a name or with one a page already has: their loops' logs and stats would mix
func (s *Server[V]) claimName(name string) {
	if name == "" {
		panic("live: a Page needs a Name")
	}
	if _, taken := s.names.LoadOrStore(name, true); taken {
		panic("live: two Pages named " + name)
	}
}

// Lane is the fast lane the server's pages are on
func (s *Server[V]) Lane() *FastLane {
	return s.lane
}

// Sessions are the login sessions the server's streams are on, see Sessions.Loop
func (s *Server[V]) Sessions() *Sessions {
	return s.sessions
}

// tickContext is a tick's, cancelled once the server starts shutting down: its pool closes soon after
func (s *Server[V]) tickContext(origin string) context.Context {
	ctx := s.stopping
	if s.cfg.Context != nil {
		ctx = s.cfg.Context(ctx, origin)
	}
	return ctx
}

/*
Parts are heavy pieces of what pages show, like a table's rows, named by a fast lane key. A tick reads a page's data
without them (Load leaves them out), and reads a part only when its generation moved since the frame the topic last
rendered, in one read for the whole tick. A frame renders the others empty, which the page keeps: a part's element must
be named by its generation, so a page keeps what it has only while the generation is the same. Between ticks a part's
changes reach the pages on the fast lane, and a frame whose part was read before a fast message replays it after (see
FastLane).

A generation is any comparable value, the app's own: a version and a nonce, say.
*/
type Parts interface {
	// Read reads the parts' content and their generations, in a repeatable read transaction begun for the read.
	Read(ctx context.Context, tx pgx.Tx, keys []string) (PartsRead, error)
	// Behind says whether a part at gen is older than what's committed: a frame showing it was read before a write
	// committed whose result the page may already have, so it's left out for the next tick's
	Behind(key string, gen any) bool
	// WrittenSince says whether a change of the part committed after since, which a page joining that read the part
	// at since may have missed the fast message of
	WrittenSince(key string, since time.Time) bool
	// Refresh moves the part's generation on, so the next tick of every page showing it reads it again
	Refresh(key string)
}

// PartsRead is what Parts.Read read: the content, which only the app's page data knows, and each part's generation
type PartsRead struct {
	Content any
	// by key, every part read whether it has content or not
	Gens map[string]any
}

// PresenceKeyer is implemented by page data showing what others' presence is on besides its parts, see presence.go
type PresenceKeyer interface {
	LivePresenceKeys() []string
}

// ViewersKeyer is implemented by ids that split one thing across several topics (a list under different filters,
// say), so its viewers are counted across all of them
type ViewersKeyer interface {
	LiveViewersKey() any
}

// Reject answers a connection retrying can't fix: live pages connect with retry:'always', and Datastar retries every
// non-200 response each second forever, except 204 and 3xx
func Reject(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNoContent)
}
