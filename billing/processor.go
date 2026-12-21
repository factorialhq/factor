package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/factorialhq/factor/jobqueue"
	"github.com/factorialhq/factor/pgtx"
	"github.com/factorialhq/factor/psql"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stripe/stripe-go/v87"
)

const (
	// EventTimeout bounds one event's processing: two short transactions, and a read of Stripe between them
	EventTimeout = 30 * time.Second
	// EventMaxAttempts runs end an event's job FAILED, about six hours with EventBackoff. The event is then FAILED too,
	// with why (see Register), and Resend in Stripe's dashboard queues it again (see WebhookHandler). Until then it's
	// RECEIVED: alert on those too (see Register).
	EventMaxAttempts = 12
)

// EventBackoff is how long after its attempts-th failed run an event is processed again: doubling from a minute up to
// an hour
var EventBackoff = jobqueue.Exponential(time.Minute, time.Hour)

/*
Register has q process the EventJobKind jobs WebhookHandler queues, through client (see Client.ProcessEvent). A job that
ends FAILED marks its event FAILED with why, unless it was PROCESSED. Until then a failed run leaves the event RECEIVED,
and a resend queues nothing: the job is still retrying.

An app alerts on events that aren't applied: what Gate lets through, and whom it turns away, waits on them. FAILED ones
alone would be hours late, as a job retries for about six (EventMaxAttempts), so alert on RECEIVED ones that are minutes
old too, which also catches a queue that isn't running them. A FAILED event resent from Stripe's dashboard counts from
when it first arrived. Each attempt's error is its job's last_error (jobs.subject_id is the event's id).

	select count(*) from billing_events
	where status = 'FAILED' or (status = 'RECEIVED' and received_at < now() - interval '15 minutes')
*/
func Register(q *jobqueue.Queue, client Client) {
	q.Handle(EventJobKind, jobqueue.Handler{
		Timeout:     EventTimeout,
		MaxAttempts: EventMaxAttempts,
		Backoff:     EventBackoff,
		Run: func(ctx context.Context, job jobqueue.Claimed) error {
			return client.ProcessEvent(ctx, job.SubjectId)
		},
		Failed: func(ctx context.Context, tx pgx.Tx, job jobqueue.Claimed, reason string) error {
			session := txSession{ctx, tx}
			event, err := client.Store.LockEvent(session, job.SubjectId)
			if errors.Is(err, ErrEventNotFound) {
				return nil
			}
			if err != nil || event.Status == EventProcessed {
				return err
			}
			return client.Store.MarkEvent(session, event.StripeEventId, EventFailed, reason)
		},
	})
}

/*
ProcessEvent applies stored event eventId (its billing_events.id) and marks it PROCESSED. An event already PROCESSED (a
job run again, or a second job for it) is left alone.

A subscription event only says which subscription changed: ProcessEvent reads that one from Stripe and stores what it
gets. Stripe sends events in any order and says not to order them by their created time, so a payload can be older than
what's stored. Reads are ordered instead, by when each started: every change has an event, whose read starts after the
change, so the last one to start has seen them all, and one that started earlier but finishes later is ignored. Events
replayed, late or twice store the same thing.

The read is made outside any transaction. Applying and marking the event PROCESSED then run in one that holds the event's
row lock. When either step fails, nothing is stored, the event stays as it was and the error is returned: the job keeps
it as its last_error and retries. Only when the job gives up does Register's hook mark the event FAILED, so a FAILED
event always needs someone, and one Stripe or the database briefly refused never shows as one. A RECEIVED one can need
someone as well (see Register's alert). What no retry fixes (a
malformed payload, or one naming a customer of another payer or a payer that doesn't exist) is a jobqueue.Permanent
error, which fails the job at once.

Only subscription events change a subscription. Stripe sends one whenever its status or period changes. An invoice event
(paid, payment failed) is marked PROCESSED and changes nothing: what it does to the subscription comes with the
subscription's own event.

A subscription event for a customer this app never stores (one made by hand in Stripe's dashboard rather than through
Checkout) fails as not stored yet on every run, and ends FAILED after EventMaxAttempts.
*/
func (c Client) ProcessEvent(ctx context.Context, eventId uuid.UUID) error {
	event, err := inEventTx(ctx, c, eventId, func(_ pgx.Tx, event Event) (Event, error) { return event, nil })
	if err != nil || event.Status == EventProcessed {
		return err
	}
	apply, err := c.prepareEvent(ctx, event)
	if err != nil {
		return err
	}
	_, err = inEventTx(ctx, c, eventId, func(tx pgx.Tx, event Event) (struct{}, error) {
		// processed by another job since
		if event.Status == EventProcessed {
			return struct{}{}, nil
		}
		session := txSession{ctx, tx}
		if err := apply(session); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, c.Store.MarkEvent(session, event.StripeEventId, EventProcessed, "")
	})
	return err
}

