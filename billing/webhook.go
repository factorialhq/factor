package billing

import (
	"errors"
	"io"
	"log"
	"net/http"
	"slices"

	"github.com/factorialhq/factor/jobqueue"
	"github.com/factorialhq/factor/pgtx"
	"github.com/factorialhq/factor/psql"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stripe/stripe-go/v87"
	"github.com/stripe/stripe-go/v87/webhook"
)

const (
	// EventJobKind is the job WebhookHandler queues for each new event, its SubjectId the event's billing_events.id.
	// Register handles it.
	EventJobKind = "billing.event"
	// MaxWebhookBody caps a webhook request's body. Stripe's events are far smaller; a larger body is refused with 413.
	MaxWebhookBody = 1 << 20
)

// WebhookEventTypes are the Stripe events WebhookHandler stores. It answers any other with 200 and drops it, so an
// endpoint subscribed to more doesn't make Stripe retry them.
var WebhookEventTypes = []stripe.EventType{
	stripe.EventTypeCheckoutSessionCompleted,
	// a delayed method (a bank debit) completes Checkout unpaid, and one of these says days later how the payment went
	stripe.EventTypeCheckoutSessionAsyncPaymentSucceeded,
	stripe.EventTypeCheckoutSessionAsyncPaymentFailed,
	stripe.EventTypeCustomerSubscriptionCreated,
	stripe.EventTypeCustomerSubscriptionUpdated,
	stripe.EventTypeCustomerSubscriptionDeleted,
	stripe.EventTypeInvoicePaid,
	stripe.EventTypeInvoicePaymentFailed,
}

// Enqueue queues jobs in session's transaction: jobqueue.Enqueue in an app, a fake in tests
type Enqueue func(session psql.Session, jobs ...jobqueue.Job) (int64, error)

var _ Enqueue = jobqueue.Enqueue

/*
WebhookHandler receives Stripe's webhook events, at whatever route the app mounts it on. It checks the Stripe-Signature
header against signingSecret (the endpoint's whsec_..., required) with stripe-go's webhook.ConstructEvent: a bad or
missing signature, one older than its default tolerance (5 minutes), or an event from an API release train other than
stripe.APIVersion's (the endpoint must be made with it) gets 400, and the reason is logged. An endpoint's API version
can't be changed: before a stripe-go upgrade to another train, make a second endpoint on the new version, with a route
and signing secret of its own, and remove the old one once its events have arrived. One of WebhookEventTypes is stored with store's InsertEvent and an EventJobKind job queued for it through enqueue (DedupeKey the Stripe event id),
both in one transaction on pool, then answered 200; processing is the job's. A redelivery of a stored event gets 200
and queues nothing, unless its processing FAILED: then it's RECEIVED again with a new job, so Resend in Stripe's
dashboard retries it. Either way it first waits for the event row's lock, so processing that holds it should stay
short. Only our own failures (the database, enqueue) get 5xx, so Stripe sends the event again.
*/
func WebhookHandler(pool *pgxpool.Pool, store Store, enqueue Enqueue, signingSecret string) (http.Handler, error) {
	if signingSecret == "" {
		// an empty secret would accept a signature anyone can compute
		return nil, errors.New("billing: the webhook needs Stripe's signing secret")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxWebhookBody))
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			log.Printf("billing: webhook body over %d bytes refused", MaxWebhookBody)
			http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
			return
		}
		if err != nil {
			http.Error(w, "unreadable body", http.StatusBadRequest)
			return
		}
		event, err := webhook.ConstructEvent(body, r.Header.Get("Stripe-Signature"), signingSecret)
		if err != nil {
			// logged, not echoed: an API release-train mismatch also lands here and looks like a bad secret otherwise
			log.Printf("billing: webhook event refused: %v", err)
			http.Error(w, "invalid event", http.StatusBadRequest)
			return
		}
		if !slices.Contains(WebhookEventTypes, event.Type) {
			w.WriteHeader(http.StatusOK)
			return
		}
		ctx := r.Context()
		_, err = pgtx.Run(ctx, pool, true, func(tx pgx.Tx) (struct{}, error) {
			session := txSession{ctx, tx}
			inserted, err := store.InsertEvent(session, EventInsert{StripeEventId: event.ID, Type: string(event.Type), Payload: body})
			if err != nil || !inserted.New && inserted.Status != EventFailed {
				return struct{}{}, err
			}
			dedupeKey := event.ID
			if !inserted.New {
				// RECEIVED again, so another redelivery queues nothing. A key of its own, as the queue keeps the failed
				// job's and would skip the same one.
				if err := store.MarkEvent(session, event.ID, EventReceived, ""); err != nil {
					return struct{}{}, err
				}
				dedupeKey += ":" + uuid.NewString()
			}
			_, err = enqueue(session, jobqueue.Job{Kind: EventJobKind, SubjectId: inserted.Id, DedupeKey: dedupeKey})
			return struct{}{}, err
		})
		if err != nil {
			log.Printf("billing: storing webhook event %s: %v", event.ID, err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}), nil
}
