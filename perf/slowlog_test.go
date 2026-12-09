package perf

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	reqid "github.com/factorialhq/factor/request"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type fakeSink struct {
	mu       sync.Mutex
	batches  []Batch
	queries  []SlowQuery
	requests []SlowRequest
}

func (s *fakeSink) Write(batch Batch) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.batches = append(s.batches, batch)
	if batch.Request != nil {
		s.requests = append(s.requests, *batch.Request)
	}
	s.queries = append(s.queries, batch.Queries...)
}

// withSlowLog installs thresholds and a fake sink for one test. perf's config is
// process-wide, so these tests never run in parallel.
func withSlowLog(t *testing.T, cfg Config) *fakeSink {
	sink := &fakeSink{}
	cfg.Sink = sink
	Configure(cfg)
	t.Cleanup(func() { Configure(Config{}) })
	return sink
}

func runQuery(ctx context.Context, sql string, args ...any) {
	ctx = Tracer{}.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{SQL: sql, Args: args})
	Tracer{}.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{CommandTag: pgconn.NewCommandTag("SELECT 3")})
}

// runTx runs a query as a transaction of its own would: its slow queries go to the
// sink once it ends.
func runTx(ctx context.Context, sql string, args ...any) {
	end := TxScope(ctx)
	runQuery(ctx, sql, args...)
	end()
}

func TestSlowQueryIsAttributedToItsRequest(t *testing.T) {
	sink := withSlowLog(t, Config{SlowQuery: time.Nanosecond})
	ctx, metrics := monitored(false)
	ctx = reqid.WithID(ctx)
	metrics.method = "GET"
	metrics.path = "/parts?q=1"
	type appActor struct{ UserId uuid.UUID } // perf carries the app's own actor type
	actor := appActor{UserId: uuid.New()}
	SetActor(ctx, actor)

	runTx(ctx, "select * from parts where id = $1", 42)

	if len(sink.queries) != 1 {
		t.Fatalf("expected 1 slow query, got %d", len(sink.queries))
	}
	got := sink.queries[0]
	if got.SQL != "select * from parts where id = $1" || got.ArgCount != 1 || got.RowsAffected != 3 {
		t.Fatalf("unexpected statement fields: %+v", got)
	}
	if got.SQLHash != hashSQL(got.SQL) || got.SQLHash == "" {
		t.Fatalf("expected the statement hash, got %q", got.SQLHash)
	}
	if got.RequestID != reqid.ID(ctx) || got.RequestID == uuid.Nil || got.Method != "GET" || got.Path != "/parts?q=1" {
		t.Fatalf("expected request attribution, got %+v", got)
	}
	if gotActor, ok := got.Actor.(appActor); !ok || gotActor != actor {
		t.Fatalf("expected actor %v, got %v", actor, got.Actor)
	}
	if metrics.slowQueries != 1 || metrics.roundTrips != 1 {
		t.Fatalf("expected the request to count 1 slow query in 1 round trip, got %d in %d", metrics.slowQueries, metrics.roundTrips)
	}
}

// Queries from the query builder are stored as its shape, which stays the same
// whatever the argument count; others keep the text that was sent.
func TestSlowQueryIsStoredAsTheBuildersShape(t *testing.T) {
	sink := withSlowLog(t, Config{SlowQuery: time.Nanosecond})
	unit := WithOrigin(context.Background(), "test")
	shaped := WithShape(unit, func() string { return "select * from parts where id in ($1, ...)" })
	runTx(shaped, "select * from parts where id in ($1, $2, $3)", 1, 2, 3)
	runTx(unit, "select set_config('timezone', $1, true)", "UTC")
	panicking := WithShape(unit, func() string { panic("broken shape") })
	runTx(panicking, "select 1")

	got := sink.queries
	if got[0].SQL != "select * from parts where id in ($1, ...)" || got[0].SQLHash != hashSQL(got[0].SQL) || got[0].ArgCount != 3 {
		t.Fatalf("expected the shape with the real argument count, got %+v", got[0])
	}
	if got[1].SQL != "select set_config('timezone', $1, true)" {
		t.Fatalf("expected the sent text without a shape, got %q", got[1].SQL)
	}
	if got[2].SQL != "select 1" {
		t.Fatalf("expected the sent text when the shape panics, got %q", got[2].SQL)
	}
}

