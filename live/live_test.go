package live

import (
	"bytes"
	"context"
	"errors"
	"log"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/factorialhq/factor/sse"

	"github.com/jackc/pgx/v5"

	"github.com/google/uuid"
)

type testViewer struct {
	id   uuid.UUID
	name string
}

func (v testViewer) LiveViewer() ViewerInfo { return ViewerInfo{ID: v.id, Name: v.name} }

func viewer(name string) testViewer {
	return testViewer{id: uuid.New(), name: name}
}

// a part's generation, as an app's might be
type gen struct {
	version, nonce int
}

// Parts whose Behind says what behind says, the rest doing nothing
type testParts struct {
	behind func(key string, gen any) bool
}

func (p testParts) Read(context.Context, pgx.Tx, []string) (PartsRead, error) {
	return PartsRead{}, nil
}
func (p testParts) Behind(key string, gen any) bool     { return p.behind != nil && p.behind(key, gen) }
func (p testParts) WrittenSince(string, time.Time) bool { return false }
func (p testParts) Refresh(string)                      {}

func viewerIds(viewers []testViewer) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(viewers))
	for _, v := range viewers {
		ids = append(ids, v.id)
	}
	return ids
}

// a list's id under a query, whose viewers are counted with the list's under any query
type queryID struct {
	list  uuid.UUID
	query string
}

func (id queryID) LiveViewersKey() any { return id.list }

func TestViewersSharedAcrossTopicsOfOneKey(t *testing.T) {
	list, other := uuid.New(), uuid.New()
	bob, alice, carol := viewer("Bob"), viewer("alice"), viewer("Carol")
	all, search, otherList := queryID{list, ""}, queryID{list, "bolt"}, queryID{other, ""}

	subs := newSubscriptions[queryID](NewFastLane())
	_, unsubAlice := subscribe(subs, all, alice, time.Time{})
	defer unsubAlice()
	_, unsubBob := subscribe(subs, search, bob, time.Time{})
	defer unsubBob()
	_, unsubCarol := subscribe(subs, otherList, carol, time.Time{})
	defer unsubCarol()

	viewers := readViewersByTopic[testViewer](readSubscriptions(subs))
	// by name, whatever its case
	want := []uuid.UUID{alice.id, bob.id}
	for _, id := range []queryID{all, search} {
		if got := viewerIds(viewers[id]); !slices.Equal(got, want) {
			t.Fatalf("expected %v viewing %v, got %v", want, id, got)
		}
	}
	if got := viewerIds(viewers[otherList]); !slices.Equal(got, []uuid.UUID{carol.id}) {
		t.Fatalf("expected only carol on the other list, got %v", got)
	}
}

func TestViewersStayPerTopicForPlainIds(t *testing.T) {
	subs := newSubscriptions[uuid.UUID](NewFastLane())
	a, b := uuid.New(), uuid.New()
	alice, bob := viewer("Alice"), viewer("Bob")
	_, unsubAlice := subscribe(subs, a, alice, time.Time{})
	defer unsubAlice()
	_, unsubBob := subscribe(subs, b, bob, time.Time{})
	defer unsubBob()

	viewers := readViewersByTopic[testViewer](readSubscriptions(subs))
	if got := viewerIds(viewers[a]); !slices.Equal(got, []uuid.UUID{alice.id}) {
		t.Fatalf("expected only alice, got %v", got)
	}
	if got := viewerIds(viewers[b]); !slices.Equal(got, []uuid.UUID{bob.id}) {
		t.Fatalf("expected only bob, got %v", got)
	}
}

// Anything but 204 (or 3xx) makes Datastar reconnect every second forever
func TestRejectAnswers204(t *testing.T) {
	w := httptest.NewRecorder()
	Reject(w)
	if w.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", w.Code)
	}
}

