package app

import (
	"context"
	"log"
	"time"

	"github.com/factorialhq/factor/auth"
	"github.com/factorialhq/factor/psql"
	"github.com/factorialhq/factor/server"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/robfig/cron/v3"
)

const (
	// PURGE_INTERVAL is how often expired login sessions, magic links and password links are deleted. Only table size
	// depends on it: none signs in once expired.
	PURGE_INTERVAL = 10 * time.Minute
	// PURGE_TIMEOUT bounds each purge, so a hung connection or lock wait skips a pass instead of stalling it
	PURGE_TIMEOUT = 10 * time.Second
)

// StartPurge runs PurgeExpired every PURGE_INTERVAL. Every instance runs it: deleting what another just did is a no-op.
// Stop it before the pool closes.
func StartPurge(pool *pgxpool.Pool) *cron.Cron {
	scheduler := cron.New(cron.WithChain(server.MaintenanceJobWrappers()...))
	scheduler.Schedule(cron.Every(PURGE_INTERVAL), cron.FuncJob(func() { PurgeExpired(context.Background(), pool) }))
	scheduler.Start()
	return scheduler
}

// PurgeExpired deletes expired login sessions, magic links and password links, each on its own so one failing doesn't
// hold the others back. Failures are logged; the next pass catches up.
func PurgeExpired(ctx context.Context, pool *pgxpool.Pool) {
	store := auth.Postgres{}
	purge(ctx, pool, "expired login sessions", store.LoginSessionsPurgeExpired)
	purge(ctx, pool, "expired magic links", store.MagicLinksPurgeExpired)
	purge(ctx, pool, "expired password links", func(s psql.Session) (int64, error) {
		tag, err := s.Querier().Exec(s.Context(), "delete from password_links where expires_at <= now()")
		return tag.RowsAffected(), err
	})
}

func purge(ctx context.Context, pool *pgxpool.Pool, what string, run func(psql.Session) (int64, error)) {
	ctx, cancel := context.WithTimeout(ctx, PURGE_TIMEOUT)
	defer cancel()
	_, err := Tx(ctx, pool, true, func(s Session) (int64, error) { return run(s) })
	if err != nil {
		log.Printf("purging %s failed: %v", what, err)
	}
}
