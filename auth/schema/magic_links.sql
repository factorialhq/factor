-- One-time sign-in links sent by email (auth/login's MagicLinks). A row is stored only once its email went out, and
-- keeps the SHA-256 of its token, never the token, which only the email has. The id is the link's own, made before the
-- send, so it's in the link.
create table magic_links(
    id uuid primary key,
    user_id uuid not null references users(id) on delete cascade,
    -- the address it went to: signing in names it, and the user's email can change after
    email text not null,
    digest text not null,
    created_at timestamptz not null default now(),
    expires_at timestamptz not null,
    -- when it signed in: a link works once
    consumed_at timestamptz
);

-- a user's latest links, for the request cooldown
create index magic_links_user_id_idx on magic_links(user_id, created_at desc);