func TestFailureLogReportsEachFailureOnce(t *testing.T) {
	var out bytes.Buffer
	original := log.Writer()
	log.SetOutput(&out)
	defer log.SetOutput(original)
	failures := newFailureLog("step")
	failure := &batchPanic{value: "boom", stack: []byte("panic site")}

	// a batch failing every tick is logged once, naming its loop, with the stack from where it panicked
	for range 3 {
		failures.record(batchName("q"), failure)
	}
	if got := strings.Count(out.String(), `live step: batch "q" failed, its pages stay stale until it recovers: panic: boom`); got != 1 {
		t.Fatalf("expected one report, got %d:\n%s", got, out.String())
	}
	if !strings.Contains(out.String(), "panic site") {
		t.Fatalf("expected the panic stack in the report:\n%s", out.String())
	}

	// a different failure is new information
	failures.record(batchName("q"), errors.New("other"))
	if !strings.Contains(out.String(), "other") {
		t.Fatalf("expected the changed error to be reported:\n%s", out.String())
	}

	// recovering and failing again reports again
	failures.record(batchName("q"), nil)
	if !strings.Contains(out.String(), `live step: batch "q" recovered`) {
		t.Fatalf("expected the recovery reported:\n%s", out.String())
	}
	failures.record(batchName("q"), failure)
	if got := strings.Count(out.String(), "panic: boom"); got != 2 {
		t.Fatalf("expected a second report after recovery, got %d:\n%s", got, out.String())
	}

	// batches nobody subscribes to are forgotten
	forgetGone(failures, map[string][]uuid.UUID{"other batch": nil}, batchName)
	if len(failures.failed) != 0 {
		t.Fatalf("expected unsubscribed batches forgotten, got %v", failures.failed)
	}
}

// A panic in a topic's tick (its render, say) is its error, not its loop's: the other topics of the tick still render
func TestGuardTurnsAPanicIntoAnError(t *testing.T) {
	if err := guard(func() { panic("nil record") }); err == nil || !strings.Contains(err.Error(), "nil record") {
		t.Fatalf("expected the panic as an error, got %v", err)
	}
	if err := guard(func() {}); err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	// a failed topic nobody shows anymore is forgotten
	failures := newFailureLog("step")
	failures.failed[topicName("gone")] = "nil record"
	failures.failed[topicName("shown")] = "nil record"
	forgetGone(failures, map[string]*topic{"shown": nil}, topicName[string])
	if _, ok := failures.failed[topicName("shown")]; len(failures.failed) != 1 || !ok {
		t.Fatalf("expected only the shown topic's failure kept, got %v", failures.failed)
	}
}

// A page needs a name of its own on its server: two loops sharing one would mix their logs and stats
func TestClaimNameRefusesMissingAndDuplicateNames(t *testing.T) {
	srv := &Server[testViewer]{}
	srv.claimName("step")
	for _, name := range []string{"", "step"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Fatalf("expected name %q refused", name)
				}
			}()
			srv.claimName(name)
		}()
	}
}

// A hash that panics marks its row unhashable rather than stopping the tick
func TestHashTickSurvivesAPanickingHash(t *testing.T) {
	hashes, _ := hashTick([]string{"bad", "good"}, func(s string) string { return s }, func(s string) (uint64, error) {
		if s == "bad" {
			panic("boom")
		}
		return 1, nil
	}, map[string]bool{"bad": true})
	if !hashes["bad"].unhashable || hashes["good"].unhashable || hashes["good"].hash != 1 {
		t.Fatalf("expected only the panicking row unhashable, got %+v", hashes)
	}
}

// A NaN float fails json.Marshal. Swallowing that gave every such row hash 0, so its live patches stopped.
func TestHashReportsUnhashableData(t *testing.T) {
	if _, err := Hash(math.NaN()); err == nil {
		t.Fatal("expected an error hashing NaN")
	}
}

// A bad row re-renders every tick, so logging it every tick would flood the logs with the same failure.
func TestHashTickLogsUnhashableRowsOnce(t *testing.T) {
	var out bytes.Buffer
	original := log.Writer()
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(original) })

	bad, good := uuid.New(), uuid.New()
	values := map[uuid.UUID]float64{bad: math.NaN(), good: 1}
	getID := func(id uuid.UUID) uuid.UUID { return id }
	hash := func(id uuid.UUID) (uint64, error) { return Hash(values[id]) }

	logged := map[uuid.UUID]bool{}
	for range 3 {
		var hashes map[uuid.UUID]dataHash[uuid.UUID]
		hashes, logged = hashTick([]uuid.UUID{bad, good}, getID, hash, logged)
		if !hashes[bad].unhashable || hashes[good].unhashable {
			t.Fatalf("expected only the NaN row unhashable, got %+v", hashes)
		}
	}
	if n := strings.Count(out.String(), bad.String()); n != 1 {
		t.Fatalf("expected the bad row logged once over 3 ticks, got %d:\n%s", n, out.String())
	}

	// once it hashes again it is forgotten, so breaking later is reported again
	values[bad] = 2
	_, logged = hashTick([]uuid.UUID{bad}, getID, hash, logged)
	values[bad] = math.NaN()
	hashTick([]uuid.UUID{bad}, getID, hash, logged)
	if n := strings.Count(out.String(), bad.String()); n != 2 {
		t.Fatalf("expected a fresh log once the row broke again, got %d", n)
	}
}

