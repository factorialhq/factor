package perf

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	reqid "github.com/factorialhq/factor/request"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type requestMetricsKey struct{}
type queryStartedKey struct{}
type internalRequestKey struct{}
type originKey struct{}
type shapeKey struct{}
type untrackedKey struct{}
type pendingKey struct{}

type internalRequestContext struct {
	context.Context
	metrics *requestMetrics
}

func (ctx internalRequestContext) Value(key any) any {
	switch key.(type) {
	case internalRequestKey:
		return true
	case requestMetricsKey:
		if ctx.metrics != nil {
			return ctx.metrics
		}
	}
	return nil
}

// InternalRequestContext preserves cancellation and parent measurements for an
// in-process router request without carrying routing or other request values.
func InternalRequestContext(parent context.Context) context.Context {
	metrics, _ := parent.Value(requestMetricsKey{}).(*requestMetrics)
	return internalRequestContext{Context: parent, metrics: metrics}
}

func IsInternalRequest(ctx context.Context) bool {
	internal, _ := ctx.Value(internalRequestKey{}).(bool)
	return internal
}

// untrackedContext hides the request metrics from the tracer so perf's own
// bookkeeping queries are not counted as the request's round trips. Inflating
// that count would corrupt the N+1 signal the readout exists to give. It also
// turns off slow-query capture, so the slow log's own inserts and prunes can
// never enqueue themselves.
type untrackedContext struct {
	context.Context
}

func (ctx untrackedContext) Value(key any) any {
	switch key.(type) {
	case requestMetricsKey, pendingKey:
		return nil
	case untrackedKey:
		return true
	}
	return ctx.Context.Value(key)
}

// Untracked returns a context whose queries perf neither counts nor slow-logs.
// The slow log recorder runs its own database work under it.
func Untracked(ctx context.Context) context.Context {
	return untrackedContext{Context: ctx}
}

func isUntracked(ctx context.Context) bool {
	untracked, _ := ctx.Value(untrackedKey{}).(bool)
	return untracked
}

// WithOrigin labels database work that runs outside any HTTP request (live
// subscription pollers, plugin jobs, maintenance) so its slow queries say where
// they came from. It also makes that work a unit its slow queries are collected
// for, as Middleware does for a request: without one they are only logged. Call
// it once per run (a tick, a job), so each run gets a request ID of its own.
func WithOrigin(ctx context.Context, origin string) context.Context {
	ctx = reqid.WithID(context.WithValue(ctx, originKey{}, origin))
	if pendingOf(ctx) == nil {
		ctx = context.WithValue(ctx, pendingKey{}, &slowQueries{})
	}
	return ctx
}

func originOf(ctx context.Context) string {
	origin, _ := ctx.Value(originKey{}).(string)
	return origin
}

// WithShape attaches the query builder's rendering of a statement's shape (psql.Shape) to
// the context it runs under. The builder renders one $n per list item and per inserted row,
// so the sent text changes with the argument count; the shape folds those lists and masks
// literals, so a statement keeps one sql_hash. render is only called if the query is slow,
// or for every query when an Observer is set.
func WithShape(ctx context.Context, render func() string) context.Context {
	if currentConfig().SlowQuery <= 0 && currentObserver() == nil {
		return ctx
	}
	return context.WithValue(ctx, shapeKey{}, render)
}

// statementText is the shape from WithShape, or the sent text for queries that didn't
// come from the query builder (migrations, set_config and the like, all fixed text).
// Rendering the shape is diagnostics: if it panics, the sent text is kept instead of
// failing the query's request.
func statementText(ctx context.Context, sent string) (text string) {
	render, ok := ctx.Value(shapeKey{}).(func() string)
	if !ok {
		return sent
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			log.Printf("perf: rendering a statement shape panicked: %v", recovered)
			text = sent
		}
	}()
	return render()
}

// ---- always-on slow log -----------------------------------------------------

