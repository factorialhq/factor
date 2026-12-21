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
	// ErrSubscriptionNotFound is a subscription the payer doesn't have, or that has ended
	ErrSubscriptionNotFound = errors.New("billing: subscription not found")
)

// Customer is a billing_customers row: payer PayerId's Stripe customer. A payer is whoever the app bills, a user
// or an org, by an id of the app's choosing.
type Customer struct {
	Id               uuid.UUID `db:"id"`
	PayerId          uuid.UUID `db:"payer_id"`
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
	// ReadAt is when LockEvent read it, by the database's clock: a read of Stripe made after it sees what the event did
	ReadAt time.Time `db:"read_at"`
}

// Subscription is a billing_subscriptions row, as last read from Stripe
type Subscription struct {
	Id                   uuid.UUID `db:"id"`
	CustomerId           uuid.UUID `db:"customer_id"`
	StripeSubscriptionId string    `db:"stripe_subscription_id"`
	// Stripe's own status: active, trialing, past_due, canceled, ...
	Status        string `db:"status"`
	StripePriceId string `db:"stripe_price_id"`
	// how many of the price it pays for; 0 for a metered one, which has no quantity
	Seats             int64     `db:"seats"`
	CurrentPeriodEnd  time.Time `db:"current_period_end"`
	CancelAtPeriodEnd bool      `db:"cancel_at_period_end"`
	// when the read of Stripe the row was copied from started
	ReadAt    time.Time `db:"read_at"`
	UpdatedAt time.Time `db:"updated_at"`
}

// SubscriptionUpsert is a subscription as read from Stripe
type SubscriptionUpsert struct {
	CustomerId           uuid.UUID
	StripeSubscriptionId string
	Status               string
	StripePriceId        string
	Seats                int64
	CurrentPeriodEnd     time.Time
	CancelAtPeriodEnd    bool
	// ReadAt is when the read of Stripe started, by the database's clock (Event.ReadAt). Older than the stored one's
	// leaves the stored one.
	ReadAt time.Time
}

