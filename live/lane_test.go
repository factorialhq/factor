package live

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/factorialhq/factor/sse"
)

func fastPatch(key string, coalesce string, html string) FastMessage {
	return NewFastPatch(key, coalesce, "#inbox", "append", html)
}

func frames(messages []FastMessage) []string {
	out := make([]string, len(messages))
	for i, m := range messages {
		out[i] = string(m.frame)
	}
	return out
}

func TestNewFastPatchIsOneSSEEventPerLine(t *testing.T) {
	m := NewFastPatch("table:x", "c", "#dtinbox-1", "append", "<template data-dt-cell><td data-c=\"ab\">line one\nline two</td></template>")
	want := "event: datastar-patch-elements\n" +
		"data: selector #dtinbox-1\n" +
		"data: mode append\n" +
		"data: elements <template data-dt-cell><td data-c=\"ab\">line one\n" +
		"data: elements line two</td></template>\n\n"
	if string(m.frame) != want {
		t.Fatalf("frame:\n%q\nwant:\n%q", m.frame, want)
	}
}

func TestFastQueueLatestWinsPerKeyAndCoalesce(t *testing.T) {
	q := newFastQueue()
	q.push(fastPatch("table:a", "cell1", "first"), fastPatch("table:a", "cell2", "other"))
	q.push(fastPatch("table:a", "cell1", "second"))
	// the same coalesce key under another key is another thing
	q.push(fastPatch("table:b", "cell1", "b"))
	got := q.take()
	if len(got) != 3 {
		t.Fatalf("queued %d, want 3: %v", len(got), frames(got))
	}
	if !strings.Contains(string(got[0].frame), "second") {
		t.Fatalf("a queued cell's newer value replaces it in place, got %q", got[0].frame)
	}
	if got[2].Key != "table:b" {
		t.Fatalf("another key's message is its own, got %v", got[2].Key)
	}
	if len(q.take()) != 0 {
		t.Fatal("take empties the queue")
	}
}

func TestFastQueueOverflowEmptiesItForGood(t *testing.T) {
	q := newFastQueue()
	for i := range FAST_QUEUE_SIZE {
		if q.push(fastPatch(fmt.Sprintf("table:%d", i%2), fmt.Sprint(i), "x")) {
			t.Fatal("no overflow while it fits")
		}
	}
	// a coalesced message still fits a full queue
	if q.push(fastPatch("table:0", "0", "x")) || len(q.messages) != FAST_QUEUE_SIZE {
		t.Fatalf("a replaced message doesn't overflow, queued %d", len(q.messages))
	}
	if !q.push(fastPatch("table:c", "new", "x")) {
		t.Fatal("one more message overflows")
	}
	if n := len(q.take()); n != 0 {
		t.Fatalf("an overflowing queue is emptied, %d left", n)
	}
	if !q.push(fastPatch("table:a", "after", "x")) || len(q.take()) != 0 {
		t.Fatal("an overflowed queue takes no more: its connection is closing")
	}
}

func subscribed(t *topic) *subscriber {
	sub := &subscriber{topic: t, ch: make(chan bool, 1), fast: newFastQueue(), kicked: make(chan struct{})}
	t.clients.Lock()
	t.clients.subscribers[sub] = testViewer{}
	t.clients.Unlock()
	return sub
}

func TestFastLanePublishesToTopicsShowingTheKey(t *testing.T) {
	lane := NewFastLane()
	showsA, showsB, showsNothing := newTopic(), newTopic(), newTopic()
	subA, subB, subNothing := subscribed(showsA), subscribed(showsB), subscribed(showsNothing)
	lane.track(showsA, []string{"table:a"})
	lane.track(showsB, []string{"table:b", "table:a"})
	lane.track(showsNothing, nil)

	lane.Publish(fastPatch("table:a", "c", "a"), fastPatch("table:b", "c", "b"), fastPatch("table:z", "c", "z"))
	if n := len(subA.fast.take()); n != 1 {
		t.Fatalf("a page showing table a gets its message, got %d", n)
	}
	if n := len(subB.fast.take()); n != 2 {
		t.Fatalf("a page showing both gets both, got %d", n)
	}
	if n := len(subNothing.fast.take()); n != 0 {
		t.Fatalf("a page showing neither gets nothing, got %d", n)
	}
	if _, kept := lane.recent["table:z"]; kept {
		t.Fatal("a key nobody shows keeps nothing for replay")
	}

	// a key the page shows no more
	lane.track(showsB, []string{"table:b"})
	lane.Publish(fastPatch("table:a", "c", "a"))
	if n := len(subB.fast.take()); n != 0 {
		t.Fatalf("a page that stopped showing a table gets nothing more of it, got %d", n)
	}
	subA.fast.take()

	// a topic its last viewer left is dropped for good, even if a tick still rendering it tracks it again
	lane.forget(showsA)
	lane.track(showsA, []string{"table:a"})
	lane.Publish(fastPatch("table:a", "c", "a"))
	if n := len(subA.fast.take()); n != 0 {
		t.Fatalf("a forgotten topic gets nothing, got %d", n)
	}
	lane.forget(showsB)
	lane.forget(showsNothing)
	if len(lane.keys) != 0 || len(lane.topics) != 0 || len(lane.recent) != 0 {
		t.Fatalf("nothing is left once every topic is gone: %v %v %v", lane.keys, lane.topics, lane.recent)
	}
}