// Config holds the thresholds the always-on slow log compares against. A zero
// threshold disables that capture.
type Config struct {
	SlowQuery   time.Duration
	SlowRequest time.Duration
	SlowClient  time.Duration
	Sink        Sink      // where slow items go besides the log; nil keeps them in the log only
	CallSites   CallSites // which frames an Observer's queries name as their call site
}

// SlowQuery is one statement that ran longer than Config.SlowQuery. It carries
// the statement text with $n placeholders, as the query builder's shape when the
// query came from it (see WithShape), and never the arguments.
type SlowQuery struct {
	At           time.Time
	Duration     time.Duration
	SQL          string
	SQLHash      string
	ArgCount     int
	RowsAffected int64 // -1 when unknown
	Err          string
	RequestID    uuid.UUID // request.ID of the query's context, uuid.Nil when it has none
	Method       string
	Path         string
	Origin       string
	Actor        any // what SetActor got, nil when the query's request had none
}

// MAX_SLOW_QUERIES_PER_UNIT caps the slow queries one unit of work keeps between writes.
// The slowest are kept; the rest are counted in Batch.Dropped.
const MAX_SLOW_QUERIES_PER_UNIT = 20

// SlowRequest is one finished HTTP request that ran longer than Config.SlowRequest.
type SlowRequest struct {
	At          time.Time
	Duration    time.Duration
	DB          time.Duration
	Transaction time.Duration
	RoundTrips  int64
	SlowQueries int64
	RequestID   uuid.UUID
	Method      string
	Path        string
	Route       string
	Referer     string
	UserAgent   string
	Status      int
	Bytes       int
	Datastar    bool
	Actor       any // what SetActor got, nil when it was never called
}

// Batch is what one unit of work (a request, a job run, a poller tick) has to store:
// its slow request, if it was one, and the slow queries it ran since the last write.
type Batch struct {
	Request *SlowRequest
	Queries []SlowQuery // slowest first
	Dropped int         // slow queries past MAX_SLOW_QUERIES_PER_UNIT, counted but not kept
}

// Sink stores slow items. Write is called on the goroutine that did the work, once
// every transaction it had open has ended and handed its connection back, so a
// write may take a connection of its own without a unit ever holding two. It
// blocks that goroutine, so implementations must bound how long.
type Sink interface {
	Write(Batch)
}

// config is set once at startup, then only read.
var config atomic.Pointer[Config]

// Configure replaces the whole config: a field left zero turns its part off (CallSites included).
func Configure(cfg Config) {
	config.Store(&cfg)
}

func currentConfig() Config {
	if cfg := config.Load(); cfg != nil {
		return *cfg
	}
	return Config{}
}

// ClientThreshold is what the browser compares its own load timings against.
// Zero keeps the client watcher inert.
func ClientThreshold() time.Duration {
	return currentConfig().SlowClient
}

// SetActor records who is making the current request once auth has resolved
// it, as a value of the app's own actor type: perf only carries it to the
// Sink and the Observer, which type-assert it back. A no-op outside a request.
func SetActor(ctx context.Context, actor any) {
	metrics, ok := ctx.Value(requestMetricsKey{}).(*requestMetrics)
	if !ok {
		return
	}
	metrics.mu.Lock()
	metrics.actor = actor
	metrics.mu.Unlock()
}

// MarkTransfer exempts the current request from the slow request threshold.
// Handlers that stream a file body in or out call it: their duration is the
// viewer's network, not the app. Their slow queries are still logged.
// A no-op outside a request.
func MarkTransfer(ctx context.Context) {
	metrics, ok := ctx.Value(requestMetricsKey{}).(*requestMetrics)
	if !ok {
		return
	}
	metrics.mu.Lock()
	metrics.transfer = true
	metrics.mu.Unlock()
}

func hashSQL(sql string) string {
	sum := sha256.Sum256([]byte(sql))
	return hex.EncodeToString(sum[:8])
}

