/*
Package jobqueue is a durable job queue in Postgres: emails, webhooks and the like, queued in the transaction that
wants them and run after it commits, retried with backoff until they succeed or run out of attempts.

Every app instance runs a Queue against the same table. A claim locks a kind's job due soonest and skips ones another
instance holds (FOR UPDATE SKIP LOCKED), so concurrent claims take different jobs. Claiming counts the attempt and
pushes the job's next attempt out by its lease, the kind's Timeout plus LEASE_MARGIN, before it runs, in its own short
transaction, so a runner that dies mid-run (a crash, a deploy, a panic) leaves it to be retried once the lease is up,
and it still runs out of attempts. No connection is held while a handler runs, so the row isn't locked then: the lease
is what keeps another instance off it. The run's context ends at its Timeout, and LEASE_MARGIN leaves the claim and a
handler's own recording after it room before the lease does. A run that fails is tried again after the kind's
Backoff; one that Stop cut short gets its attempt back and is tried again soon. Handlers must be idempotent: a run
whose result wasn't recorded runs again.

A job carries no payload: a kind's handler looks up what it needs by the job's SubjectId (say the invite it sends), and
a kind that needs more keeps it in a table of its own, keyed by it.

Finished jobs, DONE and FAILED, are kept for RETENTION, the log of what ran, then Prune deletes them. A dedupe key
holds while its job is kept: enqueued again later, it runs again.

Once per scheduled time: pkg/server's ClaimTick makes a scheduled pass run on one instance per tick. Work a tick queues
here gets a DedupeKey from TickKey, so every instance may enqueue it and it's added once.

The app's migrations create the table, in a schema on the search path:

	create table jobs(
	    id uuid primary key default uuidv7(),
	    kind text not null,
	    subject_id uuid,
	    status text not null default 'PENDING',
	    attempts int not null default 0,
	    next_attempt_at timestamptz not null default now(),
	    last_error text,
	    dedupe_key text,
	    created_at timestamptz not null default now(),
	    finished_at timestamptz,
	    check (status in ('PENDING', 'DONE', 'FAILED')),
	    check (attempts >= 0),
	    check ((status = 'PENDING') = (finished_at is null)),
	    unique (kind, dedupe_key)
	);
	create index jobs_due_idx on jobs(kind, next_attempt_at, id) where status = 'PENDING';
*/
package jobqueue

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/factorialhq/factor/perf"
	"github.com/factorialhq/factor/pgtx"
	"github.com/factorialhq/factor/psql"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// ERROR_MAX caps last_error, which can carry what another service sent
	ERROR_MAX = 1000
	// ACQUIRE_WITHIN: a runner gives up a pass rather than queue behind requests for a connection
	ACQUIRE_WITHIN = 5 * time.Second
	TX_TIMEOUT     = 10 * time.Second
	// LEASE_MARGIN is how long past its kind's Timeout a claim holds a job: room for the claim's transaction before the
	// run, and after it a handler's own recording and the queue's, each a transaction
	LEASE_MARGIN = 3 * TX_TIMEOUT
	// RETENTION is how long a finished job is kept before Prune deletes it
	RETENTION = 30 * 24 * time.Hour
	// PRUNE_BATCH is the most jobs one of Prune's transactions deletes, so each stays short
	PRUNE_BATCH = 5000
)

// Job is one to enqueue
type Job struct {
	Kind string
	// optional: what it acts on, which its handler looks up
	SubjectId uuid.UUID
	// optional: a kind's key enqueued again adds nothing, even after the first one ran
	DedupeKey string
}

