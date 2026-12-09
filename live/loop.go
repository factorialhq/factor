package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log"
	"math/rand/v2"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/factorialhq/factor/pgtx"
	"github.com/factorialhq/factor/sse"

	"github.com/jackc/pgx/v5"
)

// Hash is the default Page.Hash: its JSON's FNV-64a. Data that fails to marshal (a NaN float) is an error, which
// renders the topic every tick rather than never again.
func Hash[T any](v T) (uint64, error) {
	j, err := json.Marshal(v)
	if err != nil {
		return 0, err
	}
	h := fnv.New64a()
	if _, err = h.Write(j); err != nil {
		return 0, err
	}
	return h.Sum64(), nil
}

type dataHash[T any] struct {
	data T
	hash uint64
	// unhashable data (e.g. a NaN float fails to marshal) can't be compared, so it always re-renders
	// rather than sharing hash 0 and never patching again
	unhashable bool
}

// hashTick hashes a tick's rows by id. An unhashable row is logged the first tick it fails, not every tick:
// logged holds the ids already reported, and the returned set replaces it, so a row that hashes again
// or goes away is reported anew if it breaks later.
func hashTick[T any, ID comparable](rows []T, getId func(T) ID, hash func(T) (uint64, error), logged map[ID]bool) (map[ID]dataHash[T], map[ID]bool) {
	stillUnhashable := map[ID]bool{}
	hashes := make(map[ID]dataHash[T], len(rows))
	for _, row := range rows {
		id := getId(row)
		var h uint64
		var err error
		if panicked := guard(func() { h, err = hash(row) }); panicked != nil {
			err = panicked
		}
		if err != nil {
			if !logged[id] {
				log.Printf("live page data for %v can't be hashed, re-rendering it every tick: %v", id, err)
			}
			stillUnhashable[id] = true
		}
		hashes[id] = dataHash[T]{data: row, hash: h, unhashable: err != nil}
	}
	return hashes, stillUnhashable
}

// the parts the page data shows, by key at their generation
func (p Page[ID, T, V]) partsOf(t T) map[string]any {
	if p.Parts == nil {
		return nil
	}
	return p.Parts(t)
}

// the fast lane keys of what a page shows: its parts, and what else presence is on
func liveKeysOf[T any](t T, parts map[string]any) []string {
	keys := make([]string, 0, len(parts)+1)
	for key := range parts {
		keys = append(keys, key)
	}
	if keyer, ok := any(t).(PresenceKeyer); ok {
		keys = append(keys, keyer.LivePresenceKeys()...)
	}
	return keys
}

// the parts a topic's frame must carry: those whose generation moved since its last frame, or every one when a
// connection's page needs them (see streamTopic)
func partsToRead(last *snapshot, parts map[string]any, all bool) []string {
	keys := []string{}
	for key, gen := range parts {
		if all || last == nil || last.parts[key] != gen {
			keys = append(keys, key)
		}
	}
	return keys
}

/*
refreshJoinedParts refreshes the parts of joining viewers' pages that may have changed under them (see Parts.Refresh),
saying whether it refreshed any: a page read its parts at since, and a fast message published before it connected
never reached it. That's a page just loaded, or one reconnecting after missing messages while it was away. The tick's
frame then names the parts anew, replacing the page's. A part with no change since could have had no message to miss,
so the other pages showing it aren't sent it again.
*/
func refreshJoinedParts(parts Parts, shows map[string]any, since time.Time) bool {
	refreshed := false
	for key := range shows {
		if parts.WrittenSince(key, since) {
			parts.Refresh(key)
			refreshed = true
		}
	}
	return refreshed
}

// a topic its tick renders, with what it renders from
type tickRender[T any, V Viewer] struct {
	topic       *topic
	data        T
	hash        uint64
	viewers     []V
	viewersHash uint64
	// the parts the frame carries, see partsToRead
	partsOf  []string
	allParts bool
	// its tick failed, a panic filling in its parts say: it isn't rendered
	err error
}

// PARTS_READ_CHUNK is about how many parts each read of a tick reads, in its own savepoint under the batch statement
// timeout: a read too slow or failing leaves only its pages for the next tick, not every page showing parts
const PARTS_READ_CHUNK = 50

// errPartsUnread marks a render whose parts' read failed: its pages stay as they are, the read is logged
var errPartsUnread = errors.New("its parts weren't read")

