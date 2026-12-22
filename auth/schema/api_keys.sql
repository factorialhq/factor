create table api_keys(
    id uuid primary key default uuidv7(),
    key_hash bytea not null,
    key_type text not null,
    created_at timestamptz not null default now(),
    expires_at timestamptz not null default now() + interval '3 months',
    revoked_at timestamptz,
    -- when a request last signed in with it, to within a minute. Only UserApiKeySignIn records it, so null is never
    -- used or not tracked: an ORG key, or a USER key the app signs in with UserApiKeyByToken.
    last_used_at timestamptz,
    description text not null,
    -- USER keys belong to a user (user_api_keys below); ORG keys to the app's own table, which references
    -- api_keys(id, key_type) the same way
    check (key_type in ('USER', 'ORG')),
    check (expires_at > created_at),
    check (revoked_at is null or revoked_at >= created_at),
    -- a key is looked up by its hash alone. Unique across the database, which is one tenant's; an app can drop
    -- api_keys_key_hash_key in its own schema for a scoped one.
    unique (key_hash),
    unique (id, key_type)
);

create table user_api_keys(
    id uuid primary key default uuidv7(),
    api_key_id uuid not null,
    api_key_type text not null default 'USER',
    user_id uuid not null references users(id),
    check (api_key_type = 'USER'),
    unique (api_key_id),
    foreign key (api_key_id, api_key_type) references api_keys(id, key_type) on delete cascade
);

create index user_api_keys_user_id_idx on user_api_keys(user_id);