/*
Enqueue adds jobs in session's transaction, so they run only if it commits. A job whose kind and DedupeKey are already
queued, or ran within RETENTION, is skipped. Returns how many it added.
*/
func Enqueue(session psql.Session, jobs ...Job) (int64, error) {
	if len(jobs) == 0 {
		return 0, nil
	}
	kinds, subjects, keys := make([]string, len(jobs)), make([]uuid.UUID, len(jobs)), make([]string, len(jobs))
	for i, job := range jobs {
		kinds[i], subjects[i], keys[i] = job.Kind, job.SubjectId, job.DedupeKey
	}
	tag, err := session.Querier().Exec(session.Context(), `insert into jobs (kind, subject_id, dedupe_key)
		select kind, nullif(subject_id, $4), nullif(dedupe_key, '')
		from unnest($1::text[], $2::uuid[], $3::text[]) as j(kind, subject_id, dedupe_key)
		on conflict (kind, dedupe_key) do nothing`, kinds, subjects, keys, uuid.Nil)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// TickKey is the DedupeKey of name's job for the scheduled time tick (pkg/server Tick), so it's enqueued once per tick
// however many instances enqueue it
func TickKey(name string, tick time.Time) string {
	return name + "@" + tick.UTC().Format(time.RFC3339)
}

// Claimed is a job a runner claimed, handed to its kind's handler
type Claimed struct {
	Id   uuid.UUID
	Kind string
	// zero when it was enqueued without one
	SubjectId uuid.UUID
	// counting this one
	Attempts    int
	MaxAttempts int
	// the last failed run's error
	LastError string
}

// Final says this is the last attempt: an error now fails the job
func (c Claimed) Final() bool {
	return c.Attempts >= c.MaxAttempts
}

type permanent struct{ error }

func (p permanent) Unwrap() error { return p.error }

// Permanent wraps an error that retrying won't fix: the job fails on it, with attempts left
func Permanent(err error) error {
	return permanent{err}
}

// Handler runs one kind of job
type Handler struct {
	// Run does the job. nil marks it DONE; an error retries it after the backoff, or fails it when it's Permanent or
	// the attempt was Final
	Run func(ctx context.Context, job Claimed) error
	// Timeout is how long Run may take: its context ends then. A kind's pass runs one job at a time, so it's how long
	// one stuck job holds up the rest of its kind
	Timeout time.Duration
	// MaxAttempts runs end the job FAILED
	MaxAttempts int
	// Backoff is how long after its attempts-th failed run the job is tried again (Exponential)
	Backoff func(attempts int) time.Duration
	// PerPass caps how many jobs of this kind each instance runs a Pass, say to stay under a provider's rate limit.
	// 0 is no cap
	PerPass int
	// Failed, when set, runs in the transaction that marks the job FAILED, with why: record it where the app shows it.
	// An error rolls the failure back, and the job is claimed and failed again after its lease, until the hook succeeds
	Failed func(ctx context.Context, tx pgx.Tx, job Claimed, reason string) error
}

// Exponential is a backoff doubling from first up to most
func Exponential(first, most time.Duration) func(attempts int) time.Duration {
	return func(attempts int) time.Duration {
		wait := first
		for i := 1; i < attempts && wait < most; i++ {
			wait *= 2
		}
		return min(wait, most)
	}
}

// Queue runs the jobs of the kinds it has handlers for. Set them up with Handle before the first RunDue or Pass
type Queue struct {
	pool     *pgxpool.Pool
	handlers map[string]Handler
	kinds    []string
	stopped  atomic.Bool
	// cancelled a grace after Stop: ends the run in flight
	halt    context.Context
	haltNow context.CancelFunc
}

func New(pool *pgxpool.Pool) *Queue {
	halt, haltNow := context.WithCancel(context.Background())
	return &Queue{pool: pool, handlers: map[string]Handler{}, halt: halt, haltNow: haltNow}
}

// Handle registers kind's handler. Jobs of kinds this instance has no handler for wait for one that does
func (q *Queue) Handle(kind string, h Handler) {
	if h.Run == nil || h.Timeout <= 0 || h.Backoff == nil || h.MaxAttempts < 1 || h.PerPass < 0 {
		panic("jobqueue: " + kind + "'s handler needs Run, Timeout, Backoff and MaxAttempts, and a PerPass of 0 or more")
	}
	if _, ok := q.handlers[kind]; !ok {
		q.kinds = append(q.kinds, kind)
	}
	q.handlers[kind] = h
}

/*
Stop makes passes in progress return after the job each is running, and later ones run nothing. Those jobs' contexts
are cancelled after grace, so shutting down doesn't wait out their leases; each gets its attempt back, to run again
soon.
*/
func (q *Queue) Stop(grace time.Duration) {
	if !q.stopped.Swap(true) {
		time.AfterFunc(grace, q.haltNow)
	}
}

/*
Pass runs kind's due jobs until none is left, at most its PerPass, and returns how many ran. Call it on a timer for each
of Kinds on every instance, a kind's passes never overlapping and each kind on a timer of its own, so a slow kind
doesn't hold up the others.
*/
func (q *Queue) Pass(ctx context.Context, kind string) int {
	per := q.handlers[kind].PerPass
	ran := 0
	for (per == 0 || ran < per) && !q.stopped.Load() && q.runDue(ctx, kind) {
		ran++
	}
	return ran
}

// Kinds lists the kinds this queue has handlers for, in the order they were registered
func (q *Queue) Kinds() []string {
	return slices.Clone(q.kinds)
}

// Unhandled lists the kinds of waiting jobs this queue has no handler for: they wait until an instance that has one runs
func (q *Queue) Unhandled(ctx context.Context) ([]string, error) {
	var kinds []string
	err := q.withTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `select distinct kind from jobs where status = 'PENDING' and kind <> all($1) order by kind`, q.kinds)
		if err != nil {
			return err
		}
		kinds, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	return kinds, err
}