/*
readParts fills in the parts the renders carry, in one transaction, and says when it began: a fast message published
after may be missing from them (see FastLane.replay). The parts come with the generation they are at, read in the same
snapshot, which the frame is then labeled with. They're read in chunks of renders, each about PARTS_READ_CHUNK parts: a
chunk's failure marks its renders errPartsUnread, and the first chunk's failure of the tick is returned.
*/
func readParts[ID comparable, T any, V Viewer](ctx context.Context, srv *Server[V], page Page[ID, T, V], renders []tickRender[T, V]) (time.Time, error) {
	// the renders' indexes by chunk, a render's parts in one chunk. In the order of their parts, so a part slow to read
	// holds back the same pages each tick, not different ones.
	order := []int{}
	for i, r := range renders {
		if len(r.partsOf) > 0 {
			slices.Sort(r.partsOf)
			order = append(order, i)
		}
	}
	slices.SortFunc(order, func(a, b int) int { return strings.Compare(renders[a].partsOf[0], renders[b].partsOf[0]) })
	chunks := [][]int{}
	var chunk []int
	chunkParts := 0
	for _, i := range order {
		chunk = append(chunk, i)
		chunkParts += len(renders[i].partsOf)
		if chunkParts >= PARTS_READ_CHUNK {
			chunks = append(chunks, chunk)
			chunk, chunkParts = nil, 0
		}
	}
	if len(chunk) > 0 {
		chunks = append(chunks, chunk)
	}
	readAt := time.Now()
	if len(chunks) == 0 {
		return readAt, nil
	}
	var firstErr error
	_, err := pgtx.Run(ctx, srv.cfg.Pool, false, func(tx pgx.Tx) (struct{}, error) {
		for _, chunk := range chunks {
			keys := []string{}
			for _, i := range chunk {
				keys = append(keys, renders[i].partsOf...)
			}
			read, err := runBatch(ctx, tx, func(ctx context.Context, tx pgx.Tx, keys []string) ([]PartsRead, error) {
				read, err := srv.cfg.Parts.Read(ctx, tx, keys)
				return []PartsRead{read}, err
			}, keys)
			for _, i := range chunk {
				if err != nil {
					renders[i].err = errPartsUnread
					continue
				}
				// only the parts this frame carries, the others keep the generation the page has
				own := PartsRead{Content: read[0].Content, Gens: map[string]any{}}
				for _, key := range renders[i].partsOf {
					if gen, ok := read[0].Gens[key]; ok {
						own.Gens[key] = gen
					}
				}
				renders[i].err = guard(func() { renders[i].data = page.WithParts(renders[i].data, own) })
			}
			if err != nil && firstErr == nil {
				firstErr = err
			}
		}
		return struct{}{}, nil
	}, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		// no transaction to read in (no connection, say): no part was read
		for _, chunk := range chunks {
			for _, i := range chunk {
				renders[i].err = errPartsUnread
			}
		}
		return readAt, err
	}
	return readAt, firstErr
}

