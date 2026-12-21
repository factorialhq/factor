-- A customer's Stripe subscriptions, as last read from Stripe, which each of their webhook events has done. Stripe is
-- the source of truth; a row is a copy kept so a request can check access without calling it.
create table billing_subscriptions(
    id uuid primary key default uuidv7(),
    customer_id uuid not null references billing_customers(id),
    stripe_subscription_id text not null,
    -- Stripe's status (active, trialing, past_due, canceled, ...) unchecked, so a new one Stripe adds still stores
    status text not null,
    -- the price of the item the processor chose: a subscription can have several items, each with its own price
    stripe_price_id text not null,
    -- how many of that price it pays for, from the same item: seats, for a plan sold per person. 0 for a metered price,
    -- which has no quantity.
    seats bigint not null default 1,
    -- from Stripe API 2025-03-31 this lives on each subscription item, not the subscription, so the processor takes it
    -- from the same item as stripe_price_id
    current_period_end timestamptz not null,
    cancel_at_period_end bool not null default false,
    -- when the read of Stripe this row was copied from started, by this database's clock. Every event has the
    -- subscription read again, and reads can finish out of order: one that started before the stored one leaves the row.
    read_at timestamptz not null,
    updated_at timestamptz not null default now(),
    check (stripe_subscription_id != ''),
    check (status != ''),
    check (stripe_price_id != ''),
    check (seats >= 0),
    unique (stripe_subscription_id)
);

-- a customer's subscriptions
create index billing_subscriptions_customer_id_idx on billing_subscriptions(customer_id);
