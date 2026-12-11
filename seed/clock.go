package seed

import (
	"sort"
	"time"

	"github.com/factorialhq/factor/psql"

	"github.com/google/uuid"
)

/*
Clock is the simulated time a seed is at. A seed is one transaction, so without it every row would be stamped with the
same moment. Moving the clock does three things:

  - sets the transaction-local NowSetting, which the app's database defaults read (see the package doc)
  - remembers the real database and Go times it moved at, so SimForDB and SimForID can map rows stamped with
    clock_timestamp(), or carrying a uuidv7 id minted at that moment, to the simulated time they were written at
  - collects fixes for the columns set to the transaction's now(), which can't be told apart afterwards

It only moves forward: what was written at one moment may check that what it depends on existed before it.
*/
type Clock struct {
	session psql.Session
	now     time.Time
	marks   []mark
	// the transaction's now(), shared by every row the seed stamps with now()
	txNow time.Time
	// the real time the seed started, rows from before it are left alone
	realStart time.Time
	fixes     []func()
}

type mark struct {
	dbReal time.Time
	goReal time.Time
	sim    time.Time
}

// NewClock starts a clock at start in session's transaction
func NewClock(session psql.Session, start time.Time) (*Clock, error) {
	times, err := psql.One[struct {
		TxNow time.Time `db:"tx_now"`
		Real  time.Time `db:"real"`
	}](session, psql.Select(psql.Raw("now()").As("tx_now"), psql.Raw("clock_timestamp()").As("real")))
	if err != nil {
		return nil, err
	}
	clock := &Clock{session: session, txNow: times.TxNow, realStart: times.Real.Add(-time.Second), now: start}
	if err := clock.Set(start); err != nil {
		return nil, err
	}
	return clock, nil
}

// Now is the simulated time
func (c *Clock) Now() time.Time { return c.now }

// TxNow is the transaction's now(), which every row stamped with now() shares
func (c *Clock) TxNow() time.Time { return c.txNow }

// Set moves the clock to t, or leaves it where it is when t is earlier
func (c *Clock) Set(t time.Time) error {
	if t.Before(c.now) {
		t = c.now
	}
	// one round trip, it runs for every timeline event: from sets the setting, then the select reads the real time
	real, err := psql.Scalar[time.Time](c.session, psql.Select(psql.Raw("clock_timestamp()")).
		From(psql.Func("set_config", psql.Arg(NowSetting), psql.Arg(t.UTC().Format(time.RFC3339Nano)), psql.Arg(true))))
	if err != nil {
		return err
	}
	c.now = t
	c.marks = append(c.marks, mark{dbReal: real, goReal: time.Now(), sim: t})
	return nil
}

// Fix queues fn for RunFixes, for timestamps set to the transaction's now(): fn captures Now() and writes it back
func (c *Clock) Fix(fn func()) { c.fixes = append(c.fixes, fn) }

// RunFixes runs the queued fixes in order, once everything is seeded
func (c *Clock) RunFixes() {
	for _, fix := range c.fixes {
		fix()
	}
	c.fixes = nil
}

// SimForDB maps a database time written during the seed (clock_timestamp()) to the simulated time it was written at
func (c *Clock) SimForDB(real time.Time) time.Time { return c.simFor(real, false) }

// SimForID maps a uuidv7 minted in Go during the seed to the simulated time it was minted at
func (c *Clock) SimForID(id uuid.UUID) time.Time { return c.simFor(V7Time(id), true) }

func (c *Clock) simFor(real time.Time, goClock bool) time.Time {
	at := func(i int) time.Time {
		if goClock {
			return c.marks[i].goReal
		}
		return c.marks[i].dbReal
	}
	i := sort.Search(len(c.marks), func(i int) bool { return at(i).After(real) }) - 1
	if i < 0 {
		return c.marks[0].sim
	}
	return c.marks[i].sim.Add(real.Sub(at(i)))
}

// DuringSeed is whether a real time was written during the seed, rather than before it. The seed starts a second
// before NewClock, so a row stamped in the same transaction just before it counts as the seed's too.
func (c *Clock) DuringSeed(real time.Time) bool { return !real.Before(c.realStart) }
