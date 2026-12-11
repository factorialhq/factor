/*
Package seed writes a database's history as if it had happened over weeks, in one transaction: rows are written by the
app's own operations at simulated moments, then moved to the simulated time they were written at.

A seed places its moments on a Calendar around an anchor (its "now"), queues work on a Timeline at those moments, and
runs it on a Clock. Work can queue more work, so things that happen at the same time interleave as they would have:

	clock, err := seed.NewClock(session, cal.At(-90, 8))
	var tl seed.Timeline
	tl.At(cal.At(-90, 8), setupOrganization)
	tl.At(cal.WorkTime(cal.At(-60, 9)), func() { receive(order) })
	err = tl.Run(clock, nil)

Moving the clock sets the transaction-local setting app.now, which the app's database defaults should read through a
function like the one below, so rows stamped by the database get the simulated time:

	create function app_now() returns timestamptz
	language sql stable
	as $$
	    select coalesce(nullif(current_setting('app.now', true), '')::timestamptz, now());
	$$;

What the app stamps some other way (clock_timestamp(), uuidv7 ids minted in Go, the transaction's now()) the seed moves
afterwards: Clock maps each real time written during the seed to the simulated time it was written at (SimForDB,
SimForID), RestampRows rewrites a table's times with it, and Fix queues fixes for what can't be told apart afterwards.
Which tables and columns to move is the app's to say.

Three things to know:
  - Time only moves forward: work queued at a time before the clock's runs at the clock's time.
  - RestampRows reads the whole table and moves any time written while the seed ran, by any transaction: seed a
    database nothing else writes to.
  - SimForID trusts that the id was minted in Go during the seed: one from V7At (already simulated) or from before the
    seed maps to the seed's first moment.

SetNow sets app.now once, for tests that want a fixed time without a Clock.
*/
package seed

import (
	"time"

	"github.com/factorialhq/factor/psql"

	"github.com/google/uuid"
)

// NowSetting is the transaction-local setting the clock moves, see the package doc for the function that reads it
const NowSetting = "app.now"

// SetNow sets NowSetting for the rest of session's transaction. A zero t clears it, back to the database's now().
func SetNow(session psql.Session, t time.Time) error {
	value := ""
	if !t.IsZero() {
		value = t.UTC().Format(time.RFC3339Nano)
	}
	_, err := psql.Exec(session, psql.Select(psql.Func("set_config", psql.Arg(NowSetting), psql.Arg(value), psql.Arg(true))))
	return err
}

// V7At mints a uuidv7 carrying t, for rows whose creation time is read from their id
func V7At(t time.Time) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	ms := uint64(t.UnixMilli())
	for i := range 6 {
		id[i] = byte(ms >> (40 - 8*i))
	}
	return id
}

// V7Time is when a uuidv7 was minted. The twelve bits after the version are the time within the millisecond, in steps
// of 256 ns (see uuid.NewV7). Without them an id minted in the millisecond a timeline event began in reads as older
// than the event, and its row lands on the event before.
func V7Time(id uuid.UUID) time.Time {
	sec, nsec := id.Time().UnixTime()
	within := int64(id[6]&0x0f)<<8 | int64(id[7])
	return time.Unix(sec, nsec+within<<8)
}