// a connection that can't keep up is closed, for its page to reconnect and catch up, the others' pages left alone
func TestFastLaneOverflowKicksTheConnection(t *testing.T) {
	var refreshed []string
	lane := NewFastLane()
	lane.refresh = func(key string) { refreshed = append(refreshed, key) }
	page := newTopic()
	slow, other := subscribed(page), subscribed(page)
	lane.track(page, []string{"table:a"})
	for i := range FAST_QUEUE_SIZE {
		lane.Publish(fastPatch("table:a", fmt.Sprint(i), "x"))
		other.fast.take()
	}
	select {
	case <-slow.kicked:
		t.Fatal("not kicked while its queue keeps up")
	default:
	}
	lane.Publish(fastPatch("table:a", "one more", "x"))
	select {
	case <-slow.kicked:
	default:
		t.Fatal("the connection that fell behind is kicked")
	}
	select {
	case <-other.kicked:
		t.Fatal("a connection keeping up isn't")
	default:
	}
	if len(refreshed) != 0 {
		t.Fatalf("no table's rows are refreshed for the other pages, got %v", refreshed)
	}
	// kicked again by a later publish, without a panic on the closed channel
	lane.Publish(fastPatch("table:a", "later", "x"))
}

// past FAST_REPLAY_MAX_PER_KEY cells kept for replay the key's are dropped and its rows refreshed instead
func TestFastLaneReplayIsCapped(t *testing.T) {
	var refreshed []string
	lane := NewFastLane()
	lane.refresh = func(key string) { refreshed = append(refreshed, key) }
	page := newTopic()
	lane.track(page, []string{"table:a"})
	for i := range FAST_REPLAY_MAX_PER_KEY {
		lane.Publish(fastPatch("table:a", fmt.Sprint(i), "x"))
	}
	lane.Publish(fastPatch("table:a", "0", "same cell again"))
	if len(refreshed) != 0 || len(lane.recent["table:a"]) != FAST_REPLAY_MAX_PER_KEY {
		t.Fatalf("a full key keeps a cell's newer value without a refresh, refreshed %v, kept %d", refreshed, len(lane.recent["table:a"]))
	}
	lane.Publish(fastPatch("table:a", "new", "x"))
	if !slices.Equal(refreshed, []string{"table:a"}) {
		t.Fatalf("one more cell refreshes the key's rows, got %v", refreshed)
	}
	if n := len(lane.recent["table:a"]); n != 1 {
		t.Fatalf("the key keeps only the new cell, kept %d", n)
	}
}

// a frame whose rows were read at some point replays what was published after, each cell's latest, oldest first
func TestFastLaneReplaysWhatWasPublishedAfterTheRowsRead(t *testing.T) {
	lane := NewFastLane()
	clock := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)
	lane.now = func() time.Time { return clock }
	page := newTopic()
	lane.track(page, []string{"table:a", "table:b"})
	at := func(seconds int, messages ...FastMessage) {
		clock = time.Date(2026, 10, 23, 12, 0, seconds, 0, time.UTC)
		lane.Publish(messages...)
	}
	at(1, fastPatch("table:a", "cell1", "before"))
	read := clock
	at(2, fastPatch("table:a", "cell1", "after-1"), fastPatch("table:a", "cell2", "after-2"), fastPatch("table:b", "cell1", "b"))
	at(3, fastPatch("table:a", "cell2", "after-2-again"))

	got := frames(lane.replay("table:a", read))
	if len(got) != 2 || !strings.Contains(got[0], "after-1") || !strings.Contains(got[1], "after-2-again") {
		t.Fatalf("want each cell's latest published after the read, oldest first, got %v", got)
	}
	if n := len(lane.replay("table:a", clock)); n != 0 {
		t.Fatalf("nothing published after a later read, got %d", n)
	}

	// kept for FAST_REPLAY_WINDOW: a publish later drops what's older
	at(30, fastPatch("table:a", "cell3", "late"))
	got = frames(lane.replay("table:a", read))
	if len(got) != 1 || !strings.Contains(got[0], "late") {
		t.Fatalf("older than the window is dropped, got %v", got)
	}
}

