-- A payer's Stripe customer: made once, the first time they pay, and kept so every later checkout and webhook finds
-- the same one. Not deleted with the payer: their billing history stays.
create table billing_customers(
    id uuid primary key default uuidv7(),
    -- who pays: a user, an org, whatever the app bills. This schema doesn't know which, so the app's own adds the foreign
    -- key: alter table billing_customers add foreign key (payer_id) references orgs(id)
    payer_id uuid not null,
    stripe_customer_id text not null,
    created_at timestamptz not null default now(),
    check (stripe_customer_id != ''),
    -- one customer per payer, so checkout never makes a second one for them
    unique (payer_id),
    -- webhooks name the customer by Stripe's id
    unique (stripe_customer_id)
);
