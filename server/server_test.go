package server

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/robfig/cron/v3"
)

func TestIsLoopbackHost(t *testing.T) {
	t.Parallel()
	for host, want := range map[string]bool{
		"localhost": true, "127.0.0.1": true, "127.0.0.2": true, "::1": true,
		"": false, "0.0.0.0": false, "::": false, "10.0.0.1": false, "example.com": false,
	} {
		if got := isLoopbackHost(host); got != want {
			t.Errorf("isLoopbackHost(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestStartDebugListenerRefusesAddressesOffLocalhost(t *testing.T) {
	t.Parallel()
	if err := StartDebugListener("", nil); err != nil {
		t.Errorf("empty address starts nothing, got %v", err)
	}
	for _, addr := range []string{":6060", "0.0.0.0:6060", "10.0.0.1:6060", "example.com:6060", "6060", "localhost"} {
		if err := StartDebugListener(addr, nil); err == nil {
			t.Errorf("StartDebugListener(%q) started a listener with no auth off localhost", addr)
		}
	}
}

func TestDebugMuxServesPprofAndExtras(t *testing.T) {
	t.Parallel()
	mux := debugMux(map[string]http.Handler{"/stats": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("stats"))
	})})
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}
	if w := get("/debug/pprof/"); w.Code != http.StatusOK {
		t.Errorf("pprof index: %d", w.Code)
	}
	if w := get("/stats"); w.Code != http.StatusOK || w.Body.String() != "stats" {
		t.Errorf("extra handler: %d %q", w.Code, w.Body.String())
	}
	if w := get("/elsewhere"); w.Code != http.StatusNotFound {
		t.Errorf("unknown path: %d", w.Code)
	}
}

// a pass that panics must not stop the later ones
func TestMaintenanceJobRunsAfterPanic(t *testing.T) {
	t.Parallel()
	runs := 0
	job := cron.NewChain(MaintenanceJobWrappers()...).Then(cron.FuncJob(func() {
		runs++
		if runs == 1 {
			panic("first pass fails")
		}
	}))
	job.Run()
	job.Run()
	if runs != 2 {
		t.Errorf("runs = %d, want 2", runs)
	}
}

func TestMaintenanceJobSkipsWhileStillRunning(t *testing.T) {
	t.Parallel()
	started, release := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	runs := 0
	job := cron.NewChain(MaintenanceJobWrappers()...).Then(cron.FuncJob(func() {
		mu.Lock()
		runs++
		first := runs == 1
		mu.Unlock()
		if first {
			close(started)
			<-release
		}
	}))
	done := make(chan struct{})
	go func() { job.Run(); close(done) }()
	<-started
	job.Run() // skipped: the first is still running
	close(release)
	<-done
	job.Run()
	if runs != 2 {
		t.Errorf("runs = %d, want 2", runs)
	}
}

func TestCloseWithin(t *testing.T) {
	t.Parallel()
	if !CloseWithin(func() {}, time.Second) {
		t.Error("a quick close reported as overrunning")
	}
	release := make(chan struct{})
	defer close(release)
	start := time.Now()
	if CloseWithin(func() { <-release }, 50*time.Millisecond) {
		t.Error("a stuck close reported as done")
	}
	if waited := time.Since(start); waited > time.Second {
		t.Errorf("waited %s past a 50ms grace", waited)
	}
}

// serving is a server on a free localhost port, shut down from ctx
func serving(t *testing.T, ctx context.Context, handler http.Handler, grace time.Duration) (url string, onDone chan struct{}, result chan error) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: READ_HEADER_TIMEOUT}
	onDone, result = make(chan struct{}), make(chan error, 1)
	go func() {
		result <- serveUntil(ctx, server, grace, func() { close(onDone) }, func() error { return server.Serve(listener) })
	}()
	return "http://" + listener.Addr().String(), onDone, result
}

func TestShutdownFinishesInFlightRequests(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	entered, release := make(chan struct{}), make(chan struct{})
	url, onDone, result := serving(t, ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		_, _ = w.Write([]byte("done"))
	}), 5*time.Second)

	body := make(chan string, 1)
	go func() {
		res, err := http.Get(url)
		if err != nil {
			body <- err.Error()
			return
		}
		defer res.Body.Close()
		read, _ := io.ReadAll(res.Body)
		body <- string(read)
	}()
	<-entered
	cancel()
	<-onDone
	close(release)
	if got := <-body; got != "done" {
		t.Errorf("in-flight request got %q, want it finished", got)
	}
	if err := <-result; err != nil {
		t.Errorf("shutdown returned %v", err)
	}
}

func TestShutdownClosesRequestsPastGrace(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	entered := make(chan struct{})
	url, _, result := serving(t, ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done() // until its connection closes
	}), 50*time.Millisecond)

	requestErr := make(chan error, 1)
	go func() {
		res, err := http.Get(url)
		if err == nil {
			res.Body.Close()
		}
		requestErr <- err
	}()
	<-entered
	start := time.Now()
	cancel()
	select {
	case err := <-result:
		if err != nil {
			t.Errorf("shutdown returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown waited on a request past its grace")
	}
	if waited := time.Since(start); waited < 50*time.Millisecond {
		t.Errorf("closed after %s, before the grace", waited)
	}
	if err := <-requestErr; err == nil {
		t.Error("a request cut off at shutdown succeeded")
	}
}

func TestServeUntilReturnsWhenItCantServe(t *testing.T) {
	t.Parallel()
	failed := errors.New("address in use")
	err := serveUntil(context.Background(), &http.Server{}, time.Second, func() { t.Error("shut down a server that never served") },
		func() error { return failed })
	if !errors.Is(err, failed) {
		t.Errorf("got %v, want %v", err, failed)
	}
}