func tickLoop[ID comparable, T any, V Viewer](srv *Server[V], subs *subscriptions[ID], page Page[ID, T, V]) {
	// each handler's loop at its own offset in the interval, so the loops don't all take a connection at once
	time.Sleep(rand.N(srv.cfg.TickInterval))
	ticker := time.NewTicker(srv.cfg.TickInterval)
	defer ticker.Stop()

	origin := "live:" + page.Name
	// Handle refuses a page with parts on a server without
	withParts := page.Parts != nil
	// failures, each logged once until it recovers: the tick's read, its batches, the parts read of the pages it
	// renders, and topics whose own work failed (a panic rendering one, say)
	readErrors := newFailureLog(page.Name)
	batchErrors := newFailureLog(page.Name)
	partsErrors := newFailureLog(page.Name)
	topicErrors := newFailureLog(page.Name)
	// ids already logged as unhashable, so a bad row logs once rather than every tick
	unhashableLogged := map[ID]bool{}

	for {
		select {
		case <-srv.cfg.Stopping:
			return
		case <-ticker.C:
		}
		func() {
			topics := readSubscriptions(subs)
			if len(topics) == 0 {
				return
			}
			// each tick its own run, for tracing
			ctx, cancel := context.WithTimeout(srv.tickContext(origin), TICK_TIMEOUT)
			defer cancel()
			batches := make(map[string][]ID)
			for id := range topics {
				batchKey := ""
				if page.BatchKey != nil {
					batchKey = page.BatchKey(id)
				}
				batches[batchKey] = append(batches[batchKey], id)
			}
			readAt := time.Now()
			tick := Tick{At: readAt, Topics: len(topics), Subscribers: countSubscribers(topics), Batches: len(batches)}
			loaded, err := pgtx.Run(ctx, srv.cfg.Pool, false, func(tx pgx.Tx) ([]T, error) {
				tick.BatchErrors = 0
				results := make([]T, 0, len(topics))
				for batchKey, ids := range batches {
					batchResults, err := runBatch(ctx, tx, func(ctx context.Context, tx pgx.Tx, ids []ID) ([]T, error) {
						return page.Load(ctx, tx, ids), nil
					}, ids)
					batchErrors.record(batchName(batchKey), err)
					if err != nil {
						tick.BatchErrors++
						// only this batch's pages go stale, the rest of the tick still updates
						continue
					}
					results = append(results, batchResults...)
				}
				forgetGone(batchErrors, batches, batchName)
				return results, nil
			})
			tick.QueryMs = sinceMs(readAt)
			readErrors.record("read", err)
			if err != nil {
				tick.TotalMs = sinceMs(readAt)
				srv.stats.record(origin, srv.cfg.TickInterval, tick)
				return
			}

			var hashes map[ID]dataHash[T]
			hashes, unhashableLogged = hashTick(loaded, page.ID, page.Hash, unhashableLogged)

			viewersByTopic := readViewersByTopic[V](topics)

			renders := []tickRender[T, V]{}
			for id, t := range topics {
				h, ok := hashes[id]
				if !ok {
					// gone since the page loaded: it keeps showing what it showed
					continue
				}
				var viewersErr error
				err := guard(func() {
					s := t.snapshot.Load()

					parts := page.partsOf(h.data)
					subs.lane.track(t, liveKeysOf(h.data, parts))

					viewers := viewersByTopic[id]
					viewersHash, err := Hash(viewers)
					if err != nil {
						viewersErr = fmt.Errorf("its viewers can't be hashed: %w", err)
						return
					}

					needsFrame := t.needsFrame.Swap(false)
					allParts := needsFrame
					if since := t.joinedSince.Swap(0); since != 0 && withParts && len(parts) > 0 && refreshJoinedParts(srv.cfg.Parts, parts, time.Unix(0, since)) {
						// the generation read before the refresh: the read parts are labeled with the one after
						allParts = true
					}
					partsOf := []string{}
					if withParts {
						partsOf = partsToRead(s, parts, allParts)
					}
					if s == nil || needsFrame || h.unhashable || s.hash != h.hash || s.liveUsersHash != viewersHash || len(partsOf) > 0 || srv.cfg.RenderEveryTick {
						renders = append(renders, tickRender[T, V]{topic: t, data: h.data, hash: h.hash, viewers: viewers, viewersHash: viewersHash,
							partsOf: partsOf, allParts: allParts})
					}
				})
				if err == nil {
					err = viewersErr
				}
				if err != nil {
					// only this topic's pages stay as they are, and get a whole frame once it recovers: its render then
					// logs the recovery
					topicErrors.record(topicName(id), err)
					t.needsFrame.Store(true)
				}
			}
			var partsReadAt time.Time
			if len(renders) > 0 && withParts {
				partsStart := time.Now()
				partsReadAt, err = readParts(ctx, srv, page, renders)
				tick.RowsMs = sinceMs(partsStart)
				partsErrors.record("parts read", err)
				// the pages whose parts' read failed stay as they are, the next tick tries again. The others still
				// render.
				read := renders[:0]
				for _, r := range renders {
					if r.err != errPartsUnread {
						read = append(read, r)
					} else if r.allParts {
						r.topic.needsFrame.Store(true)
					}
				}
				renders = read
			}

			renderStart := time.Now()
			for _, r := range renders {
				var frame []byte
				var parts map[string]any
				err := r.err
				if err == nil {
					if panicked := guard(func() {
						parts = page.partsOf(r.data)
						frame, err = sse.PatchElements(page.Render(r.data, r.viewers))
					}); panicked != nil {
						err = panicked
					}
				}
				if err != nil || len(topicErrors.failed) > 0 {
					topicErrors.record(topicName(page.ID(r.data)), err)
				}
				if err != nil {
					// only this topic's pages stay as they are, the rest of the tick still renders. A frame it owed all its
					// parts still owes them; otherwise a render failing every tick doesn't read them all every tick.
					if r.allParts {
						r.topic.needsFrame.Store(true)
					}
					continue
				}
				tick.Renders++
				tick.FrameBytes += len(frame)
				tick.FanoutBytes += len(frame) * r.topic.subscriberCount()
				r.topic.snapshot.Store(&snapshot{
					readAt:        readAt,
					hash:          r.hash,
					liveUsersHash: r.viewersHash,
					sseFrame:      frame,
					parts:         parts,
					partsOf:       r.partsOf,
					partsReadAt:   partsReadAt,
				})
				r.topic.notifyAllClients()
			}
			forgetGone(topicErrors, topics, topicName[ID])
			tick.RenderMs = sinceMs(renderStart)
			tick.TotalMs = sinceMs(readAt)
			srv.stats.record(origin, srv.cfg.TickInterval, tick)
		}()
	}
}