// inEventTx runs f in a transaction of its own that holds event eventId's row lock
func inEventTx[T any](ctx context.Context, c Client, eventId uuid.UUID, f func(tx pgx.Tx, event Event) (T, error)) (T, error) {
	return pgtx.RunAcquireWithin(ctx, c.Pool, jobqueue.ACQUIRE_WITHIN, true, func(tx pgx.Tx) (T, error) {
		event, err := c.Store.LockEvent(txSession{ctx, tx}, eventId)
		if err != nil {
			var none T
			if errors.Is(err, ErrEventNotFound) {
				err = jobqueue.Permanent(fmt.Errorf("billing: event %s isn't stored", eventId))
			}
			return none, err
		}
		return f(tx, event)
	})
}

// malformed is a Permanent error for a payload missing what processing needs
func malformed(event Event, format string, args ...any) error {
	return jobqueue.Permanent(fmt.Errorf("billing: event %s (%s): %s", event.StripeEventId, event.Type, fmt.Sprintf(format, args...)))
}

// prepareEvent does what event needs outside a transaction, reading its subscription from Stripe, and returns what then
// makes its changes in one
func (c Client) prepareEvent(ctx context.Context, event Event) (func(session psql.Session) error, error) {
	var parsed stripe.Event
	if err := json.Unmarshal(event.Payload, &parsed); err != nil {
		return nil, malformed(event, "unreadable payload: %v", err)
	}
	if parsed.Data == nil || parsed.Data.Object == nil {
		return nil, malformed(event, "no data object")
	}
	switch parsed.Type {
	case stripe.EventTypeCheckoutSessionCompleted, stripe.EventTypeCheckoutSessionAsyncPaymentSucceeded:
		var checkout stripe.CheckoutSession
		if err := json.Unmarshal(parsed.Data.Raw, &checkout); err != nil {
			return nil, malformed(event, "unreadable checkout session: %v", err)
		}
		return func(session psql.Session) error { return applyCheckout(session, c.Store, event, checkout) }, nil
	case stripe.EventTypeCustomerSubscriptionCreated, stripe.EventTypeCustomerSubscriptionUpdated, stripe.EventTypeCustomerSubscriptionDeleted:
		id, _ := parsed.Data.Object["id"].(string)
		if id == "" {
			return nil, malformed(event, "subscription without an id")
		}
		subscription, err := c.Stripe.GetSubscription(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("billing: reading subscription %s: %w", id, err)
		}
		// event.ReadAt is from before the read, so it orders this read among others of the subscription
		return func(session psql.Session) error { return applySubscription(session, c.Store, event, subscription) }, nil
	}
	// invoice events (see ProcessEvent), checkout.session.async_payment_failed, and any type WebhookEventTypes may add
	// before this handles it: nothing to store
	return func(psql.Session) error { return nil }, nil
}

