package billing

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/factorialhq/factor/psql"

	"github.com/google/uuid"
)

var (
	// ErrCustomerNotFound is a lookup that matched no customer
	ErrCustomerNotFound = errors.New("billing: customer not found")
	// ErrEventNotFound is a webhook event never stored
	ErrEventNotFound = errors.New("billing: event not found")
)

// Customer is a billing_customers row: user UserId's Stripe customer
type Customer struct {
	Id               uuid.UUID `db:"id"`
	UserId           uuid.UUID `db:"user_id"`
	StripeCustomerId string    `db:"stripe_customer_id"`
	CreatedAt        time.Time `db:"created_at"`
}

// EventStatus is how far a webhook event got: stored, processed, or its last processing failed
type EventStatus string

const (
	EventReceived  EventStatus = "RECEIVED"
	EventProcessed EventStatus = "PROCESSED"
	EventFailed    EventStatus = "FAILED"
)

// EventInsert is a webhook event as Stripe sent it
type EventInsert struct {
	StripeEventId string
	Type          string
	Payload       json.RawMessage
}

// InsertedEvent is what InsertEvent found: the stored event's id, whether the delivery is new, and its status
type InsertedEvent struct {
	// Id is the stored event's billing_events.id, new or not
	Id uuid.UUID
	// New is whether this delivery stored the event: false when Stripe sent it before
	New bool
	// Status is the stored event's: RECEIVED when new, else what its last processing left
	Status EventStatus
}

// NeedsProcessing is whether the event still has to be processed: it's new, its processing failed, or it was stored
// but never marked
func (e InsertedEvent) NeedsProcessing() bool {
	return e.Status != EventProcessed
}

// Event is a stored billing_events row, as the processor reads it
type Event struct {
	Id            uuid.UUID       `db:"id"`
	StripeEventId string          `db:"stripe_event_id"`
	Type          string          `db:"type"`
	Payload       json.RawMessage `db:"payload"`
	Status        EventStatus     `db:"status"`
}

// Subscription is a billing_subscriptions row, as Stripe last reported it
type Subscription struct {
	Id                   uuid.UUID `db:"id"`
	CustomerId           uuid.UUID `db:"customer_id"`
	StripeSubscriptionId string    `db:"stripe_subscription_id"`
	// Stripe's own status: active, trialing, past_due, canceled, ...
	Status            string    `db:"status"`
	StripePriceId     string    `db:"stripe_price_id"`
	CurrentPeriodEnd  time.Time `db:"current_period_end"`
	CancelAtPeriodEnd bool      `db:"cancel_at_period_end"`
	// when Stripe made the event the row was copied from
	StripeUpdatedAt time.Time `db:"stripe_updated_at"`
	UpdatedAt       time.Time `db:"updated_at"`
}

// SubscriptionUpsert is a subscription as a Stripe event reports it
type SubscriptionUpsert struct {
	CustomerId           uuid.UUID
	StripeSubscriptionId string
	Status               string
	StripePriceId        string
	CurrentPeriodEnd     time.Time
	CancelAtPeriodEnd    bool
	// StripeUpdatedAt is when Stripe made the event reporting it (the event's created, whole seconds). Older than the
	// stored one leaves the stored one; the same second leaves it only when it's canceled or incomplete_expired, or
	// this one is incomplete and it isn't.
	StripeUpdatedAt time.Time
}

