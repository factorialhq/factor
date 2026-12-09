package live

import (
	"encoding/json"
	"log"
	"net/http"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"time"
)

/*
Stats record what each live page loop's ticks cost, for load tests: how long a tick takes against the tick interval,
how many topics it polled and rendered, and how many bytes it fanned out. Server.StatsHandler serves them with the
pool's stats. Serve it on a debug listener, never on the app's port: it has no auth.
*/

// STATS_KEPT_TICKS is how many recent ticks each loop keeps, about 10 minutes at the 2s default
const STATS_KEPT_TICKS = 300

// Tick is one tick of one live page loop
type Tick struct {
	// counts every loop's ticks in the order they were recorded, so a poller asking for those after the last it saw
	// misses none: a slow tick is recorded after faster ones that began later
	Seq int64     `json:"seq"`
	At  time.Time `json:"at"`
	// the whole tick, from reading its topics to the last frame stored
	TotalMs float64 `json:"total_ms"`
	// the topics' query transaction, connection wait included
	QueryMs float64 `json:"query_ms"`
	// the parts read for the rendered topics, see readParts
	RowsMs   float64 `json:"rows_ms"`
	RenderMs float64 `json:"render_ms"`
	Topics   int     `json:"topics"`
	// connections open on the loop's topics when the tick began
	Subscribers int `json:"subscribers"`
	Batches     int `json:"batches"`
	BatchErrors int `json:"batch_errors"`
	Renders     int `json:"renders"`
	// bytes of the frames rendered, and those times each frame's subscribers: what the tick queued to write
	FrameBytes  int `json:"frame_bytes"`
	FanoutBytes int `json:"fanout_bytes"`
}

type loopStats struct {
	ticks []Tick
	// the next slot of ticks to write once it is full
	next  int
	count int64
	// longer than the tick interval: the loop's pages updated late
	overruns int64
}

type stats struct {
	sync.Mutex
	loops map[string]*loopStats
	seq   int64
	// log a line per tick, see Config.LogTicks
	logTicks bool
}

func newStats(logTicks bool) *stats {
	return &stats{loops: map[string]*loopStats{}, logTicks: logTicks}
}

func (s *stats) record(origin string, interval time.Duration, tick Tick) {
	s.Lock()
	defer s.Unlock()
	loop := s.loops[origin]
	if loop == nil {
		loop = &loopStats{}
		s.loops[origin] = loop
	}
	s.seq++
	tick.Seq = s.seq
	if len(loop.ticks) < STATS_KEPT_TICKS {
		loop.ticks = append(loop.ticks, tick)
	} else {
		loop.ticks[loop.next] = tick
		loop.next = (loop.next + 1) % STATS_KEPT_TICKS
	}
	loop.count++
	if tick.TotalMs > float64(interval.Milliseconds()) {
		loop.overruns++
	}
	if s.logTicks {
		log.Printf("live tick %s: %.1fms (query %.1f rows %.1f render %.1f) topics=%d subs=%d batches=%d errors=%d renders=%d bytes=%d fanout=%d",
			origin, tick.TotalMs, tick.QueryMs, tick.RowsMs, tick.RenderMs, tick.Topics, tick.Subscribers, tick.Batches,
			tick.BatchErrors, tick.Renders, tick.FrameBytes, tick.FanoutBytes)
	}
}

func sinceMs(start time.Time) float64 {
	return float64(time.Since(start).Microseconds()) / 1000
}

// LoopReport is a loop's stats
type LoopReport struct {
	Ticks    int64 `json:"ticks"`
	Overruns int64 `json:"overruns"`
	// over the kept ticks
	TotalMsP50 float64 `json:"total_ms_p50"`
	TotalMsP95 float64 `json:"total_ms_p95"`
	TotalMsMax float64 `json:"total_ms_max"`
	Last       Tick    `json:"last"`
	// the kept ticks after ?after, oldest first, only when asked for
	Recent []Tick `json:"recent,omitempty"`
}

