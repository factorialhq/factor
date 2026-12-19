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
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stripe/stripe-go/v87"
)

const (
	// EventTimeout bounds one event's processing: a transaction of database work, no Stripe calls
	EventTimeout = 30 * time.Second
	// EventMaxAttempts runs end an event's job FAILED, about six hours with EventBackoff. The event is then FAILED too,
	// with why (see Register), and Resend in Stripe's dashboard queues it again (see WebhookHandler).
	EventMaxAttempts = 12
)

// EventBackoff is how long after its attempts-th failed run an event is processed again: doubling from a minute up to
// an hour
var EventBackoff = jobqueue.Exponential(time.Minute, time.Hour)

/*
Register has q process the EventJobKind jobs WebhookHandler queues, each in a transaction on pool through store. A job
that ends FAILED marks its event FAILED with why, unless it was PROCESSED: a failure ProcessEvent couldn't record itself
(its transaction rolled back, it timed out, or the queue gave up on it) would otherwise leave the event RECEIVED, which a
resend doesn't queue again.
*/
func Register(q *jobqueue.Queue, pool *pgxpool.Pool, store Store) {
	q.Handle(EventJobKind, jobqueue.Handler{
		Timeout:     EventTimeout,
		MaxAttempts: EventMaxAttempts,
		Backoff:     EventBackoff,
		Run: func(ctx context.Context, job jobqueue.Claimed) error {
			return ProcessEvent(ctx, pool, store, job.SubjectId)
		},
		Failed: func(ctx context.Context, tx pgx.Tx, job jobqueue.Claimed, reason string) error {
			session := txSession{ctx, tx}
			event, err := store.LockEvent(session, job.SubjectId)
			if errors.Is(err, ErrEventNotFound) {
				return nil
			}
			if err != nil || event.Status == EventProcessed {
				return err
			}
			return store.MarkEvent(session, event.StripeEventId, EventFailed, reason)
		},
	})
}

/*
ProcessEvent applies stored event eventId (its billing_events.id) and marks it PROCESSED, in one transaction that holds
the event's row lock throughout, so a redelivery waits to see how it ended. An event already PROCESSED (a job run again,
or a second job for it) is left alone. Applying runs in a savepoint: when it fails, it's rolled back to that, the event
is marked FAILED with the error as its last_error, the transaction commits, and the error is returned so the job
retries; a payload that can't be applied however often it's tried (malformed, or naming a customer of another user or a
user that doesn't exist) is a jobqueue.Permanent error. A failure outside the savepoint rolls everything back and leaves
the event as it was, for the job's retry; when the job ends FAILED, Register's hook marks the event FAILED.

Applying is idempotent, and Stripe's event created time orders subscription writes: a subscription event applies only
when no older than the stored one's, so a replayed or late one never moves a subscription backwards.

Only subscription events change a subscription. Stripe sends one whenever its status or period changes, with its whole
state. An invoice event (paid, payment failed) is marked PROCESSED and changes nothing: what it does to the subscription
depends on which invoice it is and the account's settings (paying one doesn't always make it active), and a status
guessed from it would compete with the one Stripe reports.

A subscription event for a customer this app never stores (one made by hand in Stripe's dashboard rather than through
Checkout) fails as not stored yet on every run, and ends FAILED after EventMaxAttempts.
*/
func ProcessEvent(ctx context.Context, pool *pgxpool.Pool, store Store, eventId uuid.UUID) error {
	var applyErr error
	_, err := pgtx.RunAcquireWithin(ctx, pool, jobqueue.ACQUIRE_WITHIN, true, func(tx pgx.Tx) (struct{}, error) {
		session := txSession{ctx, tx}
		event, err := store.LockEvent(session, eventId)
		if errors.Is(err, ErrEventNotFound) {
			return struct{}{}, jobqueue.Permanent(fmt.Errorf("billing: event %s isn't stored", eventId))
		}
		if err != nil || event.Status == EventProcessed {
			return struct{}{}, err
		}
		savepoint, err := tx.Begin(ctx)
		if err != nil {
			return struct{}{}, err
		}
		if applyErr = applyEvent(txSession{ctx, savepoint}, store, event); applyErr != nil {
			if err := savepoint.Rollback(ctx); err != nil {
				return struct{}{}, err
			}
			return struct{}{}, store.MarkEvent(session, event.StripeEventId, EventFailed, applyErr.Error())
		}
		if err := savepoint.Commit(ctx); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, store.MarkEvent(session, event.StripeEventId, EventProcessed, "")
	})
	if err != nil {
		return err
	}
	return applyErr
}

// malformed is a Permanent error for a payload missing what processing needs
func malformed(event Event, format string, args ...any) error {
	return jobqueue.Permanent(fmt.Errorf("billing: event %s (%s): %s", event.StripeEventId, event.Type, fmt.Sprintf(format, args...)))
}