/*
Store is what billing needs from customers, webhook events and subscriptions. Every operation runs in the caller's
session (its transaction) and never commits.
*/
type Store interface {
	// CustomerForUser is user userId's customer, or ErrCustomerNotFound
	CustomerForUser(session psql.Session, userId uuid.UUID) (Customer, error)
	// CreateCustomer stores the Stripe customer made for user userId. A user has one: when they already do (a double
	// click), it's returned unchanged and stripeCustomerId isn't stored.
	CreateCustomer(session psql.Session, userId uuid.UUID, stripeCustomerId string) (Customer, error)
	// GetByStripeId is the customer with Stripe's id stripeCustomerId, or ErrCustomerNotFound
	GetByStripeId(session psql.Session, stripeCustomerId string) (Customer, error)

	// InsertEvent stores a webhook event as RECEIVED and returns its id, whether it's new and its stored status. When
	// Stripe sent it before, the stored one is left as it was; it still NeedsProcessing unless it was PROCESSED. It
	// locks the event's row until the session's transaction ends, and a redelivery waits for that. A caller that
	// processes the event as it stores it must insert, process and MarkEvent in one transaction: then a redelivery sees
	// how the first one's processing ended instead of processing it at the same time. (WebhookHandler doesn't process:
	// it stores the event and queues a job in one short transaction.) Two rules follow, since the lock is held throughout:
	//   - run processing in a savepoint, and on its error roll back to the savepoint, then MarkEvent FAILED and commit.
	//     Returning the error instead rolls back the whole transaction, the event row and FAILED mark with it.
	//   - make no Stripe API calls inside it: everything processing needs is in the event's payload, and a slow call
	//     would hold the lock (and a connection) while redeliveries queue behind it.
	InsertEvent(session psql.Session, event EventInsert) (InsertedEvent, error)
	// MarkEvent sets the status of event stripeEventId: PROCESSED or FAILED stamp processed_at, and FAILED keeps
	// errorMessage (required) as last_error; RECEIVED puts it back to unprocessed. ErrEventNotFound when it was never
	// stored. Marking FAILED after processing failed needs the savepoint InsertEvent describes: in a transaction the
	// failure aborted, or one the caller then rolls back, the mark is lost.
	MarkEvent(session psql.Session, stripeEventId string, status EventStatus, errorMessage string) error
	// LockEvent is the stored event with billing_events id id, or ErrEventNotFound. It locks the event's row until the
	// session's transaction ends, as InsertEvent does: a redelivery waits for the processing holding it.
	LockEvent(session psql.Session, id uuid.UUID) (Event, error)

	// UpsertSubscription stores a subscription, or overwrites the one with its Stripe id unless that one came from a
	// later Stripe event (StripeUpdatedAt), and returns the stored one. Event times are whole seconds: an event from the
	// same second as the stored one overwrites it, except one that's canceled or incomplete_expired (terminal), so a
	// same-second update arriving after the delete doesn't revive it, and except an incomplete one when the stored one
	// isn't, so Checkout's same-second created (incomplete) arriving after its updated (active) doesn't undo the payment.
	UpsertSubscription(session psql.Session, subscription SubscriptionUpsert) (Subscription, error)
	// SubscriptionsForUser is every subscription of user userId's customer, in any status, the latest period end first.
	// None when the user has no customer.
	SubscriptionsForUser(session psql.Session, userId uuid.UUID) ([]Subscription, error)
}

// Postgres is the Store on the tables of schema/, found through the connection's search_path
type Postgres struct{}

var _ Store = Postgres{}

const (
	customersTable     = "billing_customers"
	eventsTable        = "billing_events"
	subscriptionsTable = "billing_subscriptions"
)

var (
	customerColumns     = []string{"id", "user_id", "stripe_customer_id", "created_at"}
	eventColumns        = []string{"id", "stripe_event_id", "type", "payload", "status"}
	subscriptionColumns = []string{"id", "customer_id", "stripe_subscription_id", "status", "stripe_price_id", "current_period_end",
		"cancel_at_period_end", "stripe_updated_at", "updated_at"}
)

func raws(names []string) []psql.Expr {
	cols := make([]psql.Expr, len(names))
	for i, name := range names {
		cols[i] = psql.Raw(name)
	}
	return cols
}

var now = psql.Raw("now()")

// terminalStatuses are the Stripe subscription statuses a subscription never leaves
var terminalStatuses = []psql.Expr{psql.Arg("canceled"), psql.Arg("incomplete_expired")}

// incomplete is a new subscription's first status, before its first payment: a same-second event never moves one back
// to it
const incomplete = "incomplete"

