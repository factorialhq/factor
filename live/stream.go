package live

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/factorialhq/factor/sse"

	"github.com/jackc/pgx/v5"
	"maragu.dev/gomponents"
)

// Page is one kind of live page, see Handle
type Page[ID comparable, T any, V Viewer] struct {
	// Name names the page's loop, one per server: in its failures' log lines, its tick stats and its trace origin
	Name string
	/*
		ParseID reads the topic's id from the request's URL, only ever its URL: its error answers 204 (see Reject),
		which stops the page from ever reconnecting, so it must not do I/O whose passing failure would end live updates
		for good.
	*/
	ParseID func(r *http.Request) (ID, error)
	/*
		Load reads the data of every topic in a batch, in one go: it runs each tick for every open page, so a query
		per id multiplies by pages times ticks. It runs in a savepoint with a statement timeout of 500ms
		(BATCH_STATEMENT_TIMEOUT), and a panic or an error only leaves its batch's pages as they were. An id with no data
		(gone since) keeps its pages as they are.
	*/
	Load func(ctx context.Context, tx pgx.Tx, ids []ID) []T
	// ID is the topic data is for
	ID func(T) ID
	// Render draws a topic's frame for its viewers, sorted by name: the patch its pages take
	Render func(data T, viewers []V) gomponents.Node
	// Hash is what a topic's data changes with, Hash when nil. Its frame is rendered again only when it changed.
	Hash func(T) (uint64, error)
	// optional: ids with the same key are loaded in one batch, so a key may stand for an argument they share
	BatchKey func(ID) string
	// optional, needs Config.Parts: the parts the data shows, by key at their generation. Load then leaves them out
	// (see Parts).
	Parts func(T) map[string]any
	// WithParts is the data with the parts read, the ones whose key is in read.Gens
	WithParts func(data T, read PartsRead) T
}

/*
Handle serves a live page's connection: who's viewing (Config.Authenticate), the topic it's for (Page.ParseID), then
its frames and fast messages until it disconnects, its session ends or the server stops. It starts the page's loop,
which runs for the life of the process: make one per kind of page, at startup.
*/
func Handle[ID comparable, T any, V Viewer](srv *Server[V], page Page[ID, T, V]) http.HandlerFunc {
	srv.claimName(page.Name)
	if page.Hash == nil {
		page.Hash = Hash[T]
	}
	if page.Parts != nil && (srv.cfg.Parts == nil || page.WithParts == nil) {
		panic("live: a Page with Parts needs WithParts, and a server with Config.Parts")
	}
	subs := newSubscriptions[ID](srv.lane)
	go recoverLoop(func() { tickLoop(srv, subs, page) })

	return func(w http.ResponseWriter, r *http.Request) {
		viewer, sessionKey, err := recoverAuthenticate(w, func() (V, string, error) { return srv.cfg.Authenticate(w, r) })
		if err != nil {
			return
		}

		id, err := page.ParseID(r)
		if err != nil {
			log.Println("live page connection rejected, told to stop retrying:", err)
			// Datastar never retries a 204, and the live badge falls back to offline
			Reject(w)
			return
		}

		stream, err := sse.NewWriter(w)
		if err != nil {
			// a server that can't stream (a middleware's writer without Flush, say): retrying can't fix it
			log.Println("live page connection rejected, can't stream:", err)
			Reject(w)
			return
		}

		sub, unsubscribe := subscribe(subs, id, viewer, renderedAt(r))
		defer unsubscribe()
		srv.lane.joinTab(sub, tabOf(r), viewer.LiveViewer())

		var sessionEnded <-chan struct{}
		if sessionKey != "" {
			var removeSession func()
			sessionEnded, removeSession = srv.sessions.add(sessionKey)
			defer removeSession()
		}

		streamTopic(r.Context(), stream, sub, srv.lane, srv.cfg.Parts, func() *snapshot { return readTopic(subs, id) }, sessionEnded, srv.cfg.Stopping)
	}
}

/*
streamTopic writes a topic's patches to one viewer until they disconnect or their session ends: its tick frames and its
fast messages, and after a frame carrying a part the messages it may have taken back (see FastLane.replay). It's the
connection's only writer. A nil sessionEnded never ends the stream, a connection that fell behind its fast messages
ends (see subscriber.kick).

A frame sends a part empty unless its generation moved, which a page keeps only when it's named the same: a part named
otherwise would be replaced by nothing. So it keeps the generation of the parts its page has, unknown for a page just
joined, and holds off a frame that would empty them: the topic's next tick renders every part for it instead (see
topic.needsFrame). That's a page joining, or one that missed the frame carrying its part while it was writing another.
*/
func streamTopic(ctx context.Context, stream *sse.Writer, sub *subscriber, lane *FastLane, parts Parts, readSnapshot func() *snapshot, sessionEnded, stopping <-chan struct{}) {
	heartbeat := time.NewTicker(sse.HeartbeatInterval)
	defer heartbeat.Stop()
	// the generation of each part the page shows, see above
	shown := map[string]any{}

	for {
		select {
		case <-sessionEnded:
			// the client reconnects, fails auth on connect and is sent to log in
			return
		case <-sub.kicked:
			return
		case <-sub.ch:
			snap := readSnapshot()
			if snap == nil || frameBehind(parts, snap) {
				continue
			}
			if olderThanPage(snap, sub.rendered) || partsBehind(snap, shown) {
				sub.topic.needsFrame.Store(true)
				continue
			}
			if err := patchElements(stream, snap.sseFrame); err != nil {
				return
			}
			for _, key := range snap.partsOf {
				shown[key] = snap.parts[key]
			}
			if err := writeFastMessages(stream, replayed(lane, snap)); err != nil {
				return
			}
			// a patch is traffic, no need to ping on top of it
			heartbeat.Reset(sse.HeartbeatInterval)
		case <-sub.fast.ready:
			messages := sub.fast.take()
			if err := writeFastMessages(stream, messages); err != nil {
				return
			}
			if len(messages) > 0 {
				heartbeat.Reset(sse.HeartbeatInterval)
			}
		case <-heartbeat.C:
			if err := stream.Heartbeat(); err != nil {
				return
			}
		case <-ctx.Done():
			return
		case <-stopping: // the server is shutting down; the page reconnects to the next process
			return
		}
	}
}