func (q *Queue) withTx(ctx context.Context, work func(tx pgx.Tx) error) error {
	ctx, cancel := context.WithTimeout(ctx, TX_TIMEOUT)
	defer cancel()
	_, err := pgtx.RunAcquireWithin(ctx, q.pool, ACQUIRE_WITHIN, true, func(tx pgx.Tx) (struct{}, error) {
		return struct{}{}, work(tx)
	})
	return err
}

// RunDue claims a due job, of the first kind registered that has one, runs it and records how it went, ignoring
// PerPass. It says whether there was one. A panicking handler leaves its job to be retried after the lease its claim set
func (q *Queue) RunDue(ctx context.Context) bool {
	for _, kind := range q.kinds {
		if q.runDue(ctx, kind) {
			return true
		}
	}
	return false
}

// runDue is RunDue for one kind
func (q *Queue) runDue(ctx context.Context, kind string) bool {
	// a run is a unit of its own for the slow log, its queries labelled with its kind
	ctx = perf.WithOrigin(ctx, "job:"+kind)
	h := q.handlers[kind]
	job, claimed, err := q.claim(ctx, kind, h)
	if err != nil {
		log.Printf("jobqueue: claiming a %s job failed, retrying next pass: %v", kind, err)
		return false
	}
	if !claimed {
		return false
	}
	// only when earlier attempts never recorded a result: a failed run that used up the last one ends it below
	if job.Attempts > job.MaxAttempts {
		q.fail(ctx, h, job, fmt.Sprintf("Gave up after %d attempts. %s", job.MaxAttempts, job.LastError))
		return true
	}
	run_err := q.run(ctx, h, job)
	switch {
	case run_err == nil:
		q.record(ctx, job, "done", `update jobs set status = 'DONE', finished_at = now() where `+STILL_CLAIMED, job.Id, job.Attempts)
	case q.halt.Err() != nil:
		// Stop cut it short, a deploy and not the job's doing: its attempt back, and soon due for another instance
		log.Printf("jobqueue: %s job %s stopped mid-run, retrying: %v", job.Kind, job.Id, run_err)
		q.record(ctx, job, "stop", `update jobs set attempts = attempts - 1, next_attempt_at = now() where `+STILL_CLAIMED, job.Id, job.Attempts)
	case errors.As(run_err, &permanent{}) || job.Final():
		q.fail(ctx, h, job, run_err.Error())
	default:
		log.Printf("jobqueue: %s job %s failed (attempt %d), retrying: %v", job.Kind, job.Id, job.Attempts, run_err)
		q.record(ctx, job, "error", `update jobs set last_error = $3, next_attempt_at = now() + $4 * interval '1 millisecond'
			where `+STILL_CLAIMED, job.Id, job.Attempts, truncate(run_err.Error()), h.Backoff(job.Attempts).Milliseconds())
	}
	return true
}