type requestMetrics struct {
	mu                  sync.Mutex
	dbTime              time.Duration
	transactionDuration time.Duration
	roundTrips          int64
	slowQueries         int64
	// Request identity, filled by Middleware for every request so the tracer
	// can attribute a slow query, and by SetActor once auth ran.
	requestID uuid.UUID
	method    string
	path      string
	actor     any
	transfer  bool // set by MarkTransfer
	// ioSampled is decided once per request in Middleware. pageIO sums every
	// transaction of a sampled request, and is only reported when all of them
	// were measured cleanly.
	ioSampled        bool
	pageIO           databaseIO
	ioMeasured       bool
	ioUnattributable bool
	// ioOverhead is time spent reading pg_stat_statements for pageIO. It is
	// subtracted from the request total, otherwise sampled requests would show
	// it as Go time.
	ioOverhead time.Duration
	slow       slowQueries // this request's slow queries, until its transactions end
}

// slowQueries holds a unit of work's slow queries while its transactions are open.
// open counts those transactions: the queries go to the sink when the last one ends.
type slowQueries struct {
	mu      sync.Mutex
	open    int
	kept    []SlowQuery
	dropped int
}

// add keeps the MAX_SLOW_QUERIES_PER_UNIT slowest, so a unit that runs hundreds of
// slow statements can't hold them all in memory.
func (p *slowQueries) add(query SlowQuery) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.kept) < MAX_SLOW_QUERIES_PER_UNIT {
		p.kept = append(p.kept, query)
		return
	}
	p.dropped++
	fastest := 0
	for i := range p.kept {
		if p.kept[i].Duration < p.kept[fastest].Duration {
			fastest = i
		}
	}
	if query.Duration > p.kept[fastest].Duration {
		p.kept[fastest] = query
	}
}

func (p *slowQueries) take() ([]SlowQuery, int) {
	p.mu.Lock()
	kept, dropped := p.kept, p.dropped
	p.kept, p.dropped = nil, 0
	p.mu.Unlock()
	slices.SortStableFunc(kept, func(a, b SlowQuery) int { return cmp.Compare(b.Duration, a.Duration) })
	return kept, dropped
}

// pendingOf finds the collector of ctx's unit of work: its request's, or the one
// WithOrigin attached. Untracked contexts have none.
func pendingOf(ctx context.Context) *slowQueries {
	if metrics, ok := ctx.Value(requestMetricsKey{}).(*requestMetrics); ok {
		return &metrics.slow
	}
	pending, _ := ctx.Value(pendingKey{}).(*slowQueries)
	return pending
}

// TxScope marks a transaction open in ctx's unit of work and returns what ends it.
// utils.WithTx runs that once the transaction's connection is back in the pool;
// when it was the unit's last open transaction, the slow queries collected so far
// go to the sink. So the write never holds a connection beside the unit's own,
// and it happens whether the transaction committed, rolled back or panicked.
func TxScope(ctx context.Context) func() {
	pending := pendingOf(ctx)
	if pending == nil {
		return func() {}
	}
	pending.mu.Lock()
	pending.open++
	pending.mu.Unlock()
	return func() {
		pending.mu.Lock()
		pending.open--
		last := pending.open == 0
		pending.mu.Unlock()
		if last {
			writeBatch(Batch{}, pending)
		}
	}
}

// writeBatch adds pending's slow queries to batch and hands it to the sink, if there
// is anything to store.
func writeBatch(batch Batch, pending *slowQueries) {
	batch.Queries, batch.Dropped = pending.take()
	if batch.Request == nil && len(batch.Queries) == 0 && batch.Dropped == 0 {
		return
	}
	if sink := currentConfig().Sink; sink != nil {
		sink.Write(batch)
	}
}

type queryStarted struct {
	at       time.Time
	sql      string
	argCount int
	// set only when an Observer is
	observed bool
	args     []string
	site     string
	via      string
}

// Tracer attributes pgx calls to a request through the context already passed
// to every data operation. A single tracer is safe for the whole pool.
type Tracer struct{}

// TrackTransaction records the time spent inside a database transaction for
// the current monitored request. It is intentionally separate from query time:
// transaction duration also includes BEGIN, COMMIT, and non-query work.
func TrackTransaction(ctx context.Context) func() {
	metrics, ok := ctx.Value(requestMetricsKey{}).(*requestMetrics)
	if !ok {
		return func() {}
	}
	started := time.Now()
	return func() {
		metrics.mu.Lock()
		metrics.transactionDuration += time.Since(started)
		metrics.mu.Unlock()
	}
}

