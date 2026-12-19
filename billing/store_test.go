package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/factorialhq/factor/auth"
	"github.com/factorialhq/factor/pgtestdb"

	"github.com/aarondl/opt/null"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// the database these tests share, named by pgtestdb.RunPrefix under this base and kind so a run can sweep what a
// killed one left behind. It holds auth's tables, which billing_customers references, and schema/'s; each test rolls its
// transaction back.
const (
	runBase = "billing_test"
	runKind = "pkgrun"
)

var testPool *pgxpool.Pool

const jobsTable = `create table jobs(
    id uuid primary key default uuidv7(),
    kind text not null,
    subject_id uuid,
    status text not null default 'PENDING',
    attempts int not null default 0,
    next_attempt_at timestamptz not null default now(),
    last_error text,
    dedupe_key text,
    created_at timestamptz not null default now(),
    finished_at timestamptz,
    check (status in ('PENDING', 'DONE', 'FAILED')),
    check (attempts >= 0),
    check ((status = 'PENDING') = (finished_at is null)),
    unique (kind, dedupe_key)
);
create index jobs_due_idx on jobs(kind, next_attempt_at, id) where status = 'PENDING';`

func TestMain(m *testing.M) {
	os.Exit(runTests(m))
}

func runTests(m *testing.M) int {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return m.Run() // the store tests skip
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	defer conn.Close(ctx)
	if err := pgtestdb.DropRuns(ctx, conn, runBase, runKind, false, nil); err != nil {
		fmt.Println(err)
		return 1
	}
	name := pgtestdb.RunName(pgtestdb.RunPrefix(runBase, runKind), "1")
	if _, err := conn.Exec(ctx, "create database "+pgx.Identifier{name}.Sanitize()); err != nil {
		fmt.Println(err)
		return 1
	}
	defer pgtestdb.Drop(ctx, conn, name, nil)
	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	config.ConnConfig.Database = name
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	defer pool.Close()
	for _, file := range auth.RenderFiles() {
		if _, err := pool.Exec(ctx, file.Content); err != nil {
			fmt.Println(file.Name, err)
			return 1
		}
	}
	for _, file := range RenderFiles() {
		if _, err := pool.Exec(ctx, file.Content); err != nil {
			fmt.Println(file.Name, err)
			return 1
		}
	}
	// jobqueue's table, as its package doc gives it, for the test that runs EventJobKind jobs through a queue
	if _, err := pool.Exec(ctx, jobsTable); err != nil {
		fmt.Println("jobs", err)
		return 1
	}
	testPool = pool
	return m.Run()
}

// session is a transaction on the test database, rolled back after the test
func session(t *testing.T) txSession {
	t.Helper()
	if testPool == nil {
		t.Skip("DATABASE_URL isn't set")
	}
	ctx := context.Background()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	return txSession{ctx: ctx, tx: tx}
}