// a ResponseWriter safe to read while streamTopic writes to it
type streamRecorder struct {
	mu     sync.Mutex
	header http.Header
	body   bytes.Buffer
}

func (r *streamRecorder) Header() http.Header { return r.header }
func (r *streamRecorder) WriteHeader(int)     {}
func (r *streamRecorder) Flush()              {}
func (r *streamRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.body.Write(p)
}
func (r *streamRecorder) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.body.String()
}

func TestStreamTopicReplaysMessagesAfterAFrameWithRows(t *testing.T) {
	rec := &streamRecorder{header: http.Header{}}
	stream, err := sse.NewWriter(rec)
	if err != nil {
		t.Fatal(err)
	}
	lane := NewFastLane()
	page := newTopic()
	sub := subscribed(page)
	key := "table:a"
	lane.track(page, []string{key})
	var mu sync.Mutex
	var current *snapshot
	setSnapshot := func(snap *snapshot) {
		mu.Lock()
		current = snap
		mu.Unlock()
		sub.ch <- true
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go streamTopic(ctx, stream, sub, lane, nil, func() *snapshot { mu.Lock(); defer mu.Unlock(); return current }, nil, nil)

	waitFor := func(text string) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for !strings.Contains(rec.String(), text) {
			if time.Now().After(deadline) {
				t.Fatalf("expected the stream to have written %q, it has:\n%s", text, rec.String())
			}
			time.Sleep(5 * time.Millisecond)
		}
	}

	lane.Publish(fastPatch(key, "cell1", "cell-before"))
	waitFor("cell-before")
	time.Sleep(2 * time.Millisecond)
	read := time.Now()
	time.Sleep(2 * time.Millisecond)
	lane.Publish(fastPatch(key, "cell2", "cell-after"))
	waitFor("cell-after")

	// a frame without parts takes nothing back
	setSnapshot(&snapshot{sseFrame: []byte("frame empty\n")})
	waitFor("frame empty")
	// one with a part read before cell-after went replays it, not cell-before which the part has
	setSnapshot(&snapshot{sseFrame: []byte("frame rows\n"), parts: map[string]any{key: gen{version: 1}}, partsOf: []string{key}, partsReadAt: read})
	waitFor("frame rows")
	waitFor("frame rows\n" + string(fastPatch(key, "cell2", "cell-after").frame))

	out := rec.String()
	if strings.Count(out, "cell-before") != 1 {
		t.Fatalf("a message the rows already have isn't replayed:\n%s", out)
	}
	if strings.Count(out, "cell-after") != 2 {
		t.Fatalf("a message published after the rows were read is replayed once after the frame:\n%s", out)
	}
}