func (Tracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	metrics, ok := ctx.Value(requestMetricsKey{}).(*requestMetrics)
	if ok {
		metrics.mu.Lock()
		metrics.roundTrips++
		metrics.mu.Unlock()
	}
	slowLogging := currentConfig().SlowQuery > 0 && !isUntracked(ctx)
	observing := currentObserver() != nil && !isUntracked(ctx)
	if !ok && !slowLogging && !observing {
		return ctx
	}
	started := queryStarted{sql: data.SQL, argCount: len(data.Args)}
	if observing {
		started.observed = true
		started.args = formatArgs(data.Args)
		started.site, started.via = callSite()
	}
	// last, so the observer's own work isn't timed as the query's
	started.at = time.Now()
	return context.WithValue(ctx, queryStartedKey{}, started)
}

func (Tracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	started, startedOK := ctx.Value(queryStartedKey{}).(queryStarted)
	if !startedOK {
		return
	}
	elapsed := time.Since(started.at)
	metrics, ok := ctx.Value(requestMetricsKey{}).(*requestMetrics)
	if ok {
		metrics.mu.Lock()
		metrics.dbTime += elapsed
		metrics.mu.Unlock()
	}
	cfg := currentConfig()
	sql := ""
	if started.observed {
		sql = statementText(ctx, started.sql)
		observeQuery(ctx, started, sql, elapsed, data)
	}
	if cfg.SlowQuery <= 0 || elapsed < cfg.SlowQuery || isUntracked(ctx) {
		return
	}
	if sql == "" {
		sql = statementText(ctx, started.sql)
	}
	slow := SlowQuery{
		At:           started.at,
		Duration:     elapsed,
		SQL:          sql,
		SQLHash:      hashSQL(sql),
		ArgCount:     started.argCount,
		RowsAffected: -1,
		Origin:       originOf(ctx),
	}
	if data.Err != nil {
		slow.Err = errorLabel(data.Err)
	} else {
		slow.RowsAffected = data.CommandTag.RowsAffected()
	}
	// Read from the query's context, not the metrics, so background work
	// (plugin jobs, hooks, subscriptions) is attributed to its execution too.
	slow.RequestID = reqid.ID(ctx)
	if ok {
		metrics.mu.Lock()
		metrics.slowQueries++
		slow.Method = metrics.method
		slow.Path = metrics.path
		slow.Actor = metrics.actor
		metrics.mu.Unlock()
	}
	slowQueryLog.Printf(time.Now(), "SLOW QUERY %s  %s %s  req=%s origin=%q  %s", formatDuration(elapsed), slow.Method, slow.Path, slow.RequestID, slow.Origin, oneLine(slow.SQL, 200))
	// Held until the unit's transactions end (TxScope). Work outside any unit
	// (startup, migrations) is only logged.
	if pending := pendingOf(ctx); pending != nil {
		pending.add(slow)
	}
}

// errorLabel describes a failed statement without its values. A Postgres error's
// message can quote them ("invalid input syntax for type uuid: ..."), so only the
// SQLSTATE and the names of what it hit are kept. Other errors are reduced to a
// class: pgx encode and scan errors can quote values too (`parsing "..."`), and
// since the clock runs while rows are read, a failed scan can be the slow one.
func errorLabel(err error) string {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			return "context deadline exceeded"
		case errors.Is(err, context.Canceled):
			return "context canceled"
		default:
			return fmt.Sprintf("driver error %T", err)
		}
	}
	label := "SQLSTATE " + pgErr.Code
	for _, part := range []struct{ name, value string }{
		{"table", pgErr.TableName}, {"column", pgErr.ColumnName}, {"constraint", pgErr.ConstraintName},
	} {
		if part.value != "" {
			label += " " + part.name + "=" + part.value
		}
	}
	return label
}

