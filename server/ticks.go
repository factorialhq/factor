package server

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/robfig/cron/v3"
)

// Execer is a pool or a transaction: ClaimTick claims with either
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// CLAIM_TIMEOUT bounds claiming a tick, connecting included: a database that slow skips the run
const CLAIM_TIMEOUT = 10 * time.Second

/*
ClaimTick claims the run of the job called name scheduled at tick, so that when every instance of an app sharing a
database fires the same scheduled time, one runs it and the rest skip. True for the first claim of tick; false for
any later one, and for a tick older than one already claimed (an instance running late). db is a pool, or a transaction
that checks the run is still wanted in the same round trip; commit the claim before the run, or the other instances
wait on it: a run that fails isn't retried on another instance.

It is once per scheduled time, not mutual exclusion: a run still going when the job's next tick comes doesn't stop
that one. Keep runs shorter than their interval.

The app's migrations create the table, in a schema on the search path:

	create table scheduled_ticks(
	    name text primary key,
	    last_tick timestamptz not null
	);
*/
func ClaimTick(ctx context.Context, db Execer, name string, tick time.Time) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, CLAIM_TIMEOUT)
	defer cancel()
	tag, err := db.Exec(ctx, `insert into scheduled_ticks (name, last_tick) values ($1, $2)
		on conflict (name) do update set last_tick = excluded.last_tick where scheduled_ticks.last_tick < excluded.last_tick`,
		name, tick)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// Tick is the scheduled time a run firing at now belongs to: its minute, in UTC
func Tick(now time.Time) time.Time {
	return now.UTC().Truncate(time.Minute)
}

/*
OnTheClock parses a standard cron spec into a schedule in UTC, so every app instance fires the same minutes. It refuses
@every: that counts from each instance's start, and each would claim its own ticks.
*/
func OnTheClock(spec string) (*cron.SpecSchedule, error) {
	parsed, err := cron.ParseStandard(spec)
	if err != nil {
		return nil, err
	}
	schedule, ok := parsed.(*cron.SpecSchedule)
	if !ok {
		return nil, fmt.Errorf("schedule %q isn't on the clock: every app instance must fire the same minutes", spec)
	}
	schedule.Location = time.UTC
	return schedule, nil
}

/*
StartTickJob runs run on spec (OnTheClock) on one app instance per scheduled time: every instance's scheduler fires the
same minute, the first to claim it (ClaimTick under name) runs it, and the others skip. A failed claim is logged and
skips the pass. Panics are recovered, and a pass still running here when the next is due makes that one skip; another
instance may still claim it, so keep passes shorter than their interval. A pass whose time came while no instance was
up isn't made up for: fine for maintenance that the next pass catches up on. Work that must run at each scheduled time
lists what's due each minute and claims each with a window to catch up in instead (Factorial's plugin jobs do).
*/
func StartTickJob(pool *pgxpool.Pool, name, spec string, run func()) (*cron.Cron, error) {
	schedule, err := OnTheClock(spec)
	if err != nil {
		return nil, err
	}
	scheduler := cron.New(cron.WithChain(MaintenanceJobWrappers()...))
	scheduler.Schedule(schedule, cron.FuncJob(func() {
		tick := Tick(time.Now())
		claimed, err := ClaimTick(context.Background(), pool, name, tick)
		if err != nil {
			log.Printf("%s: skipping the pass at %s, claiming it failed: %v", name, tick.Format(time.RFC3339), err)
			return
		}
		if claimed {
			run()
		}
	}))
	scheduler.Start()
	return scheduler, nil
}