// PoolReport is the pool's stats
type PoolReport struct {
	MaxConns             int32   `json:"max_conns"`
	TotalConns           int32   `json:"total_conns"`
	AcquiredConns        int32   `json:"acquired_conns"`
	IdleConns            int32   `json:"idle_conns"`
	AcquireCount         int64   `json:"acquire_count"`
	AcquireMs            float64 `json:"acquire_ms"`
	EmptyAcquireCount    int64   `json:"empty_acquire_count"`
	EmptyAcquireWaitMs   float64 `json:"empty_acquire_wait_ms"`
	CanceledAcquireCount int64   `json:"canceled_acquire_count"`
}

// RuntimeReport is the Go runtime's stats
type RuntimeReport struct {
	Goroutines  int    `json:"goroutines"`
	HeapAlloc   uint64 `json:"heap_alloc"`
	TotalAlloc  uint64 `json:"total_alloc"`
	NumGC       uint32 `json:"num_gc"`
	PauseTotalN uint64 `json:"gc_pause_total_ns"`
}

// StatsReport is what Server.StatsHandler serves
type StatsReport struct {
	At             time.Time              `json:"at"`
	TickIntervalMs int64                  `json:"tick_interval_ms"`
	Loops          map[string]*LoopReport `json:"loops"`
	Pool           PoolReport             `json:"pool"`
	Runtime        RuntimeReport          `json:"runtime"`
}

func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	return sorted[min(len(sorted)-1, int(p*float64(len(sorted))))]
}

func (s *stats) read(after int64, withTicks bool) map[string]*LoopReport {
	s.Lock()
	defer s.Unlock()
	reports := make(map[string]*LoopReport, len(s.loops))
	for origin, loop := range s.loops {
		ordered := append(slices.Clone(loop.ticks[loop.next:]), loop.ticks[:loop.next]...)
		totals := make([]float64, len(ordered))
		for i, t := range ordered {
			totals[i] = t.TotalMs
		}
		slices.Sort(totals)
		report := &LoopReport{
			Ticks:      loop.count,
			Overruns:   loop.overruns,
			TotalMsP50: percentile(totals, 0.5),
			TotalMsP95: percentile(totals, 0.95),
		}
		if len(ordered) > 0 {
			report.TotalMsMax = totals[len(totals)-1]
			report.Last = ordered[len(ordered)-1]
		}
		if withTicks {
			for _, t := range ordered {
				if t.Seq > after {
					report.Recent = append(report.Recent, t)
				}
			}
		}
		reports[origin] = report
	}
	return reports
}

/*
StatsHandler serves the live loops' tick stats, the pool's and the Go runtime's as JSON (StatsReport). ?ticks=1 adds
each loop's kept ticks, and ?after=<seq> only those recorded after it, so a load generator polling it sees every tick
once. It has no auth: serve it on a debug listener on localhost, never on the app's port.
*/
func (s *Server[V]) StatsHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		stat := s.cfg.Pool.Stat()
		var mem runtime.MemStats
		runtime.ReadMemStats(&mem)
		report := StatsReport{
			At:             time.Now(),
			TickIntervalMs: s.cfg.TickInterval.Milliseconds(),
			Loops:          s.stats.read(after, r.URL.Query().Get("ticks") == "1"),
			Pool: PoolReport{
				MaxConns:             stat.MaxConns(),
				TotalConns:           stat.TotalConns(),
				AcquiredConns:        stat.AcquiredConns(),
				IdleConns:            stat.IdleConns(),
				AcquireCount:         stat.AcquireCount(),
				AcquireMs:            float64(stat.AcquireDuration().Microseconds()) / 1000,
				EmptyAcquireCount:    stat.EmptyAcquireCount(),
				EmptyAcquireWaitMs:   float64(stat.EmptyAcquireWaitTime().Microseconds()) / 1000,
				CanceledAcquireCount: stat.CanceledAcquireCount(),
			},
			Runtime: RuntimeReport{
				Goroutines:  runtime.NumGoroutine(),
				HeapAlloc:   mem.HeapAlloc,
				TotalAlloc:  mem.TotalAlloc,
				NumGC:       mem.NumGC,
				PauseTotalN: mem.PauseTotalNs,
			},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(report)
	}
}
