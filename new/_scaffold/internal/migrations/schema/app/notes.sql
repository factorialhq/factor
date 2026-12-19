-- An example org-owned table, the pattern every one follows: org_id defaults to the transaction's org, and row level
-- security keeps each org to its own rows. Queries don't filter on org_id themselves. Not forced on the tables' owner:
-- the app never works as the owner (app_role.sql), while migrations and pg_dump do, across orgs. Forced, an update in a
-- migration would silently change no rows, and pg_dump would fail.
create table notes(
    id uuid primary key default uuidv7(),
    org_id uuid not null default current_org_id() references orgs(id) on delete cascade,
    title text not null,
    body text not null,
    created_at timestamptz not null default now(),
    check (title != ''),
    check (body != '')
);

create index notes_org_id_idx on notes(org_id, created_at);

alter table notes enable row level security;
create policy notes_org on notes using (org_id = current_org_id());
