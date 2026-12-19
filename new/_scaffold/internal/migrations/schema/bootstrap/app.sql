create schema if not exists app;

-- migrate.Run makes it before the first migration; declared here so the schema diff keeps it
create table if not exists db_migrations(
    version bigint not null primary key,
    started_at timestamp without time zone not null default now(),
    completed_at timestamp without time zone not null default clock_timestamp(),
    name text not null
);