// guard runs fn, a panic its error: one topic's bad data mustn't stop its handler's other topics
func guard(fn func()) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = &batchPanic{value: r, stack: debug.Stack()}
		}
	}()
	fn()
	return nil
}

// a topic in its loop's failure log
func topicName[ID comparable](id ID) string {
	return fmt.Sprintf("topic %v", id)
}

// a batch in its loop's failure log
func batchName(batchKey string) string {
	return fmt.Sprintf("batch %q", batchKey)
}

// TICK_TIMEOUT bounds a tick's database work, waiting for a connection included: a hung connection or a pool that stays
// busy skips the tick rather than stalling its loop for good
const TICK_TIMEOUT = 10 * time.Second

// BATCH_STATEMENT_TIMEOUT bounds each query of a batch, well below the 2s tick. One slow query (a viewer's search on a
// large table, say) would otherwise stall every live page of the handler.
const BATCH_STATEMENT_TIMEOUT = "500ms"

// runBatch isolates one batch in a savepoint, so its panic or SQL error (which aborts the whole transaction) cannot
// take down the other batches in the tick
func runBatch[T any, ID comparable](ctx context.Context, tx pgx.Tx, load func(context.Context, pgx.Tx, []ID) ([]T, error), ids []ID) (results []T, err error) {
	savepoint, err := tx.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		if r := recover(); r != nil {
			// the stack is only available here, once recovered the panic site is gone
			results, err = nil, &batchPanic{value: r, stack: debug.Stack()}
		}
		// always roll back: the loop only reads, and this leaves the outer transaction usable even after a SQL error
		_ = savepoint.Rollback(ctx)
	}()
	// a timed out batch fails like any SQL error: only its pages go stale. The savepoint rollback resets the setting.
	if _, err = savepoint.Exec(ctx, "set local statement_timeout = '"+BATCH_STATEMENT_TIMEOUT+"'"); err != nil {
		return nil, err
	}
	return load(ctx, savepoint, ids)
}

type batchPanic struct {
	value any
	stack []byte
}

func (p *batchPanic) Error() string {
	return fmt.Sprintf("panic: %v", p.value)
}

/*
failureLog logs a loop's failures once each, not every tick, by name (a batch, a topic): one that fails keeps failing
until its input or the data changes, and a full report every tick buries everything else in the log.
*/
type failureLog struct {
	loop string
	// the error each failing name last logged
	failed map[string]string
}

func newFailureLog(loop string) *failureLog {
	return &failureLog{loop: loop, failed: map[string]string{}}
}

func (l *failureLog) record(name string, err error) {
	if err == nil {
		if _, failed := l.failed[name]; failed {
			log.Printf("live %s: %s recovered", l.loop, name)
			delete(l.failed, name)
		}
		return
	}
	if l.failed[name] == err.Error() {
		return
	}
	l.failed[name] = err.Error()
	var panicked *batchPanic
	if errors.As(err, &panicked) {
		log.Printf("live %s: %s failed, its pages stay stale until it recovers: %v\n%s", l.loop, name, err, panicked.stack)
		return
	}
	log.Printf("live %s: %s failed, its pages stay stale until it recovers: %v", l.loop, name, err)
}

// forgetGone drops the failures of what's gone from current (a batch nobody subscribes to anymore, say), so the log
// doesn't grow with every query ever seen
func forgetGone[K comparable, V any](l *failureLog, current map[K]V, name func(K) string) {
	if len(l.failed) == 0 {
		return
	}
	names := make(map[string]bool, len(current))
	for key := range current {
		names[name(key)] = true
	}
	for failed := range l.failed {
		if !names[failed] {
			delete(l.failed, failed)
		}
	}
}

// recoverLoop runs fn, again whenever it panics, until it returns
func recoverLoop(fn func()) {
	for {
		if err := guard(fn); err == nil {
			return
		} else {
			log.Printf("live loop panic, restarting it: %v\n%s", err, err.(*batchPanic).stack)
		}
	}
}
