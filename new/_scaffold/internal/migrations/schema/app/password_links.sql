-- Links that set a user's password (app's password_links.go): signing up mails one to verify the email, and the
-- resend and forgot password forms mail another. Opening one has its user set a new password, which activates them
-- (users.active) and signs them in. pkg/auth's magic_links only sign in active users, so these are the app's own. Like
-- magic_links, a row is stored only once its email went out, and holds the token's SHA-256 digest, not the token.
-- Global like users, with no org_id or row level security: it's used before an org is known.
create table password_links(
    id uuid primary key,
    user_id uuid not null references users(id) on delete cascade,
    -- the address it went to: it sets a password only while the user still has it
    email text not null,
    digest text not null,
    created_at timestamptz not null default now(),
    expires_at timestamptz not null
);

-- setting a password deletes the user's other links
create index password_links_user_id_idx on password_links(user_id);
