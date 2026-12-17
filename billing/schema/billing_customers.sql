-- A user's Stripe customer: made once, the first time they pay, and kept so every later checkout and webhook finds
-- the same one. Not deleted with the user: their billing history stays.
create table billing_customers(
    id uuid primary key default uuidv7(),
    user_id uuid not null references users(id),
    stripe_customer_id text not null,
    created_at timestamptz not null default now(),
    check (stripe_customer_id != ''),
    -- one customer per user, so checkout never makes a second one for them
    unique (user_id),
    -- webhooks name the customer by Stripe's id
    unique (stripe_customer_id)
);