// When the database itself is slow every query is, and one line per query would
// bury everything else in the log. The sink still gets every one it can take.
var slowQueryLog = LogLimiter{Name: "SLOW QUERY", Limit: SLOW_LOG_LINE_LIMIT, Window: SLOW_LOG_LINE_WINDOW}

// Same for requests: when the database stalls every request is slow too.
var slowRequestLog = LogLimiter{Name: "SLOW REQUEST", Limit: SLOW_LOG_LINE_LIMIT, Window: SLOW_LOG_LINE_WINDOW}

const (
	SLOW_LOG_LINE_LIMIT  = 20
	SLOW_LOG_LINE_WINDOW = 10 * time.Second
)

// LogLimiter prints at most Limit lines per Window. Lines past that are
// counted, and the count is printed when the next window opens.
type LogLimiter struct {
	Name   string
	Limit  int
	Window time.Duration

	mu         sync.Mutex
	opened     time.Time
	printed    int
	suppressed int
}

func (l *LogLimiter) Printf(now time.Time, format string, args ...any) {
	l.mu.Lock()
	suppressed := 0
	if now.Sub(l.opened) >= l.Window {
		suppressed = l.suppressed
		l.opened, l.printed, l.suppressed = now, 0, 0
	}
	allowed := l.printed < l.Limit
	if allowed {
		l.printed++
	} else {
		l.suppressed++
	}
	l.mu.Unlock()
	if suppressed > 0 {
		log.Printf("%s: %d lines not printed (at most %d per %s)", l.Name, suppressed, l.Limit, l.Window)
	}
	if allowed {
		log.Printf(format, args...)
	}
}

func oneLine(text string, max int) string {
	text = strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(text) > max {
		return string([]rune(text)[:max]) + "…"
	}
	return text
}

type databaseIO struct {
	hits  int64
	reads int64
}

// transactionsInFlight counts transactions in flight, and transactionStarts
// counts every one ever begun. Both include transactions outside monitored
// requests (plugin jobs, subscriptions, startup), since those move the same
// database-wide counters. pg_stat_statements
// sums buffer counters across the whole database, so a before/after delta only
// belongs to this request when nothing else ran in between. The in-flight count
// alone misses a transaction that starts and finishes inside ours; the start
// count catches it.
var transactionsInFlight atomic.Int64
var transactionStarts atomic.Int64

// Reading the counters means aggregating the whole pg_stat_statements view,
// which costs ~20ms once it fills up (it holds pg_stat_statements.max entries,
// 5000 by default). Twice per transaction that dominates everything else the
// readout measures, so outside local dev only 1 request in
// config.PerfIOSampleEvery pays for it. Local dev samples every request: the
// cost is fine there, and its one connection pool serializes transactions, so
// nearly every read is attributable. Sampling is per request, so a sampled
// request measures every one of its transactions.
var ioSampleCounter atomic.Int64

func ioSampled(counter *atomic.Int64, every int) bool {
	return counter.Add(1)%int64(max(1, every)) == 0
}

func readConnIO(ctx context.Context, conn *pgxpool.Conn, metrics *requestMetrics) (databaseIO, bool) {
	started := time.Now()
	defer func() {
		metrics.mu.Lock()
		metrics.ioOverhead += time.Since(started)
		metrics.mu.Unlock()
	}()
	// No timeout of its own: pgx closes a connection whose query hits a
	// deadline, and this is the request's connection, so a slow read would
	// fail the request. The request context still bounds it.
	var io databaseIO
	err := conn.QueryRow(untrackedContext{Context: ctx}, `
		select
			coalesce(sum(shared_blks_hit), 0)::bigint,
			coalesce(sum(shared_blks_read), 0)::bigint
		from app.pg_stat_statements
		where dbid = (select oid from pg_database where datname = current_database())
	`).Scan(&io.hits, &io.reads)
	return io, err == nil
}

