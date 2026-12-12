create table login_sessions(
    session_key text primary key,
    user_id uuid not null references users(id) on delete cascade,
    created_at timestamptz not null default now(),
    expires_at timestamptz not null default now() + interval '24 hours'
);

-- a user can be logged in on several devices at once
create index login_sessions_user_id_idx on login_sessions(user_id);