/*
applyCheckout links the session's Stripe customer to the payer it names in client_reference_id. Client stores the
customer before Checkout starts, so it's usually linked already; one made elsewhere (a payment link) is stored for the
payer, whom only the app's foreign key on payer_id checks. A subscription's row comes from its own events, and a payment
has no table: marking the event PROCESSED records it done.
*/
func applyCheckout(session psql.Session, store Store, event Event, checkout stripe.CheckoutSession) error {
	if checkout.Customer == nil || checkout.Customer.ID == "" {
		if checkout.Mode == stripe.CheckoutSessionModeSubscription {
			return malformed(event, "subscription checkout %s has no customer", checkout.ID)
		}
		// a payment Checkout made no customer for: nobody to link
		return nil
	}
	stripeCustomerId := checkout.Customer.ID
	var payerId uuid.UUID
	if checkout.ClientReferenceID != "" {
		var err error
		if payerId, err = uuid.Parse(checkout.ClientReferenceID); err != nil {
			return malformed(event, "client_reference_id %q isn't a payer id", checkout.ClientReferenceID)
		}
	}
	customer, err := store.GetByStripeId(session, stripeCustomerId)
	switch {
	case errors.Is(err, ErrCustomerNotFound) && payerId == uuid.Nil && checkout.Mode != stripe.CheckoutSessionModeSubscription:
		// a payment by a customer of no payer here: nobody to link
		return nil
	case errors.Is(err, ErrCustomerNotFound) && payerId == uuid.Nil:
		return malformed(event, "customer %s isn't stored and the session names no payer", stripeCustomerId)
	case errors.Is(err, ErrCustomerNotFound):
		if customer, err = store.CreateCustomer(session, payerId, stripeCustomerId); err != nil {
			// it aborts the transaction, which ProcessEvent rolls back on any error
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23503" { // foreign_key_violation: the app's on payer_id
				return malformed(event, "client_reference_id %s is no payer", payerId)
			}
			return err
		}
		if customer.StripeCustomerId != stripeCustomerId {
			return malformed(event, "payer %s already has customer %s, not %s", payerId, customer.StripeCustomerId, stripeCustomerId)
		}
		return nil
	case err != nil:
		return err
	case payerId != uuid.Nil && customer.PayerId != payerId:
		return malformed(event, "customer %s is payer %s's, not %s", stripeCustomerId, customer.PayerId, payerId)
	}
	return nil
}

/*
applySubscription stores a subscription as read from Stripe for event: its status, the first item's price, seats (its
quantity) and period end (from API 2025-03-31 they're the item's), and whether it ends by then. The customer must be
stored: until checkout.session.completed links one made elsewhere, the event fails and retries.
*/
func applySubscription(session psql.Session, store Store, event Event, subscription *stripe.Subscription) error {
	if subscription.ID == "" || subscription.Customer == nil || subscription.Customer.ID == "" || subscription.Status == "" {
		return malformed(event, "subscription without an id, customer or status")
	}
	if subscription.Items == nil || len(subscription.Items.Data) == 0 || subscription.Items.Data[0].Price == nil ||
		subscription.Items.Data[0].Price.ID == "" || subscription.Items.Data[0].CurrentPeriodEnd <= 0 {
		return malformed(event, "subscription %s without an item's price and period end", subscription.ID)
	}
	customer, err := store.GetByStripeId(session, subscription.Customer.ID)
	if errors.Is(err, ErrCustomerNotFound) {
		return fmt.Errorf("billing: subscription %s's customer %s isn't stored yet", subscription.ID, subscription.Customer.ID)
	}
	if err != nil {
		return err
	}
	item := subscription.Items.Data[0]
	periodEnd := item.CurrentPeriodEnd
	_, err = store.UpsertSubscription(session, SubscriptionUpsert{
		CustomerId:           customer.Id,
		StripeSubscriptionId: subscription.ID,
		Status:               string(subscription.Status),
		StripePriceId:        item.Price.ID,
		Seats:                item.Quantity,
		CurrentPeriodEnd:     time.Unix(periodEnd, 0).UTC(),
		// cancel_at, which Stripe's portal sets from API 2025-03-31 instead, counts when it falls by the period's end
		CancelAtPeriodEnd: subscription.CancelAtPeriodEnd || subscription.CancelAt > 0 && subscription.CancelAt <= periodEnd,
		ReadAt:            event.ReadAt,
	})
	return err
}
