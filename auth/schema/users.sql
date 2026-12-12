create table users(
    id uuid primary key default uuidv7(),
    email text not null,
    name text not null,
    active bool not null default true,
    -- any zone Postgres knows (users_time_zone_check); an app narrows what a person can pick in its own validation,
    -- never here
    time_zone text not null default 'UTC',
    created_at timestamptz not null default now(),
    -- login_sessions rows are purged on expiry, so the last login is kept here
    last_login_at timestamptz,
    check (email != ''),
    -- sign-in trims the email it's given (tabs and newlines too), so a stored one with spaces could never match
    check (email !~ '^\s|\s$')
);

-- sign-in matches emails whatever their case, so two users can't differ only by it. Unique across the database, which
-- is one tenant's; an app that keeps several in one can drop the index in its own schema for a scoped one.
create unique index users_lower_email_key on users (lower(email));

-- Every request sets its transaction's zone to the user's (set_config), which would fail on a zone Postgres doesn't
-- know. A trigger, as a check constraint can't run set_config. The check is set_config itself, so it accepts exactly
-- what each request will, then puts the zone back; a pg_timezone_names lookup instead reads every zone file, ~5-10ms
-- a row.
create function users_time_zone_check() returns trigger
language plpgsql
as $$
declare
    current_zone text := current_setting('timezone');
begin
    perform set_config('timezone', new.time_zone, true);
    perform set_config('timezone', current_zone, true);
    return null;
exception when invalid_parameter_value then
    raise exception 'user % has unknown time zone %', new.id, new.time_zone
        using errcode = '23514', constraint = 'users_time_zone_check';
end;
$$;

create constraint trigger users_time_zone_check after insert on users
for each row execute function users_time_zone_check();

-- an update writes every column, so only one that changes the zone checks it
create constraint trigger users_time_zone_update_check after update of time_zone on users
for each row when (old.time_zone is distinct from new.time_zone) execute function users_time_zone_check();
