-- A user's place in an org, and their role there: what they may do in it is what the role holds (app's Session.Can).
-- One email signs in as one user, who can belong to many orgs, with a different role in each.
create table memberships(
    org_id uuid not null default current_org_id() references orgs(id) on delete cascade,
    user_id uuid not null references users(id) on delete cascade,
    role_id uuid not null,
    created_at timestamptz not null default now(),
    primary key (org_id, user_id),
    -- the role is the org's own
    foreign key (role_id, org_id) references roles(id, org_id)
);

-- a user's orgs, for the scope middleware
create index memberships_user_id_idx on memberships(user_id, created_at);
create index memberships_role_id_idx on memberships(role_id);

alter table memberships enable row level security;
create policy memberships_org on memberships using (org_id = current_org_id());
-- and, to read only and only before an org is picked, the signed-in user's own in every org: which orgs they may work
-- in. Policies OR together, so without the org check a user working in one org would see their memberships in others.
create policy memberships_own on memberships for select
    using (current_org_id() is null and user_id = current_app_user_id());

-- a user's key is theirs in one org, and goes when they leave it
alter table user_api_keys add column org_id uuid not null default current_org_id();
alter table user_api_keys add constraint user_api_keys_api_key_org_fkey
    foreign key (api_key_id, org_id) references api_keys(id, org_id) on delete cascade;
alter table user_api_keys add constraint user_api_keys_membership_fkey
    foreign key (org_id, user_id) references memberships(org_id, user_id) on delete cascade;
alter table user_api_keys enable row level security;
create policy user_api_keys_org on user_api_keys using (org_id = current_org_id());