func TestShapeIsNotAttachedWhileSlowQueriesAreOff(t *testing.T) {
	Configure(Config{})
	ctx := WithShape(context.Background(), func() string { return "" })
	if ctx != context.Background() {
		t.Fatal("expected the context unchanged")
	}
}

func TestSlowQueryThreshold(t *testing.T) {
	unit := WithOrigin(context.Background(), "test")
	sink := withSlowLog(t, Config{SlowQuery: time.Hour})
	runTx(unit, "select 1")
	if len(sink.queries) != 0 {
		t.Fatalf("expected nothing under the threshold, got %d", len(sink.queries))
	}

	sink = withSlowLog(t, Config{})
	runTx(unit, "select 1")
	if len(sink.queries) != 0 {
		t.Fatalf("expected a zero threshold to disable capture, got %d", len(sink.queries))
	}
}

func TestUntrackedQueriesAreNeverSlowLogged(t *testing.T) {
	sink := withSlowLog(t, Config{SlowQuery: time.Nanosecond})
	ctx, metrics := monitored(false)
	runTx(Untracked(ctx), "insert into app_perf.slow_queries ...")
	TxScope(ctx)()
	if len(sink.queries) != 0 {
		t.Fatalf("expected the recorder's own statements to be skipped, got %d", len(sink.queries))
	}
	if metrics.roundTrips != 0 {
		t.Fatalf("expected untracked queries not to count as round trips, got %d", metrics.roundTrips)
	}
}

// Background work has no request metrics, but WithOrigin gives each run a request
// id, which plugins.ExecuteWrite and InitRawSession keep, so one id joins all of a
// run's slow queries to its events.
func TestBackgroundSlowQueryCarriesItsOriginAndRun(t *testing.T) {
	sink := withSlowLog(t, Config{SlowQuery: time.Nanosecond})
	ctx := WithOrigin(context.Background(), "plugin_job:nightly")
	runTx(ctx, "select 1")
	runTx(reqid.WithID(ctx), "select 2")
	if len(sink.queries) != 2 {
		t.Fatalf("expected 2 slow queries, got %d", len(sink.queries))
	}
	run := reqid.ID(ctx)
	for _, got := range sink.queries {
		if got.Origin != "plugin_job:nightly" || got.RequestID != run || run == uuid.Nil {
			t.Fatalf("expected origin and the run's request id, got %+v", got)
		}
	}
	if other := reqid.ID(WithOrigin(context.Background(), "plugin_job:nightly")); other == run {
		t.Fatal("expected each run its own request id")
	}
}

// With PERF_MONITORING off the middleware no longer buffers, but it must still
// attribute queries, hand the browser the request id and report slow requests.
func TestMiddlewareReportsSlowRequestsWithoutMonitoring(t *testing.T) {
	sink := withSlowLog(t, Config{SlowQuery: time.Nanosecond, SlowRequest: time.Nanosecond})
	var want uuid.UUID
	router := chi.NewRouter()
	router.Use(func(next http.Handler) http.Handler { // stands in for handlers.RequestID
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := reqid.WithID(r.Context())
			want = reqid.ID(ctx)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	})
	router.Use(Middleware(false, 1, nil))
	router.Get("/parts/{id}", func(w http.ResponseWriter, r *http.Request) {
		runQuery(r.Context(), "select 1")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("hello"))
	})

	request := httptest.NewRequest(http.MethodGet, "/parts/7?tab=bom", nil)
	request.Header.Set("Datastar-Request", "true")
	request.Header.Set("Referer", "http://example.com/parts")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)

	if len(sink.requests) != 1 || len(sink.queries) != 1 {
		t.Fatalf("expected 1 slow request and 1 slow query, got %d and %d", len(sink.requests), len(sink.queries))
	}
	slow := sink.requests[0]
	if slow.Status != http.StatusCreated || slow.Bytes != 5 || slow.Route != "/parts/{id}" ||
		slow.Path != "/parts/7?tab=bom" || !slow.Datastar || slow.RoundTrips != 1 || slow.SlowQueries != 1 {
		t.Fatalf("unexpected slow request: %+v", slow)
	}
	if slow.RequestID != want || want == uuid.Nil {
		t.Fatalf("expected the request id set before perf, got %v want %v", slow.RequestID, want)
	}
	if sink.queries[0].RequestID != slow.RequestID {
		t.Fatalf("expected the query to join to its request, got %v vs %v", sink.queries[0].RequestID, slow.RequestID)
	}
}

