package perf

import (
	"context"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"

	reqid "github.com/factorialhq/factor/request"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type recordingObserver struct {
	mu       sync.Mutex
	started  []RequestEvent
	finished []RequestEvent
	segments []SegmentEvent
	queries  []QueryEvent
}

func (o *recordingObserver) Records(request *http.Request) bool {
	return request.URL.Path != "/public/x"
}
func (o *recordingObserver) RequestStarted(_ *http.Request, event RequestEvent) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.started = append(o.started, event)
}
func (o *recordingObserver) RequestFinished(event RequestEvent) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.finished = append(o.finished, event)
}
func (o *recordingObserver) Segment(event SegmentEvent) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.segments = append(o.segments, event)
}
func (o *recordingObserver) Query(event QueryEvent) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.queries = append(o.queries, event)
}

// not parallel: the observer is process wide
func observed(t *testing.T) *recordingObserver {
	recorder := &recordingObserver{}
	SetObserver(recorder)
	t.Cleanup(func() { SetObserver(nil) })
	return recorder
}

func tracedQuery(ctx context.Context, sql string, args ...any) {
	tracer := Tracer{}
	ctx = tracer.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{SQL: sql, Args: args})
	tracer.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{CommandTag: pgconn.NewCommandTag("SELECT 1")})
}

func TestObserverSeesEveryQueryOfARequestAndItsRerender(t *testing.T) {
	recorder := observed(t)
	var inner http.Handler
	handler := Middleware(false, 1, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if IsInternalRequest(r.Context()) {
			tracedQuery(r.Context(), "select rerender")
			return
		}
		tracedQuery(r.Context(), "select 1 where id = $1", uuid.Nil, "it's")
		tracedQuery(r.Context(), "select 2")
		internal := httptest.NewRequest(http.MethodGet, "/page", nil).WithContext(InternalRequestContext(r.Context()))
		inner.ServeHTTP(httptest.NewRecorder(), internal)
	}))
	inner = handler

	request := httptest.NewRequest(http.MethodPost, "/write", nil)
	request = request.WithContext(reqid.WithID(request.Context()))
	handler.ServeHTTP(httptest.NewRecorder(), request)

	if len(recorder.started) != 1 || len(recorder.finished) != 1 {
		t.Fatalf("expected one request, the re-render being a segment of it, got %d started and %d finished", len(recorder.started), len(recorder.finished))
	}
	id := recorder.finished[0].ID
	if recorder.finished[0].RoundTrips != 3 || recorder.finished[0].Status != http.StatusOK {
		t.Fatalf("expected 3 round trips and a 200, got %+v", recorder.finished[0])
	}
	if len(recorder.queries) != 3 {
		t.Fatalf("expected 3 queries, got %d", len(recorder.queries))
	}
	for _, q := range recorder.queries {
		if q.Unit != id {
			t.Fatalf("expected every query under request %s, got %s for %q", id, q.Unit, q.SQL)
		}
	}
	if got := recorder.queries[0].Args; len(got) != 2 || got[0] != "'00000000-0000-0000-0000-000000000000'" || got[1] != "'it''s'" {
		t.Fatalf("expected arguments as SQL literals, got %v", got)
	}
	if recorder.queries[2].Segment != "/page" || len(recorder.segments) != 1 || recorder.segments[0].Unit != id {
		t.Fatalf("expected the re-render's query in a /page segment of the request, got %+v and %+v", recorder.queries[2], recorder.segments)
	}
}