// must(f())(t) is f's value, failing the test on its error
func must[T any](v T, err error) func(t *testing.T) T {
	return func(t *testing.T) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func noErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// user adds a user to be a customer
func user(t *testing.T, s txSession, email string) uuid.UUID {
	t.Helper()
	return must(auth.Postgres{}.UsersCreate(s, []auth.UserCreate{{Email: email, Name: email}}))(t)[0].Id
}

// a user has one customer, found by the user or by Stripe's id
func TestCustomers(t *testing.T) {
	t.Parallel()
	s, store := session(t), Postgres{}
	ada, bob := user(t, s, "ada@example.com"), user(t, s, "bob@example.com")

	if _, err := store.CustomerForUser(s, ada); !errors.Is(err, ErrCustomerNotFound) {
		t.Fatalf("want ErrCustomerNotFound before checkout, got %v", err)
	}
	created := must(store.CreateCustomer(s, ada, "cus_ada"))(t)
	if created.UserId != ada || created.StripeCustomerId != "cus_ada" || created.Id == uuid.Nil || created.CreatedAt.IsZero() {
		t.Fatalf("got %+v", created)
	}
	if got := must(store.CustomerForUser(s, ada))(t); got != created {
		t.Fatalf("by user: got %+v, want %+v", got, created)
	}
	if got := must(store.GetByStripeId(s, "cus_ada"))(t); got != created {
		t.Fatalf("by Stripe id: got %+v, want %+v", got, created)
	}
	if _, err := store.GetByStripeId(s, "cus_nobody"); !errors.Is(err, ErrCustomerNotFound) {
		t.Fatalf("want ErrCustomerNotFound for an unknown Stripe id, got %v", err)
	}
	if _, err := store.CustomerForUser(s, bob); !errors.Is(err, ErrCustomerNotFound) {
		t.Fatalf("want ErrCustomerNotFound for another user, got %v", err)
	}

	// a double click: the second finds the first, and the caller's transaction carries on
	if got := must(store.CreateCustomer(s, ada, "cus_other"))(t); got != created {
		t.Fatalf("second customer for a user: got %+v, want the first %+v", got, created)
	}
	if _, err := store.GetByStripeId(s, "cus_other"); !errors.Is(err, ErrCustomerNotFound) {
		t.Fatalf("want the second Stripe id not stored, got %v", err)
	}

	refused := func(what string, userId uuid.UUID, stripeId string) {
		t.Helper()
		if _, err := store.CreateCustomer(s, userId, stripeId); err == nil {
			t.Fatalf("%s: want it refused", what)
		}
	}
	savepoint(t, s, func() { refused("Stripe id taken", bob, "cus_ada") })
	savepoint(t, s, func() { refused("empty Stripe id", bob, "") })
	savepoint(t, s, func() { refused("unknown user", uuid.New(), "cus_ghost") })
}

// savepoint runs f in a savepoint rolled back after, so a statement f expects to fail doesn't abort the test's
// transaction
func savepoint(t *testing.T, s txSession, f func()) {
	t.Helper()
	if _, err := s.tx.Exec(s.ctx, "savepoint expect_failure"); err != nil {
		t.Fatal(err)
	}
	f()
	if _, err := s.tx.Exec(s.ctx, "rollback to savepoint expect_failure"); err != nil {
		t.Fatal(err)
	}
}

// event is a billing_events row as the tests read it back
type event struct {
	Status      EventStatus         `db:"status"`
	Type        string              `db:"type"`
	Payload     json.RawMessage     `db:"payload"`
	ProcessedAt null.Val[time.Time] `db:"processed_at"`
	LastError   null.Val[string]    `db:"last_error"`
}

func readEvent(t *testing.T, s txSession, stripeEventId string) event {
	t.Helper()
	rows, err := s.tx.Query(s.ctx, "select status, type, payload, processed_at, last_error from billing_events where stripe_event_id = $1", stripeEventId)
	if err != nil {
		t.Fatal(err)
	}
	return must(pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[event]))(t)
}