// eventually waits for ok, failing with what and the stream's contents after 2s
func eventually(t *testing.T, rec *streamRecorder, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("%s, the stream has:\n%s", what, rec.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// a frame that would empty rows the page has, named otherwise, is held off for one carrying them: a page just joined,
// or one that missed the frame carrying its rows
func TestStreamTopicHoldsOffAFrameThatWouldEmptyRows(t *testing.T) {
	rec := &streamRecorder{header: http.Header{}}
	stream, err := sse.NewWriter(rec)
	if err != nil {
		t.Fatal(err)
	}
	page := newTopic()
	sub := subscribed(page)
	var mu sync.Mutex
	var current *snapshot
	setSnapshot := func(snap *snapshot) {
		mu.Lock()
		current = snap
		mu.Unlock()
		sub.ch <- true
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		streamTopic(ctx, stream, sub, NewFastLane(), nil, func() *snapshot { mu.Lock(); defer mu.Unlock(); return current }, nil, nil)
		close(done)
	}()

	table := "table:a"
	g1, g2 := gen{version: 1}, gen{version: 2}
	// joined: the page's rows are unknown, so a frame sending them empty waits for rows
	setSnapshot(&snapshot{sseFrame: []byte("joined empty\n"), parts: map[string]any{table: g1}})
	eventually(t, rec, "a frame emptying unknown rows asks for them", page.needsFrame.Load)
	setSnapshot(&snapshot{sseFrame: []byte("rows g1\n"), parts: map[string]any{table: g1}, partsOf: []string{table}})
	eventually(t, rec, "the frame with rows is written", func() bool { return strings.Contains(rec.String(), "rows g1") })
	page.needsFrame.Store(false)
	setSnapshot(&snapshot{sseFrame: []byte("empty g1\n"), parts: map[string]any{table: g1}})
	eventually(t, rec, "a frame keeping rows named the same is written", func() bool { return strings.Contains(rec.String(), "empty g1") })

	// the frame carrying g2's rows was missed: the next one sending them empty would wipe the page's g1 rows
	setSnapshot(&snapshot{sseFrame: []byte("empty g2\n"), parts: map[string]any{table: g2}})
	eventually(t, rec, "a frame emptying rows named otherwise asks for them", page.needsFrame.Load)
	if strings.Contains(rec.String(), "joined empty") || strings.Contains(rec.String(), "empty g2") {
		t.Fatalf("a frame that would empty the page's rows isn't written:\n%s", rec.String())
	}

	sub.kick()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("a kicked connection ends")
	}
}

// a frame read before a part moved on is left out: the page may already have the newer part from a write's refresh,
// which the frame would take back
func TestStreamTopicLeavesOutAFrameBehindAPart(t *testing.T) {
	rec := &streamRecorder{header: http.Header{}}
	stream, err := sse.NewWriter(rec)
	if err != nil {
		t.Fatal(err)
	}
	page := newTopic()
	sub := subscribed(page)
	var mu sync.Mutex
	var current *snapshot
	setSnapshot := func(snap *snapshot) {
		mu.Lock()
		current = snap
		mu.Unlock()
		sub.ch <- true
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	table := "table:a"
	read, moved := gen{version: 1}, gen{version: 1, nonce: 1}
	// the part was refreshed past what the first frame read
	parts := testParts{behind: func(key string, g any) bool { return key == table && g.(gen).nonce < moved.nonce }}
	go streamTopic(ctx, stream, sub, NewFastLane(), parts, func() *snapshot { mu.Lock(); defer mu.Unlock(); return current }, nil, nil)

	setSnapshot(&snapshot{sseFrame: []byte("stale rows\n"), parts: map[string]any{table: read}, partsOf: []string{table}})
	setSnapshot(&snapshot{sseFrame: []byte("fresh rows\n"), parts: map[string]any{table: moved}, partsOf: []string{table}})
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(rec.String(), "fresh rows") {
		if time.Now().After(deadline) {
			t.Fatalf("the frame at the part's generation is written, the stream has:\n%s", rec.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if strings.Contains(rec.String(), "stale rows") {
		t.Fatalf("a frame read before the refresh isn't written:\n%s", rec.String())
	}
}

// a page reloaded right after a save joins a topic its old page kept open: the topic's snapshot, read before the save,
// isn't sent, which would take the save back. The next tick renders one for it, even with nothing changed.
func TestStreamTopicSkipsASnapshotReadBeforeThePage(t *testing.T) {
	rec := &streamRecorder{header: http.Header{}}
	stream, err := sse.NewWriter(rec)
	if err != nil {
		t.Fatal(err)
	}
	page := newTopic()
	sub := subscribed(page)
	// the header is whole milliseconds: a snapshot read within the page's millisecond may predate it too
	rendered := time.UnixMilli(time.Now().UnixMilli())
	sub.rendered = rendered
	var mu sync.Mutex
	var current *snapshot
	setSnapshot := func(snap *snapshot) {
		mu.Lock()
		current = snap
		mu.Unlock()
		sub.ch <- true
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go streamTopic(ctx, stream, sub, NewFastLane(), nil, func() *snapshot { mu.Lock(); defer mu.Unlock(); return current }, nil, nil)

	for name, readAt := range map[string]time.Time{
		"before the page":           rendered.Add(-time.Second),
		"in the page's millisecond": rendered.Add(time.Millisecond - time.Nanosecond),
	} {
		page.needsFrame.Store(false)
		setSnapshot(&snapshot{readAt: readAt, sseFrame: []byte("stale " + name + "\n")})
		eventually(t, rec, "a snapshot read "+name+" asks the next tick for a frame", page.needsFrame.Load)
	}
	setSnapshot(&snapshot{readAt: rendered.Add(time.Millisecond), sseFrame: []byte("fresh\n")})
	eventually(t, rec, "a snapshot read after the page is written", func() bool { return strings.Contains(rec.String(), "fresh") })
	if strings.Contains(rec.String(), "stale") {
		t.Fatalf("a snapshot read before the page isn't written:\n%s", rec.String())
	}
}

func TestFastLanePublishLockIsPerKey(t *testing.T) {
	lane := NewFastLane()
	if lane.PublishLock("table:a") != lane.PublishLock("table:a") {
		t.Fatal("a key's publishers share one lock")
	}
	if lane.PublishLock("table:a") == lane.PublishLock("table:b") {
		t.Fatal("two keys' publishers don't wait on each other")
	}
}

func TestTopicJoinedKeepsTheOldestPage(t *testing.T) {
	page := newTopic()
	newer, older := time.UnixMilli(2_000), time.UnixMilli(1_000)
	page.joined(newer)
	page.joined(older)
	page.joined(newer)
	if got := page.joinedSince.Load(); got != older.UnixNano() {
		t.Fatalf("the oldest page joined since the tick, got %d", got)
	}
	page.joined(time.Time{})
	if got := page.joinedSince.Load(); got != 1 {
		t.Fatalf("a page that doesn't say when it read is the oldest, got %d", got)
	}
}
