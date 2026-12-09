package perf

import (
	"context"
	"sync/atomic"
	"testing"
)

// A fake pg_stat_statements: every read returns the running total, and the test
// bumps it to simulate work by whichever transaction is "running".
type fakeCounters struct{ hits int64 }

func (counters *fakeCounters) read(*requestMetrics) (databaseIO, bool) {
	return databaseIO{hits: counters.hits}, true
}

func monitored(sampled bool) (context.Context, *requestMetrics) {
	metrics := &requestMetrics{ioSampled: sampled}
	return context.WithValue(context.Background(), requestMetricsKey{}, metrics), metrics
}

func TestTrackIOSumsTransactionsOfASampledRequest(t *testing.T) {
	counters := &fakeCounters{}
	ctx, metrics := monitored(true)

	stop := trackIO(ctx, counters.read)
	counters.hits += 3
	stop()
	stop = trackIO(ctx, counters.read)
	counters.hits += 4
	stop()

	if !metrics.ioMeasured || metrics.ioUnattributable {
		t.Fatalf("expected a clean measurement, got measured=%v unattributable=%v", metrics.ioMeasured, metrics.ioUnattributable)
	}
	if metrics.pageIO.hits != 7 {
		t.Fatalf("expected both transactions summed to 7 hits, got %d", metrics.pageIO.hits)
	}
}

// A transaction that starts and finishes entirely inside ours leaves the
// in-flight count back at 1, so only the start count can catch it.
func TestTrackIOMarksNestedOverlapUnattributable(t *testing.T) {
	counters := &fakeCounters{}
	ctx, metrics := monitored(true)
	otherCtx, _ := monitored(false)

	stop := trackIO(ctx, counters.read)
	stopOther := trackIO(otherCtx, counters.read)
	counters.hits += 100 // the other request's work
	stopOther()
	stop()

	if !metrics.ioUnattributable {
		t.Fatalf("expected the overlapped request to be unattributable, got %d hits", metrics.pageIO.hits)
	}
}

// Plugin jobs, subscriptions and startup run transactions outside any monitored
// request, but they move the same database-wide counters.
func TestTrackIOMarksUnmonitoredOverlapUnattributable(t *testing.T) {
	counters := &fakeCounters{}
	ctx, metrics := monitored(true)

	stop := trackIO(ctx, counters.read)
	stopJob := trackIO(context.Background(), counters.read)
	counters.hits += 100 // the background job's work
	stopJob()
	stop()

	if !metrics.ioUnattributable {
		t.Fatalf("expected the overlapped request to be unattributable, got %d hits", metrics.pageIO.hits)
	}
}

func TestTrackIOSkipsUnsampledRequests(t *testing.T) {
	reads := 0
	ctx, metrics := monitored(false)

	trackIO(ctx, func(*requestMetrics) (databaseIO, bool) {
		reads++
		return databaseIO{}, true
	})()

	if reads != 0 || metrics.ioMeasured {
		t.Fatalf("expected no reads for an unsampled request, got %d", reads)
	}
}

func TestIOSampledEvery(t *testing.T) {
	for _, tc := range []struct{ every, want int }{{1, 40}, {0, 40}, {20, 2}} {
		var counter atomic.Int64
		got := 0
		for range 40 {
			if ioSampled(&counter, tc.every) {
				got++
			}
		}
		if got != tc.want {
			t.Fatalf("every=%d: expected %d of 40 sampled, got %d", tc.every, tc.want, got)
		}
	}
}