// an event is stored once however often Stripe sends it, then marked processed or failed, or back to received. A
// redelivery needs processing until the event is PROCESSED.
func TestEvents(t *testing.T) {
	t.Parallel()
	s, store := session(t), Postgres{}
	payload := json.RawMessage(`{"id": "evt_1", "type": "checkout.session.completed"}`)

	first := must(store.InsertEvent(s, EventInsert{StripeEventId: "evt_1", Type: "checkout.session.completed", Payload: payload}))(t)
	if first.Id == uuid.Nil || first != (InsertedEvent{Id: first.Id, New: true, Status: EventReceived}) || !first.NeedsProcessing() {
		t.Fatalf("want the first delivery new and needing processing, got %+v", first)
	}
	var storedId uuid.UUID
	noErr(t, s.tx.QueryRow(s.ctx, "select id from billing_events where stripe_event_id = 'evt_1'").Scan(&storedId))
	if first.Id != storedId {
		t.Fatalf("want the stored row's id %s, got %s", storedId, first.Id)
	}
	// stored but never marked, e.g. the process died: Stripe's retry processes it
	if got := must(store.InsertEvent(s, EventInsert{StripeEventId: "evt_1", Type: "other", Payload: json.RawMessage(`{}`)}))(t); got != (InsertedEvent{Id: first.Id, Status: EventReceived}) || !got.NeedsProcessing() {
		t.Fatalf("want an unmarked redelivery not new but needing processing, got %+v", got)
	}
	got := readEvent(t, s, "evt_1")
	if got.Status != EventReceived || got.Type != "checkout.session.completed" || !got.ProcessedAt.IsNull() || !got.LastError.IsNull() {
		t.Fatalf("got %+v", got)
	}
	var stored, sent map[string]any
	if json.Unmarshal(got.Payload, &stored) != nil || json.Unmarshal(payload, &sent) != nil || fmt.Sprint(stored) != fmt.Sprint(sent) {
		t.Fatalf("payload: got %s, want %s", got.Payload, payload)
	}

	noErr(t, store.MarkEvent(s, "evt_1", EventProcessed, ""))
	if got := must(store.InsertEvent(s, EventInsert{StripeEventId: "evt_1", Type: "other", Payload: json.RawMessage(`{}`)}))(t); got != (InsertedEvent{Id: first.Id, Status: EventProcessed}) || got.NeedsProcessing() {
		t.Fatalf("want a processed redelivery not new and not needing processing, got %+v", got)
	}
	if got := readEvent(t, s, "evt_1"); got.Status != EventProcessed || got.Type != "checkout.session.completed" || got.ProcessedAt.IsNull() {
		t.Fatalf("want a second delivery to leave the stored event, got %+v", got)
	}

	second := must(store.InsertEvent(s, EventInsert{StripeEventId: "evt_2", Type: "customer.subscription.updated", Payload: payload}))(t)
	if second.Id == first.Id {
		t.Fatal("want another event to get its own id")
	}
	noErr(t, store.MarkEvent(s, "evt_2", EventFailed, "no customer cus_x"))
	if got := readEvent(t, s, "evt_2"); got.Status != EventFailed || got.ProcessedAt.IsNull() || got.LastError.GetOrZero() != "no customer cus_x" {
		t.Fatalf("failed: got %+v", got)
	}
	if got := must(store.InsertEvent(s, EventInsert{StripeEventId: "evt_2", Type: "other", Payload: payload}))(t); got != (InsertedEvent{Id: second.Id, Status: EventFailed}) || !got.NeedsProcessing() {
		t.Fatalf("want a failed redelivery needing processing again, got %+v", got)
	}
	noErr(t, store.MarkEvent(s, "evt_2", EventReceived, ""))
	if got := readEvent(t, s, "evt_2"); got.Status != EventReceived || !got.ProcessedAt.IsNull() || !got.LastError.IsNull() {
		t.Fatalf("back to received: got %+v", got)
	}
	noErr(t, store.MarkEvent(s, "evt_2", EventProcessed, ""))
	if got := readEvent(t, s, "evt_2"); got.Status != EventProcessed || !got.LastError.IsNull() {
		t.Fatalf("processed after failing: got %+v", got)
	}

	locked := must(store.LockEvent(s, second.Id))(t)
	if locked.Id != second.Id || locked.StripeEventId != "evt_2" || locked.Type != "customer.subscription.updated" ||
		locked.Status != EventProcessed || string(locked.Payload) == "" {
		t.Fatalf("by id: got %+v", locked)
	}
	if _, err := store.LockEvent(s, uuid.New()); !errors.Is(err, ErrEventNotFound) {
		t.Fatalf("want ErrEventNotFound for an id never stored, got %v", err)
	}

	if err := store.MarkEvent(s, "evt_none", EventProcessed, ""); !errors.Is(err, ErrEventNotFound) {
		t.Fatalf("want ErrEventNotFound, got %v", err)
	}
	if err := store.MarkEvent(s, "evt_2", EventFailed, ""); err == nil {
		t.Fatal("want FAILED without an error refused")
	}
	if err := store.MarkEvent(s, "evt_2", "DONE", ""); err == nil {
		t.Fatal("want an unknown status refused")
	}
	if _, err := store.InsertEvent(s, EventInsert{StripeEventId: "evt_3", Type: "x", Payload: json.RawMessage(`not json`)}); err == nil {
		t.Fatal("want a payload that isn't JSON refused")
	}
}

