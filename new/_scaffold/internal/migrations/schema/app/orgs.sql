-- The org a transaction works in, and who it works as: what app.NewSession set with set_config(..., true) from the
-- request's scope, null when none. Row level security on every org-owned table compares org_id with current_org_id(),
-- so a transaction with no org sees and writes no org's rows.
create function current_org_id() returns uuid
language sql stable
as $$ select nullif(current_setting('app.org_id', true), '')::uuid $$;

create function current_app_user_id() returns uuid
language sql stable
as $$ select nullif(current_setting('app.user_id', true), '')::uuid $$;

-- A tenant. Users are global (sign-in happens before an org is known); they belong to orgs through memberships.
create table orgs(
    id uuid primary key default uuidv7(),
    name text not null,
    created_at timestamptz not null default now(),
    check (name != '')
);

-- only the transaction's own org; creating one sets app.org_id to its new id first
alter table orgs enable row level security;
create policy orgs_current on orgs using (id = current_org_id());