// The actor set once auth ran reaches every consumer as the value it was given:
// the slow query, the slow request and the observer's finished request.
func TestActorReachesSlowRequestAndObserver(t *testing.T) {
	sink := withSlowLog(t, Config{SlowQuery: time.Nanosecond, SlowRequest: time.Nanosecond})
	recorder := observed(t)
	type appActor struct{ UserId uuid.UUID } // perf carries the app's own actor type
	actor := appActor{UserId: uuid.New()}
	router := chi.NewRouter()
	router.Use(Middleware(false, 1, nil))
	router.Get("/parts", func(w http.ResponseWriter, r *http.Request) {
		SetActor(r.Context(), actor)
		runQuery(r.Context(), "select 1")
	})

	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/parts", nil))
	if len(sink.requests) != 1 || len(sink.queries) != 1 || len(recorder.finished) != 1 {
		t.Fatalf("expected 1 slow request, 1 slow query and 1 observed request, got %d, %d and %d",
			len(sink.requests), len(sink.queries), len(recorder.finished))
	}
	for name, got := range map[string]any{
		"slow request":     sink.requests[0].Actor,
		"slow query":       sink.queries[0].Actor,
		"observed request": recorder.finished[0].Actor,
	} {
		if gotActor, ok := got.(appActor); !ok || gotActor != actor {
			t.Fatalf("expected actor %v on the %s, got %v", actor, name, got)
		}
	}
}

// File uploads and downloads take as long as the viewer's network does, so they
// never count as slow requests, but their slow queries still do.
func TestTransferRequestsAreNotSlowRequests(t *testing.T) {
	sink := withSlowLog(t, Config{SlowQuery: time.Nanosecond, SlowRequest: time.Nanosecond})
	router := chi.NewRouter()
	router.Use(Middleware(false, 1, nil))
	router.Get("/files/{id}/content", func(w http.ResponseWriter, r *http.Request) {
		MarkTransfer(r.Context())
		runQuery(r.Context(), "select 1")
	})

	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/files/7/content", nil))
	if len(sink.requests) != 0 || len(sink.queries) != 1 {
		t.Fatalf("expected 0 slow requests and 1 slow query, got %d and %d", len(sink.requests), len(sink.queries))
	}
}

// Outside the app router nothing set a request id, so perf gives the request one.
func TestMiddlewareGivesRequestsWithoutAnIdOne(t *testing.T) {
	sink := withSlowLog(t, Config{SlowQuery: time.Nanosecond, SlowRequest: time.Nanosecond})
	router := chi.NewRouter()
	router.Use(Middleware(false, 1, nil))
	router.Get("/", func(w http.ResponseWriter, r *http.Request) { runQuery(r.Context(), "select 1") })

	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	if len(sink.requests) != 1 || len(sink.queries) != 1 {
		t.Fatalf("expected 1 slow request and 1 slow query, got %d and %d", len(sink.requests), len(sink.queries))
	}
	if got := sink.requests[0].RequestID; got == uuid.Nil || sink.queries[0].RequestID != got {
		t.Fatalf("expected one generated request id on both, got %v and %v", got, sink.queries[0].RequestID)
	}
}

// A unit's slow queries are written once its last open transaction ends, so the
// write never holds a connection beside one of the unit's own.
func TestSlowQueriesWaitForTheUnitsLastTransaction(t *testing.T) {
	sink := withSlowLog(t, Config{SlowQuery: time.Nanosecond})
	ctx, _ := monitored(false)
	endOuter := TxScope(ctx)
	endInner := TxScope(ctx)
	runQuery(ctx, "select 1")
	endInner()
	if len(sink.batches) != 0 {
		t.Fatalf("wrote %d batches with a transaction still open", len(sink.batches))
	}
	endOuter()
	if len(sink.batches) != 1 || len(sink.queries) != 1 {
		t.Fatalf("expected 1 batch of 1 query once the last transaction ended, got %d batches, %d queries", len(sink.batches), len(sink.queries))
	}
	TxScope(ctx)()
	if len(sink.batches) != 1 {
		t.Fatal("wrote an empty batch")
	}
}