// a redelivery waits for the transaction still processing the event, then sees how that ended. Commits, so its event
// id is its own.
func TestEventRedeliveryWaitsForProcessing(t *testing.T) {
	t.Parallel()
	if testPool == nil {
		t.Skip("DATABASE_URL isn't set")
	}
	ctx, store := context.Background(), Postgres{}
	begin := func() txSession {
		tx := must(testPool.Begin(ctx))(t)
		t.Cleanup(func() { _ = tx.Rollback(ctx) })
		return txSession{ctx: ctx, tx: tx}
	}
	insert := EventInsert{StripeEventId: "evt_lock", Type: "customer.subscription.updated", Payload: json.RawMessage(`{}`)}

	failed := begin()
	stored := must(store.InsertEvent(failed, insert))(t)
	noErr(t, store.MarkEvent(failed, insert.StripeEventId, EventFailed, "boom"))
	noErr(t, failed.tx.Commit(ctx))

	// Stripe's retry reprocesses it, and another retry arrives meanwhile
	first, second := begin(), begin()
	if got := must(store.InsertEvent(first, insert))(t); !got.NeedsProcessing() {
		t.Fatalf("want the failed event reprocessed, got %+v", got)
	}
	done := make(chan InsertedEvent, 1)
	go func() {
		got, err := store.InsertEvent(second, insert)
		if err != nil {
			t.Error(err)
		}
		done <- got
	}()
	select {
	case got := <-done:
		// roll back first here, not only in cleanup, so nothing still holds the event's lock when the test fails
		_ = first.tx.Rollback(ctx)
		t.Fatalf("want the second delivery to wait for the first's processing, got %+v", got)
	case <-time.After(200 * time.Millisecond):
	}
	noErr(t, store.MarkEvent(first, insert.StripeEventId, EventProcessed, ""))
	noErr(t, first.tx.Commit(ctx))
	if got := <-done; got != (InsertedEvent{Id: stored.Id, Status: EventProcessed}) || got.NeedsProcessing() {
		t.Fatalf("want the second delivery to see the first's processing, got %+v", got)
	}
}

// a subscription is stored once per Stripe id, each event overwriting it unless it's older than the stored one
func TestUpsertSubscription(t *testing.T) {
	t.Parallel()
	s, store := session(t), Postgres{}
	customer := must(store.CreateCustomer(s, user(t, s, "sub@example.com"), "cus_sub"))(t)
	periodEnd := time.Date(2027, 1, 15, 0, 0, 0, 0, time.UTC)
	eventAt := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

	created := must(store.UpsertSubscription(s, SubscriptionUpsert{CustomerId: customer.Id, StripeSubscriptionId: "sub_1",
		Status: "active", StripePriceId: "price_monthly", CurrentPeriodEnd: periodEnd, StripeUpdatedAt: eventAt}))(t)
	if created.Id == uuid.Nil || created.CustomerId != customer.Id || created.Status != "active" || created.StripePriceId != "price_monthly" ||
		!created.CurrentPeriodEnd.Equal(periodEnd) || created.CancelAtPeriodEnd || !created.StripeUpdatedAt.Equal(eventAt) {
		t.Fatalf("got %+v", created)
	}

	updated := must(store.UpsertSubscription(s, SubscriptionUpsert{CustomerId: customer.Id, StripeSubscriptionId: "sub_1",
		Status: "past_due", StripePriceId: "price_yearly", CurrentPeriodEnd: periodEnd.AddDate(1, 0, 0), CancelAtPeriodEnd: true,
		StripeUpdatedAt: eventAt.Add(time.Minute)}))(t)
	if updated.Id != created.Id || updated.Status != "past_due" || updated.StripePriceId != "price_yearly" ||
		!updated.CurrentPeriodEnd.Equal(periodEnd.AddDate(1, 0, 0)) || !updated.CancelAtPeriodEnd {
		t.Fatalf("want the same subscription overwritten, got %+v", updated)
	}

	canceled := must(store.UpsertSubscription(s, SubscriptionUpsert{CustomerId: customer.Id, StripeSubscriptionId: "sub_1",
		Status: "canceled", StripePriceId: "price_yearly", CurrentPeriodEnd: periodEnd, StripeUpdatedAt: eventAt.Add(time.Hour)}))(t)
	if canceled.Status != "canceled" {
		t.Fatalf("want it canceled, got %+v", canceled)
	}
	// an update made before the delete, arriving after it, doesn't revive it
	late := must(store.UpsertSubscription(s, SubscriptionUpsert{CustomerId: customer.Id, StripeSubscriptionId: "sub_1",
		Status: "active", StripePriceId: "price_monthly", CurrentPeriodEnd: periodEnd, StripeUpdatedAt: eventAt.Add(30 * time.Minute)}))(t)
	if late != canceled {
		t.Fatalf("want a stale event to leave the stored subscription %+v, got %+v", canceled, late)
	}
	// event times are whole seconds: one from the same second doesn't move a canceled subscription out of canceled
	sameSecond := must(store.UpsertSubscription(s, SubscriptionUpsert{CustomerId: customer.Id, StripeSubscriptionId: "sub_1",
		Status: "active", StripePriceId: "price_monthly", CurrentPeriodEnd: periodEnd, StripeUpdatedAt: eventAt.Add(time.Hour)}))(t)
	if sameSecond != canceled {
		t.Fatalf("want a same-second event to leave the canceled subscription %+v, got %+v", canceled, sameSecond)
	}
	var count int
	if err := s.tx.QueryRow(s.ctx, "select count(*) from billing_subscriptions where customer_id = $1", customer.Id).Scan(&count); err != nil || count != 1 {
		t.Fatalf("want one subscription, got %d %v", count, err)
	}

	// but one from the same second as a subscription that isn't terminal applies
	must(store.UpsertSubscription(s, SubscriptionUpsert{CustomerId: customer.Id, StripeSubscriptionId: "sub_3",
		Status: "incomplete", StripePriceId: "price_monthly", CurrentPeriodEnd: periodEnd, StripeUpdatedAt: eventAt}))(t)
	same := must(store.UpsertSubscription(s, SubscriptionUpsert{CustomerId: customer.Id, StripeSubscriptionId: "sub_3",
		Status: "active", StripePriceId: "price_monthly", CurrentPeriodEnd: periodEnd, StripeUpdatedAt: eventAt}))(t)
	if same.Status != "active" {
		t.Fatalf("want a same-second event applied to a subscription that isn't terminal, got %+v", same)
	}
	// Checkout's created (incomplete) arriving after its same-second updated (active) doesn't undo the payment
	active := must(store.UpsertSubscription(s, SubscriptionUpsert{CustomerId: customer.Id, StripeSubscriptionId: "sub_4",
		Status: "active", StripePriceId: "price_monthly", CurrentPeriodEnd: periodEnd, StripeUpdatedAt: eventAt}))(t)
	lateCreated := must(store.UpsertSubscription(s, SubscriptionUpsert{CustomerId: customer.Id, StripeSubscriptionId: "sub_4",
		Status: "incomplete", StripePriceId: "price_monthly", CurrentPeriodEnd: periodEnd, StripeUpdatedAt: eventAt}))(t)
	if lateCreated != active {
		t.Fatalf("want a same-second incomplete to leave the active subscription %+v, got %+v", active, lateCreated)
	}

	if _, err := store.UpsertSubscription(s, SubscriptionUpsert{CustomerId: uuid.New(), StripeSubscriptionId: "sub_2",
		Status: "active", StripePriceId: "price_monthly", CurrentPeriodEnd: periodEnd, StripeUpdatedAt: eventAt}); err == nil {
		t.Fatal("want a subscription of an unknown customer refused")
	}
}