// TrackConnIO records buffer counters around the request's own transaction, on
// the connection it already holds, so monitoring never acquires a connection of
// its own. It only reads the counters when this request is monitored and
// sampled, but counts every transaction so overlap is always seen.
func TrackConnIO(ctx context.Context, conn *pgxpool.Conn) func() {
	return trackIO(ctx, func(metrics *requestMetrics) (databaseIO, bool) {
		return readConnIO(ctx, conn, metrics)
	})
}

// trackIO is TrackConnIO with the read swappable, so the attribution rules can
// be tested without a database.
func trackIO(ctx context.Context, read func(*requestMetrics) (databaseIO, bool)) func() {
	// Counted for every transaction, monitored or not, so the attribution
	// checks see real overlap.
	started := transactionStarts.Add(1)
	alone := transactionsInFlight.Add(1) == 1
	metrics, ok := ctx.Value(requestMetricsKey{}).(*requestMetrics)
	if !ok || !metrics.ioSampled {
		return func() { transactionsInFlight.Add(-1) }
	}

	var before databaseIO
	clean := alone
	if clean {
		before, clean = read(metrics)
	}
	return func() {
		defer transactionsInFlight.Add(-1)
		var after databaseIO
		if clean {
			clean = transactionsInFlight.Load() == 1 && transactionStarts.Load() == started
		}
		if clean {
			after, clean = read(metrics)
		}
		metrics.mu.Lock()
		defer metrics.mu.Unlock()
		if !clean {
			// One unattributable transaction makes the request's total unknown.
			metrics.ioUnattributable = true
			return
		}
		metrics.pageIO.hits += max(0, after.hits-before.hits)
		metrics.pageIO.reads += max(0, after.reads-before.reads)
		metrics.ioMeasured = true
	}
}

type Result struct {
	Total       time.Duration
	Go          time.Duration
	DB          time.Duration
	Transaction time.Duration
	Allocated   uint64
	HeapDelta   int64
	RoundTrips  int64
	PageHits    int64
	PageReads   int64
	// PageIOKnown is false for unsampled requests, requests that opened no
	// transaction, and when another transaction overlapped one of this
	// request's, which makes the database-wide page counters unattributable.
	// Consumers omit them rather than show another request's work as this
	// one's.
	PageIOKnown bool
	// SampleEvery is config.PerfIOSampleEvery, so the report can say why a
	// number is missing.
	SampleEvery  int
	Status       int
	ResponseSize int
	Method       string
	Path         string
	RequestID    string
}

func (result Result) serverTiming() string {
	timing := fmt.Sprintf(
		`request;dur=%.3f, go;dur=%.3f, db;dur=%.3f, transaction;dur=%.3f, alloc_kib;dur=%.3f, heap_delta_kib;dur=%.3f, response_size_bytes;dur=%.3f, db_round_trips;dur=%d`,
		float64(result.Total)/float64(time.Millisecond),
		float64(result.Go)/float64(time.Millisecond),
		float64(result.DB)/float64(time.Millisecond),
		float64(result.Transaction)/float64(time.Millisecond),
		float64(result.Allocated)/1024,
		float64(result.HeapDelta)/1024,
		float64(result.ResponseSize),
		result.RoundTrips,
	)
	if result.PageIOKnown {
		timing += fmt.Sprintf(`, db_page_hits;dur=%d, db_page_reads;dur=%d`, result.PageHits, result.PageReads)
	}
	return timing
}

func (result Result) report() string {
	dbPercent := float64(0)
	if result.Total > 0 {
		dbPercent = float64(result.DB) / float64(result.Total) * 100
	}
	pages := "—  (no transaction, or it overlapped another)"
	if result.SampleEvery > 1 {
		pages = fmt.Sprintf("—  (1 in %d requests, single-flight only)", result.SampleEvery)
	}
	if result.PageIOKnown {
		pages = fmt.Sprintf("~%s hit  %s read", formatInt(result.PageHits), formatInt(result.PageReads))
	}
	return fmt.Sprintf(`
┌─ PERF  %s %s  [%d]
│  request  %9s    go  %9s    db  %9s  (%4.1f%%)  tx  %9s
│  alloc ~  %9s    heap Δ  %6s    response  %s
│  db round trips  %d    db pages  %s
└─ request id  %s`,
		result.Method, result.Path, result.Status,
		formatDuration(result.Total), formatDuration(result.Go), formatDuration(result.DB), dbPercent,
		formatDuration(result.Transaction),
		formatBytes(result.Allocated), formatSignedBytes(result.HeapDelta), formatBytes(uint64(result.ResponseSize)),
		result.RoundTrips, pages,
		result.RequestID,
	)
}