func customerWhere(session psql.Session, where psql.Expr) (Customer, error) {
	customers, err := psql.Scan[Customer](session, psql.Select(raws(customerColumns)...).From(psql.Raw(customersTable)).Where(where))
	if err != nil {
		return Customer{}, err
	}
	if len(customers) == 0 {
		return Customer{}, ErrCustomerNotFound
	}
	return customers[0], nil
}

func (Postgres) CustomerForUser(session psql.Session, userId uuid.UUID) (Customer, error) {
	return customerWhere(session, psql.Raw("user_id").EQ(psql.Arg(userId)))
}

func (Postgres) GetByStripeId(session psql.Session, stripeCustomerId string) (Customer, error) {
	return customerWhere(session, psql.Raw("stripe_customer_id").EQ(psql.Arg(stripeCustomerId)))
}

func (Postgres) CreateCustomer(session psql.Session, userId uuid.UUID, stripeCustomerId string) (Customer, error) {
	// on conflict do nothing, so a double click finds the first one instead of aborting the caller's transaction
	created, err := psql.Scan[Customer](session, psql.Insert(customersTable, "user_id", "stripe_customer_id").
		Values(psql.Tuple(psql.Arg(userId), psql.Arg(stripeCustomerId))).
		OnConflict("user_id").DoNothing().
		Returning(raws(customerColumns)...))
	if err != nil {
		return Customer{}, err
	}
	if len(created) == 1 {
		return created[0], nil
	}
	return Postgres{}.CustomerForUser(session, userId)
}

func (Postgres) InsertEvent(session psql.Session, event EventInsert) (InsertedEvent, error) {
	if !json.Valid(event.Payload) {
		return InsertedEvent{}, fmt.Errorf("billing: event %s has a payload that isn't JSON", event.StripeEventId)
	}
	type stored struct {
		Id     uuid.UUID   `db:"id"`
		Status EventStatus `db:"status"`
	}
	inserted, err := psql.Scan[stored](session, psql.Insert(eventsTable, "stripe_event_id", "type", "payload").
		Values(psql.Tuple(psql.Arg(event.StripeEventId), psql.Arg(event.Type), psql.Cast(psql.Arg(string(event.Payload)), "jsonb"))).
		OnConflict("stripe_event_id").DoNothing().
		Returning(psql.Raw("id"), psql.Raw("status")))
	if err != nil {
		return InsertedEvent{}, err
	}
	if len(inserted) == 1 {
		return InsertedEvent{Id: inserted[0].Id, New: true, Status: inserted[0].Status}, nil
	}
	// for update: waits for a transaction still processing the event (one reprocessing it after a FAILED holds this
	// lock), so the status read is how that processing ended
	found, err := psql.One[stored](session, psql.Select(psql.Raw("id"), psql.Raw("status")).From(psql.Raw(eventsTable)).
		Where(psql.Raw("stripe_event_id").EQ(psql.Arg(event.StripeEventId))).ForUpdate())
	if err != nil {
		return InsertedEvent{}, err
	}
	return InsertedEvent{Id: found.Id, Status: found.Status}, nil
}

func (Postgres) MarkEvent(session psql.Session, stripeEventId string, status EventStatus, errorMessage string) error {
	processedAt, lastError := psql.Expr(psql.Raw("null")), psql.Expr(psql.Raw("null"))
	switch status {
	case EventReceived:
	case EventProcessed:
		processedAt = now
	case EventFailed:
		if errorMessage == "" {
			return fmt.Errorf("billing: marking event %s FAILED needs an error", stripeEventId)
		}
		processedAt, lastError = now, psql.Arg(errorMessage)
	default:
		return fmt.Errorf("billing: unknown event status %q", status)
	}
	updated, err := psql.Exec(session, psql.Update(eventsTable,
		psql.Set("status", psql.Arg(string(status))), psql.Set("processed_at", processedAt), psql.Set("last_error", lastError)).
		Where(psql.Raw("stripe_event_id").EQ(psql.Arg(stripeEventId))))
	if err != nil {
		return err
	}
	if updated == 0 {
		return ErrEventNotFound
	}
	return nil
}