// a user's subscriptions are their customer's, in any status, the latest period end first; none without a customer
func TestSubscriptionsForUser(t *testing.T) {
	t.Parallel()
	s, store := session(t), Postgres{}
	ada, bob, carol := user(t, s, "subs-ada@example.com"), user(t, s, "subs-bob@example.com"), user(t, s, "subs-carol@example.com")
	adaCustomer := must(store.CreateCustomer(s, ada, "cus_subs_ada"))(t)
	bobCustomer := must(store.CreateCustomer(s, bob, "cus_subs_bob"))(t)
	periodEnd := time.Date(2027, 1, 15, 0, 0, 0, 0, time.UTC)
	eventAt := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	upsert := func(customerId uuid.UUID, stripeId, status string, end time.Time) Subscription {
		t.Helper()
		return must(store.UpsertSubscription(s, SubscriptionUpsert{CustomerId: customerId, StripeSubscriptionId: stripeId,
			Status: status, StripePriceId: "price_monthly", CurrentPeriodEnd: end, StripeUpdatedAt: eventAt}))(t)
	}
	old := upsert(adaCustomer.Id, "sub_subs_old", "canceled", periodEnd.AddDate(0, -1, 0))
	current := upsert(adaCustomer.Id, "sub_subs_current", "active", periodEnd)
	upsert(bobCustomer.Id, "sub_subs_bob", "active", periodEnd)

	got := must(store.SubscriptionsForUser(s, ada))(t)
	if len(got) != 2 || got[0] != current || got[1] != old {
		t.Fatalf("got %+v, want %+v then %+v", got, current, old)
	}
	if got := must(store.SubscriptionsForUser(s, carol))(t); len(got) != 0 {
		t.Fatalf("want none for a user without a customer, got %+v", got)
	}
	if got := must(store.SubscriptionsForUser(s, uuid.New()))(t); len(got) != 0 {
		t.Fatalf("want none for an unknown user, got %+v", got)
	}
}
