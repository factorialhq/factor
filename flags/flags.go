/*
Package flags turns parts of an app on or off from its database. The app defines each flag in code, with its default and
what it does; a row in feature_flags only overrides the default, so a fresh database needs nothing. Unknown rows (a flag
since removed from the code) are ignored.

Reads never touch the database: On reads a snapshot that Start loads and then polls, so a change made straight in SQL
reaches every instance within one poll. Set changes a flag and, when its session's querier is a pgtx.AfterCommitter,
reloads this instance's snapshot once the write commits.

Every change is audited: a trigger on feature_flags writes who made it and when to feature_flag_changes, and refuses a
change whose transaction doesn't say who is making it. Who may change a flag is the app's call: this package has no
permission model and no UI. Changing one in SQL works everywhere:

	begin;
	set local flags.changed_by = 'you@example.com';
	insert into feature_flags (name, enabled) values ('queues', true)
	on conflict (name) do update set enabled = excluded.enabled, updated_at = now();
	commit;

The app's migrations create the tables and triggers:

	-- Feature flags (pkg/flags): a row overrides the default the app's code gives the flag; without one the default applies.
	create table feature_flags(
	    name text primary key check (name ~ '^[a-z][a-z0-9_]*$'),
	    enabled boolean not null,
	    updated_at timestamptz not null default now()
	);

	-- Every change to feature_flags, however it was made (staff page, psql, a migration): the trigger below writes one row
	-- per insert, update or delete, and nothing updates or deletes these. enabled is null for a deleted row, when the flag
	-- went back to its default. changed_by is free text, not an actors reference, on purpose: pkg/flags is app-agnostic
	-- and changes are often made by hand in SQL.
	create table feature_flag_changes(
	    id bigint generated always as identity primary key,
	    name text not null,
	    enabled boolean,
	    changed_by text not null check (changed_by <> ''),
	    changed_at timestamptz not null default now()
	);

	-- Records the change, refusing it unless the transaction says who is making it:
	--   begin; set local flags.changed_by = 'you@example.com'; insert into feature_flags ...; commit;
	create function feature_flags_record_change()
	    returns trigger language plpgsql as $$
	declare
	    who text := nullif(current_setting('flags.changed_by', true), '');
	begin
	    if who is null then
	        raise exception 'feature_flags changes are audited: first set local flags.changed_by = ''you@example.com''';
	    end if;
	    if tg_op = 'DELETE' then
	        insert into feature_flag_changes (name, enabled, changed_by) values (old.name, null, who);
	        return old;
	    end if;
	    insert into feature_flag_changes (name, enabled, changed_by) values (new.name, new.enabled, who);
	    return new;
	end;
	$$;

	create trigger feature_flags_record_change
	    after insert or update or delete on feature_flags
	    for each row execute function feature_flags_record_change();

	-- truncate fires no row triggers, so it would skip the audit: refused. Delete the rows instead.
	create function feature_flags_refuse_truncate()
	    returns trigger language plpgsql as $$
	begin
	    raise exception 'feature_flags changes are audited: delete the rows instead of truncating';
	end;
	$$;

	create trigger feature_flags_refuse_truncate
	    before truncate on feature_flags
	    for each statement execute function feature_flags_refuse_truncate();
*/
package flags

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sync/atomic"
	"time"

	"github.com/factorialhq/factor/pgtx"
	"github.com/factorialhq/factor/psql"
)

type Flag struct {
	// lower snake case, the row's name
	Name string
	// what turning it on does, for whoever changes it
	Description string
	Default     bool
}

// State is a flag with its current value, and when a row last set it (zero without one)
type State struct {
	Flag
	Enabled   bool
	UpdatedAt time.Time
}

// Change is one row of feature_flag_changes: who set a flag to what, and when. Enabled is nil when its row was
// deleted, putting the flag back to its default.
type Change struct {
	Name      string
	Enabled   *bool
	ChangedBy string
	ChangedAt time.Time
}

// Overridden is whether a row sets the flag, even to its default
func (s State) Overridden() bool {
	return !s.UpdatedAt.IsZero()
}

