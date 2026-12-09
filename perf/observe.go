package perf

import (
	"context"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	reqid "github.com/factorialhq/factor/request"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ---- local dev telemetry ----------------------------------------------------
//
// An Observer sees every request and every query, not only the slow ones, so a
// local dev telemetry page can show how many requests a click caused and how many
// round trips each one made. Set it only in local development: unset, the tracer
// and middleware skip all of this. It also captures argument
// values, which the slow log deliberately never does, so it must stay dev only.

// RequestEvent is one HTTP request as Middleware saw it. RequestStarted gets the
// identity fields, RequestFinished all of them.
type RequestEvent struct {
	ID         uuid.UUID
	Method     string
	Path       string
	Route      string
	At         time.Time
	Duration   time.Duration
	Status     int
	Bytes      int
	DB         time.Duration
	RoundTrips int64
	Actor      any // what SetActor got, nil when it was never called
	Datastar   bool
	Stream     bool // passed through Middleware unbuffered, e.g. a stream that ends only when the viewer leaves
}

// SegmentEvent is an in-process render inside a request (the page re-render after
// a write, see InternalRequestContext). Its queries carry its path as Segment.
type SegmentEvent struct {
	Unit     uuid.UUID
	Path     string
	At       time.Time
	Duration time.Duration
}

// QueryEvent is one statement. Unit is the request it ran for, or the background
// run's request ID (see WithOrigin); uuid.Nil outside both (startup, migrations).
type QueryEvent struct {
	Unit     uuid.UUID
	Origin   string
	Cause    uuid.UUID // the request that started this background work, see WithCause
	Segment  string
	At       time.Time
	Duration time.Duration
	SQL      string // the shape, see WithShape
	SQLHash  string
	Sent     string // the text sent, when it isn't SQL: the one Args fit
	SentHash string
	Args     []string // SQL literals, truncated
	Rows     int64    // -1 when unknown
	Err      string
	Site     string // first app frame that ran it, "data/d_parts.go:120 data.PartsGet"
	Via      string // the frame that called Site
}

type Observer interface {
	// Records says whether a request is worth showing at all (not assets, not the
	// telemetry page itself).
	Records(request *http.Request) bool
	RequestStarted(request *http.Request, event RequestEvent)
	RequestFinished(event RequestEvent)
	Segment(event SegmentEvent)
	Query(event QueryEvent)
}

type observerBox struct{ Observer }

var observer atomic.Pointer[observerBox]

// SetObserver installs o for every request and query from now on. nil removes it.
func SetObserver(o Observer) {
	if o == nil {
		observer.Store(nil)
		return
	}
	observer.Store(&observerBox{o})
}

func currentObserver() Observer {
	if box := observer.Load(); box != nil {
		return box.Observer
	}
	return nil
}

type causeKey struct{}
type segmentKey struct{}

// WithCause marks background work a request set off (a fast lane publish after a
// write), so the telemetry page shows it under that request.
func WithCause(ctx context.Context, cause uuid.UUID) context.Context {
	if cause == uuid.Nil {
		return ctx
	}
	return context.WithValue(ctx, causeKey{}, cause)
}

func causeOf(ctx context.Context) uuid.UUID {
	cause, _ := ctx.Value(causeKey{}).(uuid.UUID)
	return cause
}

// UnitOf is the request or background run doing ctx's work, what WithCause takes.
// An internal render may get a request ID of its own from the app's middleware, but
// shares its parent's metrics, so the metrics' ID wins. uuid.Nil outside any.
func UnitOf(ctx context.Context) uuid.UUID {
	if metrics, ok := ctx.Value(requestMetricsKey{}).(*requestMetrics); ok && metrics.requestID != uuid.Nil {
		return metrics.requestID
	}
	return reqid.ID(ctx)
}

func segmentOf(ctx context.Context) string {
	segment, _ := ctx.Value(segmentKey{}).(string)
	return segment
}

// observeInternal runs an in-process render as a segment of its parent request.
func observeInternal(obs Observer, next http.Handler, writer http.ResponseWriter, request *http.Request) {
	path := request.URL.RequestURI()
	started := time.Now()
	next.ServeHTTP(writer, request.WithContext(context.WithValue(request.Context(), segmentKey{}, path)))
	obs.Segment(SegmentEvent{Unit: UnitOf(request.Context()), Path: path, At: started, Duration: time.Since(started)})
}

// observeRequest reports the request's start and returns what reports its end,
// or nil when there is no observer or it doesn't record this request.
func observeRequest(request *http.Request, metrics *requestMetrics, stream bool) func(total time.Duration, status int, bytes int) {
	obs := currentObserver()
	if obs == nil || !obs.Records(request) {
		return nil
	}
	started := time.Now()
	event := RequestEvent{
		ID:       metrics.requestID,
		Method:   request.Method,
		Path:     request.URL.RequestURI(),
		At:       started,
		Datastar: request.Header.Get("Datastar-Request") != "",
		Stream:   stream,
	}
	obs.RequestStarted(request, event)
	return func(total time.Duration, status int, bytes int) {
		if total <= 0 {
			total = time.Since(started)
		}
		if routeCtx := chi.RouteContext(request.Context()); routeCtx != nil {
			event.Route = routeCtx.RoutePattern()
		}
		event.Duration = total
		event.Status = status
		event.Bytes = bytes
		metrics.mu.Lock()
		event.DB = min(metrics.dbTime, total)
		event.RoundTrips = metrics.roundTrips
		event.Actor = metrics.actor
		metrics.mu.Unlock()
		obs.RequestFinished(event)
	}
}

// MAX_OBSERVED_ARG_LENGTH truncates each argument literal; a pasted document or a
// file's bytes would otherwise be kept per query.
const MAX_OBSERVED_ARG_LENGTH = 200

// formatArgs renders arguments as SQL literals so a statement can be pasted into
// psql with them inlined. Best effort: anything unusual is quoted as text.
func formatArgs(args []any) []string {
	if len(args) == 0 {
		return nil
	}
	formatted := make([]string, len(args))
	for i, arg := range args {
		formatted[i] = truncateArg(sqlLiteral(arg))
	}
	return formatted
}

// sqlLiteral cuts long strings and bytes before quoting or encoding them, so a
// large value isn't rendered whole only for truncateArg to drop most of it.
func sqlLiteral(arg any) string {
	switch value := arg.(type) {
	case nil:
		return "NULL"
	case bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return fmt.Sprint(value)
	case string:
		return quoteLiteral(value[:min(len(value), MAX_OBSERVED_ARG_LENGTH+1)])
	case []byte:
		return fmt.Sprintf(`'\x%x'`, value[:min(len(value), MAX_OBSERVED_ARG_LENGTH/2)])
	case time.Time:
		return quoteLiteral(value.Format(time.RFC3339Nano))
	case fmt.Stringer:
		return quoteLiteral(value.String())
	case []string:
		items := make([]string, len(value))
		for i, item := range value {
			items[i] = quoteLiteral(item)
		}
		return "ARRAY[" + strings.Join(items, ",") + "]"
	case []uuid.UUID:
		items := make([]string, len(value))
		for i, item := range value {
			items[i] = quoteLiteral(item.String())
		}
		return "ARRAY[" + strings.Join(items, ",") + "]::uuid[]"
	default:
		return quoteLiteral(fmt.Sprintf("%v", value))
	}
}

func quoteLiteral(text string) string {
	return "'" + strings.ReplaceAll(text, "'", "''") + "'"
}

func truncateArg(text string) string {
	if len(text) <= MAX_OBSERVED_ARG_LENGTH {
		return text
	}
	cut := MAX_OBSERVED_ARG_LENGTH
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "…"
}

// CallSites says which frames a QueryEvent's Site and Via name: functions under App, a module path prefix
// ("example.com/app/"), except Plumbing, function prefixes of the app's own database helpers that only pass a
// query along ("example.com/app/internal/utils."). perf, psql and pgtx are always skipped. An empty App leaves Site and Via
// empty.
type CallSites struct {
	App      string
	Plumbing []string
}

// callSite finds the first frame of app code above the database plumbing, and the
// frame that called it. For an N+1, Site or Via is the loop.
func callSite() (site string, via string) {
	sites := currentConfig().CallSites
	if sites.App == "" {
		return "", ""
	}
	var pcs [32]uintptr
	n := runtime.Callers(3, pcs[:])
	frames := runtime.CallersFrames(pcs[:n])
	for {
		frame, more := frames.Next()
		if isAppFrame(frame.Function, sites) {
			if site == "" {
				site = formatFrame(frame)
			} else {
				via = formatFrame(frame)
				return site, via
			}
		}
		if !more {
			return site, via
		}
	}
}

// pkgPlumbing is the database plumbing in this repository's own packages.
var pkgPlumbing = []string{
	"github.com/factorialhq/factor/perf.",
	"github.com/factorialhq/factor/psql.",
	"github.com/factorialhq/factor/pgtx.",
}

func isAppFrame(function string, sites CallSites) bool {
	if sites.App == "" || !strings.HasPrefix(function, sites.App) {
		return false
	}
	for _, plumbing := range [][]string{pkgPlumbing, sites.Plumbing} {
		for _, prefix := range plumbing {
			if strings.HasPrefix(function, prefix) {
				return false
			}
		}
	}
	return true
}

// formatFrame is "data/d_parts.go:120 data.PartsGet": the path relative to the first
// internal/ directory when it has one, and the function's package without its path.
func formatFrame(frame runtime.Frame) string {
	file := frame.File
	if i := strings.Index(file, "/internal/"); i >= 0 {
		file = file[i+len("/internal/"):]
	}
	function := frame.Function
	if i := strings.LastIndex(function, "/"); i >= 0 {
		function = function[i+1:]
	}
	return fmt.Sprintf("%s:%d %s", file, frame.Line, function)
}

func observeQuery(ctx context.Context, started queryStarted, sql string, elapsed time.Duration, data pgx.TraceQueryEndData) {
	obs := currentObserver()
	if obs == nil {
		return
	}
	event := QueryEvent{
		Unit:     UnitOf(ctx),
		Origin:   originOf(ctx),
		Cause:    causeOf(ctx),
		Segment:  segmentOf(ctx),
		At:       started.at,
		Duration: elapsed,
		SQL:      sql,
		SQLHash:  hashSQL(sql),
		Args:     started.args,
		Rows:     -1,
		Site:     started.site,
		Via:      started.via,
	}
	if started.sql != sql {
		event.Sent = started.sql
		event.SentHash = hashSQL(started.sql)
	}
	if data.Err != nil {
		event.Err = errorLabel(data.Err)
	} else {
		event.Rows = data.CommandTag.RowsAffected()
	}
	obs.Query(event)
}