/*
Store is what billing needs from customers, webhook events and subscriptions. Every operation runs in the caller's
session (its transaction) and never commits.
*/
type Store interface {
	// CustomerForPayer is payer payerId's customer, or ErrCustomerNotFound
	CustomerForPayer(session psql.Session, payerId uuid.UUID) (Customer, error)
	// CreateCustomer stores the Stripe customer made for payer payerId. A payer has one: when they already do (a double
	// click), it's returned unchanged and stripeCustomerId isn't stored.
	CreateCustomer(session psql.Session, payerId uuid.UUID, stripeCustomerId string) (Customer, error)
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
	//   - make no Stripe API calls inside it: a slow call would hold the lock (and a connection) while redeliveries queue
	//     behind it. Read from Stripe before the transaction, as ProcessEvent does.
	InsertEvent(session psql.Session, event EventInsert) (InsertedEvent, error)
	// MarkEvent sets the status of event stripeEventId: PROCESSED or FAILED stamp processed_at, and FAILED keeps
	// errorMessage (required) as last_error; RECEIVED puts it back to unprocessed. ErrEventNotFound when it was never
	// stored. Marking FAILED after processing failed needs the savepoint InsertEvent describes: in a transaction the
	// failure aborted, or one the caller then rolls back, the mark is lost.
	MarkEvent(session psql.Session, stripeEventId string, status EventStatus, errorMessage string) error
	// LockEvent is the stored event with billing_events id id, or ErrEventNotFound. It locks the event's row until the
	// session's transaction ends, as InsertEvent does: a redelivery waits for the processing holding it.
	LockEvent(session psql.Session, id uuid.UUID) (Event, error)

	// UpsertSubscription stores a subscription, or overwrites the one with its Stripe id unless that one's read of Stripe
	// started later (ReadAt), and returns the stored one. So the last read to start wins, whichever finishes last.
	UpsertSubscription(session psql.Session, subscription SubscriptionUpsert) (Subscription, error)
	// SubscriptionsForPayer is every subscription of payer payerId's customer, in any status, the latest period end
	// first. None when the payer has no customer.
	SubscriptionsForPayer(session psql.Session, payerId uuid.UUID) ([]Subscription, error)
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
	customerColumns     = []string{"id", "payer_id", "stripe_customer_id", "created_at"}
	eventColumns        = []string{"id", "stripe_event_id", "type", "payload", "status", "clock_timestamp() as read_at"}
	subscriptionColumns = []string{"id", "customer_id", "stripe_subscription_id", "status", "stripe_price_id", "seats",
		"current_period_end", "cancel_at_period_end", "read_at", "updated_at"}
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
var terminalStatuses = []string{"canceled", "incomplete_expired"}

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

func (Postgres) CustomerForPayer(session psql.Session, payerId uuid.UUID) (Customer, error) {
	return customerWhere(session, psql.Raw("payer_id").EQ(psql.Arg(payerId)))
}

func (Postgres) GetByStripeId(session psql.Session, stripeCustomerId string) (Customer, error) {
	return customerWhere(session, psql.Raw("stripe_customer_id").EQ(psql.Arg(stripeCustomerId)))
}

func (Postgres) CreateCustomer(session psql.Session, payerId uuid.UUID, stripeCustomerId string) (Customer, error) {
	// on conflict do nothing, so a double click finds the first one instead of aborting the caller's transaction
	created, err := psql.Scan[Customer](session, psql.Insert(customersTable, "payer_id", "stripe_customer_id").
		Values(psql.Tuple(psql.Arg(payerId), psql.Arg(stripeCustomerId))).
		OnConflict("payer_id").DoNothing().
		Returning(raws(customerColumns)...))
	if err != nil {
		return Customer{}, err
	}
	if len(created) == 1 {
		return created[0], nil
	}
	return Postgres{}.CustomerForPayer(session, payerId)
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
		"status", "stripe_price_id", "seats", "current_period_end", "cancel_at_period_end", "read_at").
		Values(psql.Tuple(psql.Arg(subscription.CustomerId), psql.Arg(subscription.StripeSubscriptionId), psql.Arg(subscription.Status),
			psql.Arg(subscription.StripePriceId), psql.Arg(subscription.Seats), psql.Arg(subscription.CurrentPeriodEnd),
			psql.Arg(subscription.CancelAtPeriodEnd), psql.Arg(subscription.ReadAt))).
		OnConflict("stripe_subscription_id").
		Update(stored("customer_id"), stored("status"), stored("stripe_price_id"), stored("seats"), stored("current_period_end"),
			stored("cancel_at_period_end"), stored("read_at"), psql.Set("updated_at", now)).
		// two events' reads of Stripe can finish out of order: one that started before the stored one may have seen less
		Where(psql.QI(subscriptionsTable, "read_at").LTE(psql.QI("excluded", "read_at"))).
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

func (Postgres) SubscriptionsForPayer(session psql.Session, payerId uuid.UUID) ([]Subscription, error) {
	cols := make([]psql.Expr, len(subscriptionColumns))
	for i, name := range subscriptionColumns {
		cols[i] = psql.QI(subscriptionsTable, name)
	}
	// billing_customers' unique payer_id and billing_subscriptions' customer_id index make this two index lookups
	return psql.Scan[Subscription](session, psql.Select(cols...).From(psql.Raw(subscriptionsTable)).
		Join(psql.Raw(customersTable)).On(psql.QI(customersTable, "id").EQ(psql.QI(subscriptionsTable, "customer_id"))).
		Where(psql.QI(customersTable, "payer_id").EQ(psql.Arg(payerId))).
		OrderBy(psql.Order{Expr: psql.QI(subscriptionsTable, "current_period_end"), Desc: true},
			psql.Order{Expr: psql.QI(subscriptionsTable, "id")}))
}