type Registry struct {
	flags  []Flag
	byName map[string]Flag
	// the rows last loaded, by name; nil until the first Load, when every flag is its default
	rows atomic.Pointer[map[string]bool]
	// what Start loads through, and Set reloads through
	pool atomic.Pointer[psql.Querier]
}

var NAME = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// ErrUndefined is Set's error for a name the registry doesn't have
var ErrUndefined = errors.New("flags: not defined")

// POLL_TIMEOUT bounds each poll: a poll that can't get a connection soon gives up and keeps the last snapshot
const POLL_TIMEOUT = 3 * time.Second

// New is a registry of the app's flags, those given here and any Define adds. It panics on a malformed or repeated
// name: the list is code, not input.
func New(flags ...Flag) *Registry {
	r := &Registry{byName: map[string]Flag{}}
	for _, flag := range flags {
		r.Define(flag)
	}
	return r
}

/*
Define adds a flag and returns it, so a flag is declared and registered in one line and can't be left out of the
registry (On panics on one that isn't in it):

	var REGISTRY = flags.New()
	var QUEUES = REGISTRY.Define(flags.Flag{Name: "queues", ...})

Package-level only: it isn't safe alongside On, Load or Start. It panics on a malformed or repeated name.
*/
func (r *Registry) Define(flag Flag) Flag {
	if !NAME.MatchString(flag.Name) {
		panic(fmt.Sprintf("flags: name %q is not lower snake case", flag.Name))
	}
	if _, ok := r.byName[flag.Name]; ok {
		panic(fmt.Sprintf("flags: %q defined twice", flag.Name))
	}
	r.flags = append(r.flags, flag)
	r.byName[flag.Name] = flag
	return flag
}

// On is whether the flag is on, from the snapshot. It panics on a flag the registry doesn't have.
func (r *Registry) On(flag Flag) bool {
	defined, ok := r.byName[flag.Name]
	if !ok {
		panic(fmt.Sprintf("flags: %q is not defined", flag.Name))
	}
	if rows := r.rows.Load(); rows != nil {
		if enabled, ok := (*rows)[flag.Name]; ok {
			return enabled
		}
	}
	return defined.Default
}

type row struct {
	name       string
	enabled    bool
	updated_at time.Time
}