// applyEvent makes event's changes to customers and subscriptions in session
func applyEvent(session psql.Session, store Store, event Event) error {
	var parsed stripe.Event
	if err := json.Unmarshal(event.Payload, &parsed); err != nil {
		return malformed(event, "unreadable payload: %v", err)
	}
	if parsed.Created <= 0 || parsed.Data == nil || parsed.Data.Object == nil {
		return malformed(event, "no created time or data object")
	}
	at := time.Unix(parsed.Created, 0).UTC()
	switch parsed.Type {
	case stripe.EventTypeCheckoutSessionCompleted, stripe.EventTypeCheckoutSessionAsyncPaymentSucceeded:
		var checkout stripe.CheckoutSession
		if err := json.Unmarshal(parsed.Data.Raw, &checkout); err != nil {
			return malformed(event, "unreadable checkout session: %v", err)
		}
		return applyCheckout(session, store, event, checkout)
	case stripe.EventTypeCustomerSubscriptionCreated, stripe.EventTypeCustomerSubscriptionUpdated, stripe.EventTypeCustomerSubscriptionDeleted:
		var subscription stripe.Subscription
		if err := json.Unmarshal(parsed.Data.Raw, &subscription); err != nil {
			return malformed(event, "unreadable subscription: %v", err)
		}
		return applySubscription(session, store, event, subscription, parsed.Type == stripe.EventTypeCustomerSubscriptionDeleted, at)
	}
	// invoice events (see ProcessEvent), checkout.session.async_payment_failed, and any type WebhookEventTypes may add
	// before this handles it: nothing to store
	return nil
}

/*
applyCheckout links the session's Stripe customer to the user it names in client_reference_id. Client stores the
customer before Checkout starts, so it's usually linked already; one made elsewhere (a payment link) is stored for the
user. A subscription's row comes from its own events, and a payment has no table: marking the event PROCESSED records
it done.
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
	var userId uuid.UUID
	if checkout.ClientReferenceID != "" {
		var err error
		if userId, err = uuid.Parse(checkout.ClientReferenceID); err != nil {
			return malformed(event, "client_reference_id %q isn't a user id", checkout.ClientReferenceID)
		}
	}
	customer, err := store.GetByStripeId(session, stripeCustomerId)
	switch {
	case errors.Is(err, ErrCustomerNotFound) && userId == uuid.Nil && checkout.Mode != stripe.CheckoutSessionModeSubscription:
		// a payment by a customer of no user here: nobody to link
		return nil
	case errors.Is(err, ErrCustomerNotFound) && userId == uuid.Nil:
		return malformed(event, "customer %s isn't stored and the session names no user", stripeCustomerId)
	case errors.Is(err, ErrCustomerNotFound):
		if customer, err = store.CreateCustomer(session, userId, stripeCustomerId); err != nil {
			// it aborts the transaction, which ProcessEvent's savepoint rolls back
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23503" { // foreign_key_violation: user_id
				return malformed(event, "client_reference_id %s is no user", userId)
			}
			return err
		}
		if customer.StripeCustomerId != stripeCustomerId {
			return malformed(event, "user %s already has customer %s, not %s", userId, customer.StripeCustomerId, stripeCustomerId)
		}
		return nil
	case err != nil:
		return err
	case userId != uuid.Nil && customer.UserId != userId:
		return malformed(event, "customer %s is user %s's, not %s", stripeCustomerId, customer.UserId, userId)
	}
	return nil
}

/*
applySubscription stores a subscription as its event reports it: status (canceled once deleted), the first item's price
and period end (from API 2025-03-31 they're the item's), and whether it ends by then. The customer must be stored:
until checkout.session.completed links one made elsewhere, the event fails and retries.
*/
func applySubscription(session psql.Session, store Store, event Event, subscription stripe.Subscription, deleted bool, at time.Time) error {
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
	status := string(subscription.Status)
	if deleted {
		status = string(stripe.SubscriptionStatusCanceled)
	}
	periodEnd := item.CurrentPeriodEnd
	_, err = store.UpsertSubscription(session, SubscriptionUpsert{
		CustomerId:           customer.Id,
		StripeSubscriptionId: subscription.ID,
		Status:               status,
		StripePriceId:        item.Price.ID,
		CurrentPeriodEnd:     time.Unix(periodEnd, 0).UTC(),
		// cancel_at, which Stripe's portal sets from API 2025-03-31 instead, counts when it falls by the period's end
		CancelAtPeriodEnd: subscription.CancelAtPeriodEnd || subscription.CancelAt > 0 && subscription.CancelAt <= periodEnd,
		StripeUpdatedAt:   at,
	})
	return err
}
