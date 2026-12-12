create table permissions(
    id uuid primary key default uuidv7(),
    name text not null,
    -- unique across the database, which is one tenant's; an app can drop permissions_name_key in its own schema for
    -- a scoped one
    unique (name)
);

create table role_permissions(
    permission_id uuid not null references permissions(id) on delete cascade,
    role_id uuid not null references roles(id) on delete cascade,
    primary key (permission_id, role_id)
);