// run runs job within its kind's Timeout, before its lease is up and another instance could claim it again. Its context
// also ends a grace after Stop
func (q *Queue) run(ctx context.Context, h Handler, job Claimed) error {
	ctx, cancel := context.WithTimeout(ctx, h.Timeout)
	defer cancel()
	defer context.AfterFunc(q.halt, cancel)()
	return h.Run(ctx, job)
}

/*
claim locks kind's job due soonest, skipping ones another runner holds, counts the attempt and holds the job for its
lease (Timeout plus LEASE_MARGIN), all before it runs. A run that records no result is retried once the lease is up.
*/
func (q *Queue) claim(ctx context.Context, kind string, h Handler) (Claimed, bool, error) {
	job := Claimed{Kind: kind, MaxAttempts: h.MaxAttempts}
	var found bool
	err := q.withTx(ctx, func(tx pgx.Tx) error {
		// status is a literal, not a parameter: jobs_due_idx is partial on it, and a cached statement's generic plan
		// can't use the index for a parameter
		err := tx.QueryRow(ctx, `update jobs set attempts = attempts + 1, next_attempt_at = now() + $3 * interval '1 millisecond'
			where id = (select id from jobs
				where status = 'PENDING' and kind = $1 and next_attempt_at <= now()
				order by next_attempt_at, id limit 1
				for update skip locked)
			returning id, coalesce(subject_id, $2), attempts, coalesce(last_error, '')`,
			kind, uuid.Nil, (h.Timeout+LEASE_MARGIN).Milliseconds()).Scan(&job.Id, &job.SubjectId, &job.Attempts, &job.LastError)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		found = err == nil
		return err
	})
	if err != nil {
		return Claimed{}, false, err
	}
	return job, found, nil
}

/*
fail ends a job FAILED with reason, and has its handler's Failed hook record it in the same transaction. When that
can't commit, the job stays waiting and is failed again once its claim's lease is up.
*/
func (q *Queue) fail(ctx context.Context, h Handler, job Claimed, reason string) {
	log.Printf("jobqueue: %s job %s failed: %s", job.Kind, job.Id, reason)
	err := q.withTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `update jobs set status = 'FAILED', finished_at = now(), last_error = $3 where `+STILL_CLAIMED,
			job.Id, job.Attempts, truncate(reason))
		if err != nil || tag.RowsAffected() == 0 || h.Failed == nil {
			return err
		}
		return h.Failed(ctx, tx, job, reason)
	})
	if err != nil {
		log.Printf("jobqueue: ERROR recording failed for %s job %s failed, failing it again after its lease: %v", job.Kind, job.Id, err)
	}
}

/*
Prune deletes the jobs that finished more than RETENTION ago, PRUNE_BATCH a transaction, and returns how many. Run it
now and then (daily) on any instance. It reads the table without an index, which RETENTION keeps small.
*/
func (q *Queue) Prune(ctx context.Context) (int64, error) {
	var total int64
	for {
		var deleted int64
		err := q.withTx(ctx, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `delete from jobs where id in (select id from jobs
				where status <> 'PENDING' and finished_at < now() - $1 * interval '1 millisecond' limit $2)`,
				RETENTION.Milliseconds(), PRUNE_BATCH)
			deleted = tag.RowsAffected()
			return err
		})
		total += deleted
		if err != nil || deleted < PRUNE_BATCH {
			return total, err
		}
	}
}

/*
STILL_CLAIMED matches job $1 while the claim that counted attempt $2 still holds it: a run that outlived its lease, the job
claimed again since, records nothing over the run that has it now. Every write of a result is fenced by it.
*/
const STILL_CLAIMED = `id = $1 and status = 'PENDING' and attempts = $2`

// record writes a run's result. When it can't, the job is claimed again after the lease its claim set
func (q *Queue) record(ctx context.Context, job Claimed, what string, sql string, args ...any) {
	err := q.withTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, sql, args...)
		return err
	})
	if err != nil {
		log.Printf("jobqueue: recording %s for %s job %s failed: %v", what, job.Kind, job.Id, err)
	}
}

func truncate(err string) string {
	if len(err) > ERROR_MAX {
		err = strings.ToValidUTF8(err[:ERROR_MAX], "")
	}
	return err
}
