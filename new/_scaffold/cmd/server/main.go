// server migrates the database and serves the app until SIGTERM or SIGINT. Settings: .env.example
package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/factorialhq/factor/mail"
	"github.com/factorialhq/factor/server"
	"github.com/factorialhq/factor/storage"
	"scaffold/internal/app"
	"scaffold/internal/config"
	"scaffold/internal/migrations"
)

const (
	// SHUTDOWN_GRACE is how long in-flight requests get to finish once a stop is signalled
	SHUTDOWN_GRACE = 20 * time.Second
	// POOL_CLOSE_GRACE is how long closing the pool waits for connections still in use
	POOL_CLOSE_GRACE = 5 * time.Second
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}
	ctx := context.Background()
	if err := migrations.Run(ctx, migrations.Files(), cfg.BootstrapDbUrl, cfg.AppDb, cfg.LocalDev, cfg.BootstrapUserEmail, app.SyncOwnerPermissions); err != nil {
		log.Fatalf("migrating %s: %v", cfg.AppDb, err)
	}
	store, err := newStore(ctx, cfg)
	if err != nil {
		log.Fatal(err)
	}
	pool, err := app.NewPool(ctx, cfg)
	if err != nil {
		log.Fatal(err)
	}
	defer server.CloseWithin(pool.Close, POOL_CLOSE_GRACE)
	// deferred after the pool's close, so it runs first: the purge in flight finishes before the pool closes
	purger := app.StartPurge(pool)
	defer func() { <-purger.Stop().Done() }()

	// closed as shutdown starts: live pages' streams end, so it doesn't wait out SHUTDOWN_GRACE, and reconnect to the next
	// process
	stopping := make(chan struct{})
	httpServer := &http.Server{Addr: ":" + cfg.Port, Handler: app.Router(cfg, pool, mail.New(cfg.Mail), store, stopping), ReadHeaderTimeout: server.READ_HEADER_TIMEOUT}
	httpServer.RegisterOnShutdown(func() { close(stopping) })
	log.Printf("Listening on port %s", cfg.Port)
	if err := server.ServeUntilSignalled(httpServer, SHUTDOWN_GRACE); err != nil {
		log.Fatal(err)
	}
}

// newStore is the Store cfg.Storage names: files on local disk in cfg.StorageDir, or cfg.FileStorage's S3 bucket
func newStore(ctx context.Context, cfg config.Config) (storage.Store, error) {
	switch cfg.Storage {
	case config.STORAGE_S3:
		store, err := storage.NewS3(ctx, storage.S3Config(cfg.FileStorage))
		if err != nil {
			return nil, fmt.Errorf("file storage: %w", err)
		}
		return store, nil
	default:
		store, err := storage.NewLocal(cfg.StorageDir)
		if err != nil {
			return nil, fmt.Errorf("file storage: %w", err)
		}
		log.Printf("Keeping files in %s", cfg.StorageDir)
		return store, nil
	}
}
