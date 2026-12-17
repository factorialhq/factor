-- Stripe webhook events as they arrive, stored before they're processed. Stripe sends an event again until it's
-- answered, and sometimes after, so its id is unique: a second delivery finds the row, and is processed again only if
-- the row isn't PROCESSED (its processing failed, or never finished).
create table billing_events(
    id uuid primary key default uuidv7(),
    stripe_event_id text not null,
    -- Stripe's event type, e.g. checkout.session.completed
    type text not null,
    -- the event as Stripe sent it
    payload jsonb not null,
    status text not null default 'RECEIVED',
    received_at timestamptz not null default now(),
    -- when it was last processed, PROCESSED or FAILED
    processed_at timestamptz,
    -- why the last processing FAILED
    last_error text,
    check (stripe_event_id != ''),
    check (status in ('RECEIVED', 'PROCESSED', 'FAILED')),
    constraint billing_events_processed_at_check check ((status = 'RECEIVED') = (processed_at is null)),
    constraint billing_events_last_error_check check ((status = 'FAILED') = (last_error is not null)),
    unique (stripe_event_id)
);