/*
frameBehind says whether the frame shows a part older than what's committed (see Parts.Behind). It was read before a
write committed whose result the writer's page may already have: on a separate response, so it can land before the
frame, which would then take the write back. It's left out: the topic's next tick reads the part anew and renders the
frame again.
*/
func frameBehind(parts Parts, snap *snapshot) bool {
	if parts == nil {
		return false
	}
	for key, gen := range snap.parts {
		if parts.Behind(key, gen) {
			return true
		}
	}
	return false
}

/*
olderThanPage says whether the frame's tick began reading before the page did, so it may take the page back: a page
loaded right after a write joins a topic whose frame was read before the write. Both pages of a reload are on the topic
while the old one's connection closes, so the frame is there to send. The rendered time is whole milliseconds, so a
frame read within that millisecond counts as older too. The connection skips it and the topic's next tick renders one
anew (see topic.needsFrame): the page's viewers list comes only from a frame.
*/
func olderThanPage(snap *snapshot, rendered time.Time) bool {
	return !rendered.IsZero() && snap.readAt.Before(rendered.Add(time.Millisecond))
}

// partsBehind says whether the frame would empty a part the page has: one it sends empty, named otherwise than the
// page's, see streamTopic
func partsBehind(snap *snapshot, shown map[string]any) bool {
	for key, gen := range snap.parts {
		if !slices.Contains(snap.partsOf, key) && shown[key] != gen {
			return true
		}
	}
	return false
}

// the fast messages the frame may have taken back, see FastLane.replay
func replayed(lane *FastLane, snap *snapshot) []FastMessage {
	messages := []FastMessage{}
	for _, key := range snap.partsOf {
		messages = append(messages, lane.replay(key, snap.partsReadAt)...)
	}
	return messages
}

func writeFastMessages(stream *sse.Writer, messages []FastMessage) error {
	if len(messages) == 0 {
		return nil
	}
	for _, m := range messages {
		if err := stream.Write(m.frame); err != nil {
			return err
		}
	}
	stream.Flush()
	return nil
}

func patchElements(stream *sse.Writer, frame []byte) error {
	if len(frame) == 0 {
		return nil
	}
	if err := stream.Write(frame); err != nil {
		return err
	}
	stream.Flush()
	return nil
}

// renderedAt is when the connecting page read what it shows (RenderedHeader), a zero time when it doesn't say or says
// a time to come: every frame would be older than that page, so its topic would render one every tick for it
func renderedAt(r *http.Request) time.Time {
	ms, err := strconv.ParseInt(r.Header.Get(RenderedHeader), 10, 64)
	if err != nil || ms <= 0 {
		return time.Time{}
	}
	rendered := time.UnixMilli(ms)
	if rendered.After(time.Now()) {
		return time.Time{}
	}
	return rendered
}

// authFailureLogInterval spaces out logs of failed authentication: during a database outage every open live page
// reconnects each second, and a stack per attempt would bury everything else in the log
const authFailureLogInterval = 10 * time.Second

var authFailures struct {
	sync.Mutex
	lastLogged time.Time
	suppressed int
}

func logAuthFailure(err error, now time.Time) {
	authFailures.Lock()
	defer authFailures.Unlock()
	if now.Sub(authFailures.lastLogged) < authFailureLogInterval {
		authFailures.suppressed++
		return
	}
	log.Printf("live page authentication failed, client told to retry (%d similar suppressed): %v", authFailures.suppressed, err)
	authFailures.lastLogged = now
	authFailures.suppressed = 0
}

// recoverAuthenticate runs a connection's Authenticate. A failed lookup (a database blip) would otherwise be a net/http
// panic with a full stack on every reconnect: it answers 503 instead, which Datastar retries, so the page rides out the
// outage.
func recoverAuthenticate[V Viewer](w http.ResponseWriter, auth func() (V, string, error)) (viewer V, sessionKey string, err error) {
	defer func() {
		if rvr := recover(); rvr != nil {
			if rvr == http.ErrAbortHandler {
				panic(rvr)
			}
			if e, ok := rvr.(error); ok {
				err = e
			} else {
				err = fmt.Errorf("%v", rvr)
			}
			logAuthFailure(err, time.Now())
			w.WriteHeader(http.StatusServiceUnavailable)
			var zero V
			viewer, sessionKey = zero, ""
		}
	}()
	return auth()
}