func TestStreamTopicEndsWhenSessionEnds(t *testing.T) {
	stream, err := sse.NewWriter(httptest.NewRecorder())
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	done := make(chan struct{})
	go func() {
		streamTopic(context.Background(), stream, &subscriber{ch: make(chan bool), fast: newFastQueue()}, NewFastLane(), nil, func() *snapshot { return nil }, ended, nil)
		close(done)
	}()
	close(ended)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("stream kept going after its session ended")
	}
}

func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// Every open stream is re-checked by one lookup, and only streams on a dead session end.
func TestSessionsReauthEndsOnlyDeadSessions(t *testing.T) {
	sessions := newSessions(nil)
	desktop, removeDesktop := sessions.add("alive")
	defer removeDesktop()
	tablet, removeTablet := sessions.add("alive")
	defer removeTablet()
	loggedOut, removeLoggedOut := sessions.add("dead")
	defer removeLoggedOut()

	lookups := 0
	sessions.reauth(func(keys []string) ([]string, error) {
		lookups++
		slices.Sort(keys)
		if !slices.Equal(keys, []string{"alive", "dead"}) {
			t.Fatalf("expected one lookup of every open session, got %v", keys)
		}
		return []string{"alive"}, nil
	})
	if lookups != 1 {
		t.Fatalf("expected one batched lookup, got %d", lookups)
	}
	if isClosed(desktop) || isClosed(tablet) {
		t.Fatal("streams on a valid session ended")
	}
	if !isClosed(loggedOut) {
		t.Fatal("stream on a dead session kept going")
	}
	// removing an already ended stream is a no-op
	removeLoggedOut()
	if keys := sessions.open(); !slices.Equal(keys, []string{"alive"}) {
		t.Fatalf("expected only the valid session tracked, got %v", keys)
	}
}

// A DB blip must not end streams, or every live viewer would be sent to login at once.
func TestSessionsReauthKeepsStreamsWhenLookupFails(t *testing.T) {
	sessions := newSessions(nil)
	stream, remove := sessions.add("key")
	defer remove()
	sessions.reauth(func([]string) ([]string, error) { return nil, errors.New("connection refused") })
	if isClosed(stream) {
		t.Fatal("stream ended on a failed lookup")
	}
}

func TestSessionsSkipsLookupWithNoStreams(t *testing.T) {
	sessions := newSessions(nil)
	_, remove := sessions.add("key")
	remove()
	sessions.reauth(func([]string) ([]string, error) {
		t.Fatal("looked up sessions with no open streams")
		return nil, nil
	})
}

// a page saying it rendered in the future would find every frame older, so its topic would render one every tick
func TestRenderedAtIgnoresAFutureTime(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	past := time.UnixMilli(time.Now().Add(-time.Minute).UnixMilli())
	r.Header.Set(RenderedHeader, strconv.FormatInt(past.UnixMilli(), 10))
	if got := renderedAt(r); !got.Equal(past) {
		t.Fatalf("expected %v, got %v", past, got)
	}
	r.Header.Set(RenderedHeader, strconv.FormatInt(time.Now().Add(time.Hour).UnixMilli(), 10))
	if got := renderedAt(r); !got.IsZero() {
		t.Fatalf("expected a future time to be unknown, got %v", got)
	}
}

// a failed auth lookup (DB blip) answers 503, which Datastar retries, instead of a net/http panic per reconnect
func TestRecoverAuthenticateAnswers503OnPanic(t *testing.T) {
	w := httptest.NewRecorder()
	_, _, err := recoverAuthenticate(w, func() (testViewer, string, error) {
		panic(errors.New("conn reset"))
	})
	if err == nil || w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected an error and 503, got %v %d", err, w.Code)
	}
}

func TestRecoverAuthenticatePassesThrough(t *testing.T) {
	w := httptest.NewRecorder()
	want := errors.New("not logged in")
	_, _, err := recoverAuthenticate(w, func() (testViewer, string, error) { return testViewer{}, "", want })
	if err != want || w.Code != http.StatusOK {
		t.Fatalf("expected the lookup's own result untouched, got %v %d", err, w.Code)
	}
}

// a client that left mid-lookup still aborts quietly
func TestRecoverAuthenticateRepanicsAbort(t *testing.T) {
	defer func() {
		if rvr := recover(); rvr != http.ErrAbortHandler {
			t.Fatalf("expected ErrAbortHandler re-panicked, got %v", rvr)
		}
	}()
	_, _, _ = recoverAuthenticate(httptest.NewRecorder(), func() (testViewer, string, error) { panic(http.ErrAbortHandler) })
}