func TestCallSitesSkipTheDatabasePlumbing(t *testing.T) {
	sites := CallSites{App: "example.com/app/", Plumbing: []string{"example.com/app/internal/utils.", "example.com/app/internal/codegen/"}}
	for function, app := range map[string]bool{
		"example.com/app/internal/data.PartsGet":                  true,
		"example.com/app/internal/handlers.(*AppHandler).GetPart": true,
		"example.com/app/internal/utils.WithTx[...]":              false,
		"example.com/app/internal/codegen/dbgen.PartsInsert":      false,
		"github.com/factorialhq/factor/psql.Scan[...]":            false,
		"github.com/jackc/pgx/v5.(*Conn).Query":                   false,
	} {
		if isAppFrame(function, sites) != app {
			t.Errorf("expected isAppFrame(%q) to be %v", function, app)
		}
	}
	if isAppFrame("example.com/app/internal/data.PartsGet", CallSites{}) {
		t.Error("expected no app frames without CallSites.App")
	}
	// An app whose module holds these packages (Factorial's) still skips the plumbing among them.
	parent := strings.TrimSuffix(pkgPlumbing[0], "perf.")
	for function, app := range map[string]bool{
		parent + "live.(*Loop).poll":           true,
		parent + "psql.Scan[...]":              false,
		parent + "pgtx.run[...]":               false,
		parent + "perf.Tracer.TraceQueryStart": false,
	} {
		if isAppFrame(function, CallSites{App: parent}) != app {
			t.Errorf("expected isAppFrame(%q) to be %v", function, app)
		}
	}
}

func TestFormatFrameIsRelativeToInternal(t *testing.T) {
	frame := runtime.Frame{File: "/home/dev/app/server/internal/data/d_parts.go", Line: 120, Function: "example.com/app/internal/data.PartsGet"}
	if got := formatFrame(frame); got != "data/d_parts.go:120 data.PartsGet" {
		t.Fatalf("expected the path relative to internal/ and the bare package, got %q", got)
	}
}

func TestObserverSkipsWhatItDoesNotRecord(t *testing.T) {
	recorder := observed(t)
	handler := Middleware(false, 1, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/public/x", nil))
	if len(recorder.started) != 0 {
		t.Fatal("expected an asset request not to be recorded")
	}
}

// The app's passthrough and upgraded connections are streams: never buffered, so no Server-Timing.
func TestPassthroughRequestsAreStreams(t *testing.T) {
	recorder := observed(t)
	handler := Middleware(true, 1, func(r *http.Request) bool { return r.URL.Path == "/stream" })(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	serve := func(request *http.Request) string {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response.Header().Get("Server-Timing")
	}
	upgrade := httptest.NewRequest(http.MethodGet, "/socket", nil)
	upgrade.Header.Set("Connection", "Upgrade")
	if serve(httptest.NewRequest(http.MethodGet, "/page", nil)) == "" {
		t.Fatal("expected a buffered request to get Server-Timing")
	}
	if got := serve(httptest.NewRequest(http.MethodGet, "/stream", nil)) + serve(upgrade); got != "" {
		t.Fatalf("expected streams to pass through unbuffered, got Server-Timing %q", got)
	}
	if len(recorder.started) != 3 || recorder.started[0].Stream || !recorder.started[1].Stream || !recorder.started[2].Stream {
		t.Fatalf("expected only the passthrough and upgraded requests to be streams, got %+v", recorder.started)
	}
}

func TestBackgroundQueriesCarryTheirCause(t *testing.T) {
	recorder := observed(t)
	cause := uuid.New()
	ctx := reqid.WithID(WithCause(WithOrigin(context.Background(), "fastlane"), cause))
	tracedQuery(ctx, "select cells")
	if len(recorder.queries) != 1 || recorder.queries[0].Cause != cause || recorder.queries[0].Origin != "fastlane" {
		t.Fatalf("expected the cause and origin on the query, got %+v", recorder.queries)
	}
}

func TestUntrackedQueriesAreNotObserved(t *testing.T) {
	recorder := observed(t)
	tracedQuery(Untracked(context.Background()), "insert into slow_queries")
	if len(recorder.queries) != 0 {
		t.Fatal("expected perf's own bookkeeping to stay out of the telemetry")
	}
}

func TestNoObserverMeansNoQueryCapture(t *testing.T) {
	SetObserver(nil)
	ctx := context.Background()
	got := Tracer{}.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{SQL: "select 1"})
	if got != ctx {
		t.Fatal("expected an untouched context outside any request with no observer and no slow log")
	}
}