func formatDuration(duration time.Duration) string {
	if duration < time.Millisecond {
		return fmt.Sprintf("%.1f µs", float64(duration)/float64(time.Microsecond))
	}
	return fmt.Sprintf("%.1f ms", float64(duration)/float64(time.Millisecond))
}

func formatBytes(bytes uint64) string {
	if bytes < 1024 {
		return fmt.Sprintf("%d B", bytes)
	}
	if bytes < 1024*1024 {
		return fmt.Sprintf("%.1f KiB", float64(bytes)/1024)
	}
	return fmt.Sprintf("%.1f MiB", float64(bytes)/(1024*1024))
}

func formatSignedBytes(bytes int64) string {
	sign := "+"
	if bytes < 0 {
		sign = "−"
		bytes = -bytes
	}
	return sign + formatBytes(uint64(bytes))
}

func formatInt(value int64) string {
	s := fmt.Sprintf("%d", value)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// passesThrough is a request Middleware neither buffers nor reports slow: an upgraded connection, or one the
// app's passthrough matches.
func passesThrough(request *http.Request, passthrough func(*http.Request) bool) bool {
	return strings.EqualFold(request.Header.Get("Connection"), "upgrade") ||
		(passthrough != nil && passthrough(request))
}

// Middleware attributes every request's database work and reports the slow
// ones. With performance monitoring enabled it also buffers the response so
// final metrics can be sent to the browser in Server-Timing, and prints the
// full readout. Streaming and upgraded requests pass through untouched, but
// still carry request identity so their queries can be attributed. passthrough
// names the app's other requests to leave unmeasured, its assets and streams
// (a stream must never be buffered); nil passes only upgraded ones through.
func Middleware(enabled bool, ioSampleEvery int, passthrough func(*http.Request) bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			if IsInternalRequest(request.Context()) {
				if obs := currentObserver(); obs != nil {
					observeInternal(obs, next, writer, request)
					return
				}
				next.ServeHTTP(writer, request)
				return
			}
			// keeps the ID an earlier middleware set, and gives one to requests without
			request = request.WithContext(reqid.WithID(request.Context()))
			metrics := &requestMetrics{
				requestID: reqid.ID(request.Context()),
				method:    request.Method,
				path:      request.URL.RequestURI(),
			}
			request = request.WithContext(context.WithValue(request.Context(), requestMetricsKey{}, metrics))
			stream := passesThrough(request, passthrough)
			observed := observeRequest(request, metrics, stream)
			if stream {
				next.ServeHTTP(writer, request)
				if observed != nil {
					observed(0, 0, 0)
				}
				return
			}
			// The browser reads this off navigation and resource timing entries and
			// sends it back with its own slow load reports, so a client row joins
			// to the server row of the same request.
			if metrics.requestID != uuid.Nil {
				writer.Header().Add("Server-Timing", fmt.Sprintf(`reqid;desc="%s"`, metrics.requestID))
			}
			if !enabled {
				wrapped := middleware.NewWrapResponseWriter(writer, request.ProtoMajor)
				started := time.Now()
				next.ServeHTTP(wrapped, request)
				status := wrapped.Status()
				if status == 0 { // nothing was written, which net/http sends as a 200
					status = http.StatusOK
				}
				total := time.Since(started)
				finishRequest(request, metrics, total, status, wrapped.BytesWritten())
				if observed != nil {
					observed(total, status, wrapped.BytesWritten())
				}
				return
			}

			var beforeMemory runtime.MemStats
			runtime.ReadMemStats(&beforeMemory)
			metrics.ioSampled = ioSampled(&ioSampleCounter, ioSampleEvery)
			recorder := httptest.NewRecorder()

			started := time.Now()
			next.ServeHTTP(recorder, request)
			total := time.Since(started)

			var afterMemory runtime.MemStats
			runtime.ReadMemStats(&afterMemory)
			metrics.mu.Lock()
			total = max(0, total-metrics.ioOverhead)
			dbTime := min(metrics.dbTime, total)
			transactionDuration := min(metrics.transactionDuration, total)
			roundTrips := metrics.roundTrips
			pageIO := metrics.pageIO
			pageIOKnown := metrics.ioMeasured && !metrics.ioUnattributable
			metrics.mu.Unlock()

			result := Result{
				Total:        total,
				Go:           max(0, total-dbTime),
				DB:           dbTime,
				Transaction:  transactionDuration,
				Allocated:    afterMemory.TotalAlloc - beforeMemory.TotalAlloc,
				HeapDelta:    int64(afterMemory.Alloc) - int64(beforeMemory.Alloc),
				RoundTrips:   roundTrips,
				PageHits:     pageIO.hits,
				PageReads:    pageIO.reads,
				PageIOKnown:  pageIOKnown,
				SampleEvery:  ioSampleEvery,
				Status:       recorder.Code,
				ResponseSize: recorder.Body.Len(),
				Method:       request.Method,
				Path:         request.URL.RequestURI(),
				RequestID:    metrics.requestID.String(),
			}
			recorder.Header().Set("Server-Timing", result.serverTiming())
			for key, values := range recorder.Header() {
				for _, value := range values {
					writer.Header().Add(key, value)
				}
			}
			writer.WriteHeader(recorder.Code)
			_, _ = writer.Write(recorder.Body.Bytes())
			log.Print(result.report())
			finishRequest(request, metrics, total, recorder.Code, recorder.Body.Len())
			if observed != nil {
				observed(total, recorder.Code, recorder.Body.Len())
			}
		})
	}
}