func (r *Registry) read(session psql.Session) ([]row, error) {
	rows, err := session.Querier().Query(session.Context(), `select name, enabled, updated_at from feature_flags`)
	if err != nil {
		return nil, fmt.Errorf("flags: reading feature_flags: %w", err)
	}
	defer rows.Close()
	var out []row
	for rows.Next() {
		var x row
		if err := rows.Scan(&x.name, &x.enabled, &x.updated_at); err != nil {
			return nil, fmt.Errorf("flags: reading feature_flags: %w", err)
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// Load replaces the snapshot with the table as it is now
func (r *Registry) Load(session psql.Session) error {
	rows, err := r.read(session)
	if err != nil {
		return err
	}
	snapshot := make(map[string]bool, len(rows))
	for _, x := range rows {
		if _, ok := r.byName[x.name]; ok {
			snapshot[x.name] = x.enabled
		}
	}
	r.rows.Store(&snapshot)
	return nil
}

type poolSession struct {
	ctx     context.Context
	querier psql.Querier
}

func (s poolSession) Context() context.Context { return s.ctx }
func (s poolSession) Querier() psql.Querier    { return s.querier }

/*
Start loads the snapshot, then keeps loading it every interval on its own goroutine until ctx ends. A failed poll is
logged and keeps the last snapshot; a failed first load is returned, since the app would run on defaults it didn't
choose. pool is usually the app's connection pool, and Set reloads through it too.
*/
func (r *Registry) Start(ctx context.Context, pool psql.Querier, every time.Duration) error {
	r.pool.Store(&pool)
	if err := r.Load(poolSession{ctx: ctx, querier: pool}); err != nil {
		return err
	}
	go func() {
		ticker := time.NewTicker(every)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				r.reload(ctx, min(every, POLL_TIMEOUT), "poll")
			}
		}
	}()
	return nil
}

// reload loads the snapshot through Start's pool within timeout, logging a failure. Before Start it does nothing.
func (r *Registry) reload(ctx context.Context, timeout time.Duration, why string) {
	pool := r.pool.Load()
	if pool == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := r.Load(poolSession{ctx: ctx, querier: *pool}); err != nil && ctx.Err() == nil {
		slog.Warn("flags: "+why+" failed, keeping the last snapshot", "err", err)
	}
}

// List is every flag in the order the registry defines them, with its value in the table now (not the snapshot)
func (r *Registry) List(session psql.Session) ([]State, error) {
	rows, err := r.read(session)
	if err != nil {
		return nil, err
	}
	byName := make(map[string]row, len(rows))
	for _, x := range rows {
		byName[x.name] = x
	}
	states := make([]State, 0, len(r.flags))
	for _, flag := range r.flags {
		state := State{Flag: flag, Enabled: flag.Default}
		if x, ok := byName[flag.Name]; ok {
			state.Enabled, state.UpdatedAt = x.enabled, x.updated_at
		}
		states = append(states, state)
	}
	return states, nil
}

// Changes is the most recent changes to any flag, newest first, at most limit of them
func (r *Registry) Changes(session psql.Session, limit int) ([]Change, error) {
	rows, err := session.Querier().Query(session.Context(),
		`select name, enabled, changed_by, changed_at from feature_flag_changes order by id desc limit $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("flags: reading feature_flag_changes: %w", err)
	}
	defer rows.Close()
	var out []Change
	for rows.Next() {
		var c Change
		if err := rows.Scan(&c.Name, &c.Enabled, &c.ChangedBy, &c.ChangedAt); err != nil {
			return nil, fmt.Errorf("flags: reading feature_flag_changes: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

/*
Set turns a defined flag on or off in the session's transaction, audited as by's change (see the package doc). In a
pgtx transaction it logs the change and reloads the snapshot once it commits; otherwise it logs now and the snapshot
catches up at the next poll. An unknown name is ErrUndefined, not a panic: it may come from a request.
*/
func (r *Registry) Set(session psql.Session, name string, enabled bool, by string) error {
	if _, ok := r.byName[name]; !ok {
		return fmt.Errorf("%w: %q", ErrUndefined, name)
	}
	if by == "" {
		return fmt.Errorf("flags: setting %q: who is making the change is required", name)
	}
	// one statement, so the audit setting and the write share a transaction even outside one: set_config runs while
	// the select produces the row, before the trigger that reads it
	_, err := session.Querier().Exec(session.Context(), `insert into feature_flags (name, enabled)
		select $1, $2 from (select set_config('flags.changed_by', $3, true)) as audit
		on conflict (name) do update set enabled = excluded.enabled, updated_at = now()`,
		name, enabled, by)
	if err != nil {
		return fmt.Errorf("flags: setting %q: %w", name, err)
	}
	logged := func() { slog.Info("flags: set", "name", name, "enabled", enabled, "by", by) }
	committer, ok := session.Querier().(pgtx.AfterCommitter)
	if !ok {
		logged()
		return nil
	}
	committer.AfterCommit(func() {
		logged()
		// the request's context without its cancel: the request may be over by the time this runs
		r.reload(context.WithoutCancel(session.Context()), POLL_TIMEOUT, "reload after set")
	})
	return nil
}

/*
SetForTest overrides one flag in the snapshot and returns what puts the snapshot back. The snapshot is process wide:
call it only from a test that doesn't call t.Parallel. Go runs top-level parallel tests after the sequential ones
finish, so they never see the override.
*/
func (r *Registry) SetForTest(flag Flag, enabled bool) (restore func()) {
	if _, ok := r.byName[flag.Name]; !ok {
		panic(fmt.Sprintf("flags: %q is not defined", flag.Name))
	}
	previous := r.rows.Load()
	next := map[string]bool{}
	if previous != nil {
		for name, value := range *previous {
			next[name] = value
		}
	}
	next[flag.Name] = enabled
	r.rows.Store(&next)
	return func() { r.rows.Store(previous) }
}
