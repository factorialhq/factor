-- A user's password, as an argon2id hash in PHC form (app's HashPassword), and how many sign-ins with it failed in a
-- row, which the password sign-in throttles on. Global like users, with no org_id or row level security: sign-in reads
-- it before an org is known.
-- Signing up writes a row before anything proves who owns the email, so a password here may be a squatter's: the
-- password link that activates the user (users.active, see password_links) has the email's owner set a new one first.
create table password_credentials(
    user_id uuid primary key references users(id) on delete cascade,
    password_hash text not null,
    -- sign-ins since the last right password, each counted before its password is checked, and when the last one was
    failed_attempts int not null default 0,
    last_failed_at timestamptz,
    created_at timestamptz not null default now(),
    check (password_hash like '$argon2id$%'),
    check (failed_attempts >= 0)
);