// Work outside any unit (startup, migrations) has nothing to hold its slow queries,
// so they are only logged.
func TestSlowQueriesOutsideAUnitAreOnlyLogged(t *testing.T) {
	sink := withSlowLog(t, Config{SlowQuery: time.Nanosecond})
	runTx(context.Background(), "select 1")
	if len(sink.batches) != 0 {
		t.Fatalf("expected nothing written, got %d batches", len(sink.batches))
	}
}

// WithOrigin inside a request doesn't start a unit of its own: the request's collects.
func TestWithOriginInsideARequestKeepsItsCollector(t *testing.T) {
	ctx, metrics := monitored(false)
	if pendingOf(WithOrigin(ctx, "hook")) != &metrics.slow {
		t.Fatal("expected the request's collector")
	}
}

func TestUnitKeepsItsSlowestQueries(t *testing.T) {
	var pending slowQueries
	total := MAX_SLOW_QUERIES_PER_UNIT + 5
	for i := range total {
		// slowest in the middle, so the ones kept are replaced in place
		pending.add(SlowQuery{Duration: time.Duration((i*7)%total+1) * time.Millisecond})
	}
	kept, dropped := pending.take()
	if len(kept) != MAX_SLOW_QUERIES_PER_UNIT || dropped != 5 {
		t.Fatalf("kept %d dropped %d, want %d and 5", len(kept), dropped, MAX_SLOW_QUERIES_PER_UNIT)
	}
	for i, query := range kept {
		if want := time.Duration(total-i) * time.Millisecond; query.Duration != want {
			t.Fatalf("kept[%d] = %s, want %s: the slowest, slowest first", i, query.Duration, want)
		}
	}
	if kept, dropped := pending.take(); len(kept) != 0 || dropped != 0 {
		t.Fatal("take left queries behind")
	}
}

func TestOneLineKeepsCharactersWhole(t *testing.T) {
	got := oneLine("select  'ééé'\n from x", 9)
	if got != "select 'é…" {
		t.Fatalf("got %q", got)
	}
}

func TestLogLimiterCapsLinesPerWindowAndCountsTheRest(t *testing.T) {
	var out bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(previous) })
	limiter := LogLimiter{Name: "TEST", Limit: 2, Window: time.Second}
	start := time.Now()
	for i := range 5 {
		limiter.Printf(start.Add(time.Duration(i)*time.Millisecond), "line %d", i)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || !strings.HasSuffix(lines[0], "line 0") || !strings.HasSuffix(lines[1], "line 1") {
		t.Fatalf("first window printed %q, want only lines 0 and 1", lines)
	}

	out.Reset()
	limiter.Printf(start.Add(time.Second), "line 5")
	lines = strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || !strings.HasSuffix(lines[0], "TEST: 3 lines not printed (at most 2 per 1s)") || !strings.HasSuffix(lines[1], "line 5") {
		t.Fatalf("next window printed %q, want the suppressed count then line 5", lines)
	}
}

func TestErrorLabelKeepsNoValues(t *testing.T) {
	pgErr := &pgconn.PgError{Code: "22P02", Message: `invalid input syntax for type uuid: "secret"`, TableName: "parts"}
	if got := errorLabel(fmt.Errorf("wrapped: %w", pgErr)); got != "SQLSTATE 22P02 table=parts" {
		t.Fatalf("got %q", got)
	}
	if got := errorLabel(fmt.Errorf("wrapped: %w", context.DeadlineExceeded)); got != "context deadline exceeded" {
		t.Fatalf("got %q", got)
	}
	if got := errorLabel(fmt.Errorf(`can't scan into dest[0]: parsing "secret": %w`, errors.New("invalid syntax"))); strings.Contains(got, "secret") {
		t.Fatalf("got %q", got)
	}
}