func (Postgres) LockEvent(session psql.Session, id uuid.UUID) (Event, error) {
	events, err := psql.Scan[Event](session, psql.Select(raws(eventColumns)...).From(psql.Raw(eventsTable)).
		Where(psql.Raw("id").EQ(psql.Arg(id))).ForUpdate())
	if err != nil {
		return Event{}, err
	}
	if len(events) == 0 {
		return Event{}, ErrEventNotFound
	}
	return events[0], nil
}

func (Postgres) UpsertSubscription(session psql.Session, subscription SubscriptionUpsert) (Subscription, error) {
	stored := func(column string) psql.SetClause { return psql.Set(column, psql.QI("excluded", column)) }
	upserted, err := psql.Scan[Subscription](session, psql.Insert(subscriptionsTable, "customer_id", "stripe_subscription_id",
		"status", "stripe_price_id", "current_period_end", "cancel_at_period_end", "stripe_updated_at").
		Values(psql.Tuple(psql.Arg(subscription.CustomerId), psql.Arg(subscription.StripeSubscriptionId), psql.Arg(subscription.Status),
			psql.Arg(subscription.StripePriceId), psql.Arg(subscription.CurrentPeriodEnd), psql.Arg(subscription.CancelAtPeriodEnd),
			psql.Arg(subscription.StripeUpdatedAt))).
		OnConflict("stripe_subscription_id").
		Update(stored("customer_id"), stored("status"), stored("stripe_price_id"), stored("current_period_end"),
			stored("cancel_at_period_end"), stored("stripe_updated_at"), psql.Set("updated_at", now)).
		// Stripe sends events out of order: one older than the stored row's is stale, so it leaves the row. Event times
		// are whole seconds, so one from the same second as the stored row's applies unless it would move the row
		// backwards: out of a terminal status, or back to incomplete from another status (Checkout's
		// subscription.created=incomplete and .updated=active share a second and can arrive in either order).
		Where(psql.Or(
			psql.QI(subscriptionsTable, "stripe_updated_at").LT(psql.QI("excluded", "stripe_updated_at")),
			psql.And(
				psql.QI(subscriptionsTable, "stripe_updated_at").EQ(psql.QI("excluded", "stripe_updated_at")),
				psql.QI(subscriptionsTable, "status").NotIn(terminalStatuses...),
				psql.Or(
					psql.QI("excluded", "status").NEQ(psql.Arg(incomplete)),
					psql.QI(subscriptionsTable, "status").EQ(psql.Arg(incomplete)),
				),
			),
		)).
		Returning(raws(subscriptionColumns)...))
	if err != nil {
		return Subscription{}, err
	}
	if len(upserted) == 1 {
		return upserted[0], nil
	}
	return psql.One[Subscription](session, psql.Select(raws(subscriptionColumns)...).From(psql.Raw(subscriptionsTable)).
		Where(psql.Raw("stripe_subscription_id").EQ(psql.Arg(subscription.StripeSubscriptionId))))
}

func (Postgres) SubscriptionsForUser(session psql.Session, userId uuid.UUID) ([]Subscription, error) {
	cols := make([]psql.Expr, len(subscriptionColumns))
	for i, name := range subscriptionColumns {
		cols[i] = psql.QI(subscriptionsTable, name)
	}
	// billing_customers' unique user_id and billing_subscriptions' customer_id index make this two index lookups
	return psql.Scan[Subscription](session, psql.Select(cols...).From(psql.Raw(subscriptionsTable)).
		Join(psql.Raw(customersTable)).On(psql.QI(customersTable, "id").EQ(psql.QI(subscriptionsTable, "customer_id"))).
		Where(psql.QI(customersTable, "user_id").EQ(psql.Arg(userId))).
		OrderBy(psql.Order{Expr: psql.QI(subscriptionsTable, "current_period_end"), Desc: true},
			psql.Order{Expr: psql.QI(subscriptionsTable, "id")}))
}
