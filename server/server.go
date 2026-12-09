/*
Package server runs an app's HTTP server: serving until SIGTERM or SIGINT and then draining in-flight requests, a
pprof listener on localhost, cron wrappers that recover panics, skip a pass still running and claim each scheduled time
so one app instance runs it (ClaimTick), and Config, the framework settings (database, storage, mail, sign-in providers)
an app embeds in its own.
*/
package server

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/pprof"
	"os/signal"
	"syscall"
	"time"

	"github.com/robfig/cron/v3"
)

// READ_HEADER_TIMEOUT drops a connection that hasn't sent its request headers by then.
const READ_HEADER_TIMEOUT = 10 * time.Second

/*
ServeUntilSignalled serves until SIGTERM or SIGINT, then stops accepting connections and lets in-flight requests
finish for up to grace before closing whatever is left. A second signal exits at once. It returns the error when the
server can't serve at all, and nil once it has shut down. Use server.RegisterOnShutdown to end long-lived requests
(subscriptions) as soon as shutdown starts, or every stop waits out the whole grace.
*/
func ServeUntilSignalled(server *http.Server, grace time.Duration) error {
	signalled, stopListening := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stopListening()
	return serveUntil(signalled, server, grace, stopListening, server.ListenAndServe)
}

// serveUntil is ServeUntilSignalled from ctx: onDone runs once ctx is done, before draining
func serveUntil(ctx context.Context, server *http.Server, grace time.Duration, onDone func(), serve func() error) error {
	failed := make(chan error, 1)
	go func() { failed <- serve() }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	onDone()
	log.Print("Shutting down: finishing in-flight requests")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Printf("Shutdown: %v, closing remaining connections", err)
		_ = server.Close()
	}
	return nil
}

/*
CloseWithin runs closeFn, such as a pool's, waiting for it up to grace. False means it was still running then, e.g.
waiting on connections still in use: the caller exits anyway, and whatever they had open is dropped, as a kill would.
*/
func CloseWithin(closeFn func(), grace time.Duration) bool {
	closed := make(chan struct{})
	go func() {
		closeFn()
		close(closed)
	}()
	select {
	case <-closed:
		return true
	case <-time.After(grace):
		return false
	}
}

/*
StartDebugListener serves pprof, and extra handlers by path, on addr in the background, apart from the app's router.
Nothing on it is authenticated, so addr must be on localhost, where only a profiler on the same box reaches it:
anything else is an error. An empty addr starts nothing.
*/
func StartDebugListener(addr string, extra map[string]http.Handler) error {
	if addr == "" {
		return nil
	}
	if host, _, err := net.SplitHostPort(addr); err != nil || !isLoopbackHost(host) {
		return fmt.Errorf("%q must be a localhost address such as 127.0.0.1:6060: the debug listener has no auth", addr)
	}
	server := &http.Server{Addr: addr, Handler: debugMux(extra), ReadHeaderTimeout: READ_HEADER_TIMEOUT}
	log.Printf("Debug listener (pprof and %d more handlers) on %s", len(extra), addr)
	go func() {
		if err := server.ListenAndServe(); err != nil {
			log.Printf("Debug listener stopped: %v", err)
		}
	}()
	return nil
}

func debugMux(extra map[string]http.Handler) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	for path, handler := range extra {
		mux.Handle(path, handler)
	}
	return mux
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

/*
MaintenanceJobWrappers recovers a pass's panics and makes a pass still running when the next is due skip it.
SkipIfStillRunning comes first so Recover sits inside it: SkipIfStillRunning hands its token back without a defer,
so a panic unwinding past it would lose the token and every later pass would skip, silently, until a restart.
*/
func MaintenanceJobWrappers() []cron.JobWrapper {
	return []cron.JobWrapper{cron.SkipIfStillRunning(cron.DefaultLogger), cron.Recover(cron.DefaultLogger)}
}
