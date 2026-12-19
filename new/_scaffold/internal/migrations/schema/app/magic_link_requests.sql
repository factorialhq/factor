-- When each user last asked for a link by email: a sign-in link (app's queueMagicLink) or a password link (app's
-- password_links.go), which share the cooldown. It's written in the request's transaction, which parallel requests'
-- upserts of the row wait on, so they see each other's claim: magic_links and password_links get their row only once
-- the email went out, after commit, too late to stop the others.
create table magic_link_requests(
    user_id uuid primary key references users(id) on delete cascade,
    requested_at timestamptz not null default now()
);
