create table roles(
    id uuid primary key default uuidv7(),
    name text not null,
    active bool not null default true,
    description text not null default 'give a short description',
    -- a new user gets it unless whoever adds them picks their roles; the app keeps admin-like roles from being one
    new_user_default bool not null default false,
    -- unique across the database, which is one tenant's; an app can drop roles_name_key in its own schema for a
    -- scoped one
    unique (name)
);

-- the app gives admin its meaning (all permissions, can't be modified); nothing in the auth package enforces it
insert into roles(name, description)
    values ('admin', 'Has all permissions and cannot be modified');

