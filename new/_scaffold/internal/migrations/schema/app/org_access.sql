-- pkg/auth's roles, permissions and API keys, made per org: each row gets the org_id of the transaction that inserts it
-- (pkg/auth's queries don't name it), names and key hashes are unique per org, and row level security keeps each org to
-- its own. The unique constraints keep pkg/auth's names, so its ErrRoleNameTaken still sees roles_name_key. Users,
-- login sessions and magic links stay global: sign-in finds them before an org is known.
--
-- For a database whose permissions, role_permissions and API keys are empty, as the app wrote none before orgs: with rows
-- there, the migration fails on their missing org_id and changes nothing.

-- Nullable only for the admin role pkg/auth's schema seeds in 001_auth.sql, which belongs to no org (pg-schema-diff
-- writes no deletes), so no transaction sees it. The check, not valid so it skips that row, holds every other to an org:
-- each org makes its own admin role.
alter table roles add column org_id uuid default current_org_id() references orgs(id) on delete cascade;
alter table roles add constraint roles_org_id_check check (org_id is not null) not valid;
alter table roles drop constraint roles_name_key;
alter table roles add constraint roles_name_key unique (org_id, name);
-- for memberships' and role_permissions' foreign keys, which keep a role to its own org
alter table roles add constraint roles_id_org_id_key unique (id, org_id);
alter table roles enable row level security;
create policy roles_org on roles using (org_id = current_org_id());

alter table permissions add column org_id uuid not null default current_org_id() references orgs(id) on delete cascade;
alter table permissions drop constraint permissions_name_key;
alter table permissions add constraint permissions_name_key unique (org_id, name);
alter table permissions add constraint permissions_id_org_id_key unique (id, org_id);
alter table permissions enable row level security;
create policy permissions_org on permissions using (org_id = current_org_id());

-- a role holds only its own org's permissions
alter table role_permissions add column org_id uuid not null default current_org_id();
alter table role_permissions add constraint role_permissions_role_org_fkey
    foreign key (role_id, org_id) references roles(id, org_id) on delete cascade;
alter table role_permissions add constraint role_permissions_permission_org_fkey
    foreign key (permission_id, org_id) references permissions(id, org_id) on delete cascade;
alter table role_permissions enable row level security;
create policy role_permissions_org on role_permissions using (org_id = current_org_id());

-- a membership carries a user's role in an org (memberships.role_id), so pkg/auth's user_roles isn't used
drop table user_roles;

-- a key works in its own org: bearer sign-in has to know the org before it looks the key up
alter table api_keys add column org_id uuid not null default current_org_id() references orgs(id) on delete cascade;
alter table api_keys drop constraint api_keys_key_hash_key;
alter table api_keys add constraint api_keys_key_hash_key unique (org_id, key_hash);
alter table api_keys add constraint api_keys_id_org_id_key unique (id, org_id);
alter table api_keys enable row level security;
create policy api_keys_org on api_keys using (org_id = current_org_id());

-- the org the login session works in, which app's scope middleware uses while its user is still a member there; null,
-- or an org they left, is their oldest membership's
alter table login_sessions add column org_id uuid references orgs(id) on delete set null;
