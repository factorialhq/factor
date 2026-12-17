-- A customer's Stripe subscriptions, as their latest webhook event left them. Stripe is the source of truth; a row
-- is a copy kept so a request can check access without calling it.
create table billing_subscriptions(
    id uuid primary key default uuidv7(),
    customer_id uuid not null references billing_customers(id),
    stripe_subscription_id text not null,
    -- Stripe's status (active, trialing, past_due, canceled, ...) unchecked, so a new one Stripe adds still stores
    status text not null,
    -- the price of the item the processor chose: a subscription can have several items, each with its own price
    stripe_price_id text not null,
    -- from Stripe API 2025-03-31 this lives on each subscription item, not the subscription, so the processor takes it
    -- from the same item as stripe_price_id
    current_period_end timestamptz not null,
    cancel_at_period_end bool not null default false,
    -- when Stripe made the event this row was copied from. Stripe doesn't send events in order, so an older one
    -- arriving late (an update after the delete) leaves the row alone instead of reviving it. Event times are whole
    -- seconds: one from the same second applies, unless the row is canceled or incomplete_expired (terminal), which a
    -- same-second event never moves it out of, or the event is incomplete and the row isn't (Checkout's created and
    -- updated share a second, so a late created mustn't undo the payment).
    stripe_updated_at timestamptz not null,
    updated_at timestamptz not null default now(),
    check (stripe_subscription_id != ''),
    check (status != ''),
    check (stripe_price_id != ''),
    unique (stripe_subscription_id)
);

-- a customer's subscriptions
create index billing_subscriptions_customer_id_idx on billing_subscriptions(customer_id);