// finishRequest applies the slow request threshold once the response is done,
// and stores it with any slow queries its transactions didn't already hand over
// (ones run outside utils.WithTx). Every transaction of the request has ended by
// now, so this write is the only connection it holds.
func finishRequest(request *http.Request, metrics *requestMetrics, total time.Duration, status int, bytes int) {
	writeBatch(Batch{Request: slowRequest(request, metrics, total, status, bytes)}, &metrics.slow)
}

// slowRequest is the request's row when it was over the slow request threshold, nil
// otherwise. The route pattern is only known after routing, so it is read here.
func slowRequest(request *http.Request, metrics *requestMetrics, total time.Duration, status int, bytes int) *SlowRequest {
	cfg := currentConfig()
	if cfg.SlowRequest <= 0 || total < cfg.SlowRequest {
		return nil
	}
	route := ""
	if routeCtx := chi.RouteContext(request.Context()); routeCtx != nil {
		route = routeCtx.RoutePattern()
	}
	metrics.mu.Lock()
	if metrics.transfer {
		metrics.mu.Unlock()
		return nil
	}
	slow := SlowRequest{
		At:          time.Now().Add(-total),
		Duration:    total,
		DB:          min(metrics.dbTime, total),
		Transaction: min(metrics.transactionDuration, total),
		RoundTrips:  metrics.roundTrips,
		SlowQueries: metrics.slowQueries,
		RequestID:   metrics.requestID,
		Method:      metrics.method,
		Path:        metrics.path,
		Route:       route,
		Referer:     request.Referer(),
		UserAgent:   request.UserAgent(),
		Status:      status,
		Bytes:       bytes,
		Datastar:    request.Header.Get("Datastar-Request") != "",
		Actor:       metrics.actor,
	}
	metrics.mu.Unlock()
	slowRequestLog.Printf(time.Now(), "SLOW REQUEST %s  %s %s [%d]  db %s in %d round trips (%d slow)  req=%s",
		formatDuration(total), slow.Method, slow.Path, status, formatDuration(slow.DB), slow.RoundTrips, slow.SlowQueries, slow.RequestID)
	return &slow
}
