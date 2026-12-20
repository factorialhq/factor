package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/factorialhq/factor/jobqueue"
	"github.com/factorialhq/factor/pgtx"
	"github.com/factorialhq/factor/psql"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stripe/stripe-go/v87"
)

// Fixtures: events as Stripe sends them on stripe.APIVersion, trimmed to the fields that matter plus a few around them.

// stripeId is a fresh Stripe-style id with prefix, so tests that commit don't share rows
func stripeId(prefix string) string {
	return prefix + "_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:24]
}

func eventFixture(eventType stripe.EventType, created time.Time, object string) (string, json.RawMessage) {
	id := stripeId("evt")
	return id, json.RawMessage(fmt.Sprintf(`{
  "id": %q, "object": "event", "api_version": %q, "created": %d, "livemode": false, "pending_webhooks": 1,
  "request": {"id": null, "idempotency_key": null}, "type": %q,
  "data": {"object": %s}
}`, id, stripe.APIVersion, created.Unix(), eventType, object))
}

func checkoutFixture(mode stripe.CheckoutSessionMode, customer, clientReferenceId string) string {
	subscription := "null"
	if mode == stripe.CheckoutSessionModeSubscription {
		subscription = fmt.Sprintf("%q", stripeId("sub"))
	}
	return fmt.Sprintf(`{
  "id": %q, "object": "checkout.session", "mode": %q, "status": "complete", "payment_status": "paid",
  "customer": %s, "client_reference_id": %s, "subscription": %s, "amount_total": 1200, "currency": "usd"
}`, stripeId("cs"), mode, jsonOrNull(customer), jsonOrNull(clientReferenceId), subscription)
}

func jsonOrNull(s string) string {
	if s == "" {
		return "null"
	}
	return fmt.Sprintf("%q", s)
}

type subscriptionFields struct {
	id, customer, status, price string
	periodEnd                   time.Time
	cancelAtPeriodEnd           bool
	cancelAt                    time.Time
	seats                       int64 // 0 is sent as no quantity, as Stripe does for a metered price
}

func subscriptionFixture(f subscriptionFields) string {
	cancelAt := "null"
	if !f.cancelAt.IsZero() {
		cancelAt = fmt.Sprint(f.cancelAt.Unix())
	}
	quantity := "null"
	if f.seats != 0 {
		quantity = fmt.Sprint(f.seats)
	}
	return fmt.Sprintf(`{
  "id": %q, "object": "subscription", "customer": %q, "status": %q, "cancel_at_period_end": %t, "cancel_at": %s,
  "collection_method": "charge_automatically", "created": 1765000000,
  "items": {"object": "list", "has_more": false, "data": [{
    "id": %q, "object": "subscription_item", "subscription": %q, "quantity": %s,
    "current_period_start": %d, "current_period_end": %d,
    "price": {"id": %q, "object": "price", "type": "recurring", "currency": "usd", "unit_amount": 1200,
      "recurring": {"interval": "month", "interval_count": 1, "usage_type": "licensed"}}
  }]}
}`, f.id, f.customer, f.status, f.cancelAtPeriodEnd, cancelAt, stripeId("si"), f.id, quantity,
		f.periodEnd.AddDate(0, -1, 0).Unix(), f.periodEnd.Unix(), f.price)
}

// invoiceFixture is subscription's invoice, its line for the period ending periodEnd, and a proration line ending later
func invoiceFixture(subscription, customer string, periodEnd time.Time) string {
	parent := "null"
	if subscription != "" {
		parent = fmt.Sprintf(`{"type": "subscription_details", "subscription_details": {"subscription": %q, "metadata": {}}}`, subscription)
	}
	line := func(start, end time.Time, proration bool) string {
		return fmt.Sprintf(`{"id": %q, "object": "line_item", "amount": 1200, "currency": "usd",
      "period": {"start": %d, "end": %d},
      "parent": {"type": "subscription_item_details", "subscription_item_details":
        {"subscription": %q, "subscription_item": "si_1", "proration": %t, "invoice_item": null}}}`,
			stripeId("il"), start.Unix(), end.Unix(), subscription, proration)
	}
	return fmt.Sprintf(`{
  "id": %q, "object": "invoice", "customer": %q, "status": "paid", "billing_reason": "subscription_cycle",
  "period_start": %d, "period_end": %d, "parent": %s,
  "lines": {"object": "list", "has_more": false, "data": [%s, %s]}
}`, stripeId("in"), customer, periodEnd.AddDate(0, -2, 0).Unix(), periodEnd.AddDate(0, -1, 0).Unix(), parent,
		line(periodEnd.AddDate(0, -1, 0), periodEnd, false), line(periodEnd.AddDate(0, -1, 0), periodEnd.AddDate(1, 0, 0), true))
}

// storeEvent stores a webhook event as WebhookHandler does, committed, and returns its billing_events id
func storeEvent(t *testing.T, eventType stripe.EventType, created time.Time, object string) (uuid.UUID, string) {
	t.Helper()
	if testPool == nil {
		t.Skip("DATABASE_URL isn't set")
	}
	stripeEventId, payload := eventFixture(eventType, created, object)
	inserted, err := pgtx.Run(t.Context(), testPool, true, func(tx pgx.Tx) (InsertedEvent, error) {
		return Postgres{}.InsertEvent(txSession{t.Context(), tx}, EventInsert{StripeEventId: stripeEventId, Type: string(eventType), Payload: payload})
	})
	noErr(t, err)
	return inserted.Id, stripeEventId
}

// process processes an event while Stripe has what the event's payload says
func process(t *testing.T, eventId uuid.UUID) error {
	t.Helper()
	fake := &fakeStripe{}
	event, err := readWrite(t, func(s txSession) (Event, error) { return Postgres{}.LockEvent(s, eventId) })
	if err == nil {
		var payload struct {
			Data struct{ Object json.RawMessage }
		}
		var object struct{ Id string }
		noErr(t, json.Unmarshal(event.Payload, &payload))
		noErr(t, json.Unmarshal(payload.Data.Object, &object))
		fake.has(object.Id, string(payload.Data.Object))
	}
	return processWith(t, fake, eventId)
}

// processWith processes an event while Stripe has what fake does
func processWith(t *testing.T, fake *fakeStripe, eventId uuid.UUID) error {
	t.Helper()
	return Client{Pool: testPool, Store: Postgres{}, Stripe: fake}.ProcessEvent(t.Context(), eventId)
}

// readWrite runs f in a transaction of its own that commits
func readWrite[T any](t *testing.T, f func(s txSession) (T, error)) (T, error) {
	t.Helper()
	ctx := t.Context()
	return pgtx.Run(ctx, testPool, true, func(tx pgx.Tx) (T, error) { return f(txSession{ctx, tx}) })
}

// readOnly runs f in a transaction rolled back after
func readOnly[T any](t *testing.T, f func(s txSession) (T, error)) (T, error) {
	t.Helper()
	ctx := t.Context()
	return pgtx.Run(ctx, testPool, false, func(tx pgx.Tx) (T, error) { return f(txSession{ctx, tx}) })
}

func committedEvent(t *testing.T, stripeEventId string) event {
	t.Helper()
	return must(readOnly(t, func(s txSession) (event, error) { return readEvent(t, s, stripeEventId), nil }))(t)
}

func storedSubscription(t *testing.T, stripeSubscriptionId string) Subscription {
	t.Helper()
	subs := must(readOnly(t, func(s txSession) ([]Subscription, error) {
		return psql.Scan[Subscription](s, psql.Select(raws(subscriptionColumns)...).From(psql.Raw("billing_subscriptions")).
			Where(psql.Raw("stripe_subscription_id").EQ(psql.Arg(stripeSubscriptionId))))
	}))(t)
	if len(subs) != 1 {
		t.Fatalf("want one subscription %s stored, got %d", stripeSubscriptionId, len(subs))
	}
	return subs[0]
}

func committedCustomer(t *testing.T, payerId uuid.UUID, stripeCustomerId string) Customer {
	t.Helper()
	customer, err := pgtx.Run(t.Context(), testPool, true, func(tx pgx.Tx) (Customer, error) {
		return Postgres{}.CreateCustomer(txSession{t.Context(), tx}, payerId, stripeCustomerId)
	})
	noErr(t, err)
	return customer
}

func isPermanent(err error) bool {
	return err != nil && reflect.TypeOf(err) == reflect.TypeOf(jobqueue.Permanent(errors.New("")))
}

func wantProcessed(t *testing.T, stripeEventId string) {
	t.Helper()
	if got := committedEvent(t, stripeEventId); got.Status != EventProcessed || got.ProcessedAt.IsNull() || !got.LastError.IsNull() {
		t.Fatalf("want event %s PROCESSED, got %+v", stripeEventId, got)
	}
}

// wantFailed checks err is the processing error, Permanent or not as permanent, and stored as the event's last_error
func wantFailed(t *testing.T, err error, permanent bool, stripeEventId string, contains string) {
	t.Helper()
	if err == nil || isPermanent(err) != permanent || !strings.Contains(err.Error(), contains) {
		t.Fatalf("want an error containing %q, permanent %t, got %v (permanent %t)", contains, permanent, err, isPermanent(err))
	}
	if got := committedEvent(t, stripeEventId); got.Status != EventFailed || got.LastError.GetOrZero() != err.Error() {
		t.Fatalf("want event %s FAILED with %q, got %+v", stripeEventId, err, got)
	}
}

func subscriptionCount(t *testing.T, customerId uuid.UUID) int {
	t.Helper()
	var count int
	noErr(t, testPool.QueryRow(t.Context(), "select count(*) from billing_subscriptions where customer_id = $1", customerId).Scan(&count))
	return count
}

// Checkout links its Stripe customer to the payer it names; it stores no subscription and no payment
func TestProcessCheckout(t *testing.T) {
	t.Parallel()
	ada := committedPayer(t)
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	cusAda := stripeId("cus")

	// a customer made elsewhere (a payment link): stored for the payer, once however often it's processed
	id, evt := storeEvent(t, stripe.EventTypeCheckoutSessionCompleted, at, checkoutFixture(stripe.CheckoutSessionModeSubscription, cusAda, ada.String()))
	noErr(t, process(t, id))
	wantProcessed(t, evt)
	if got := storedCustomer(t, ada); got != cusAda {
		t.Fatalf("want payer linked to %s, got %q", cusAda, got)
	}
	noErr(t, process(t, id)) // the job run again
	// Stripe's resend of an event processed before: RECEIVED again (see WebhookHandler), processed again, no change
	_, err := pgtx.Run(t.Context(), testPool, true, func(tx pgx.Tx) (struct{}, error) {
		return struct{}{}, Postgres{}.MarkEvent(txSession{t.Context(), tx}, evt, EventReceived, "")
	})
	noErr(t, err)
	noErr(t, process(t, id))
	wantProcessed(t, evt)
	customer := must(readOnly(t, func(s txSession) (Customer, error) { return Postgres{}.CustomerForPayer(s, ada) }))(t)
	if subscriptionCount(t, customer.Id) != 0 {
		t.Fatal("want a subscription checkout to store no subscription")
	}

	// the usual way: Client stored the customer, and payment mode's checkout is done once processed
	bob := committedPayer(t)
	cusBob := committedCustomer(t, bob, stripeId("cus")).StripeCustomerId
	for _, eventType := range []stripe.EventType{stripe.EventTypeCheckoutSessionCompleted, stripe.EventTypeCheckoutSessionAsyncPaymentSucceeded,
		stripe.EventTypeCheckoutSessionAsyncPaymentFailed} {
		id, evt := storeEvent(t, eventType, at, checkoutFixture(stripe.CheckoutSessionModePayment, cusBob, bob.String()))
		noErr(t, process(t, id))
		wantProcessed(t, evt)
	}
	// a payment without a customer: nobody to link
	id, evt = storeEvent(t, stripe.EventTypeCheckoutSessionCompleted, at, checkoutFixture(stripe.CheckoutSessionModePayment, "", ""))
	noErr(t, process(t, id))
	wantProcessed(t, evt)
	// a payment by a customer of no payer here, naming none: nobody to link either
	id, evt = storeEvent(t, stripe.EventTypeCheckoutSessionCompleted, at, checkoutFixture(stripe.CheckoutSessionModePayment, stripeId("cus"), ""))
	noErr(t, process(t, id))
	wantProcessed(t, evt)
	if got := storedCustomer(t, bob); got != cusBob {
		t.Fatalf("want bob's customer kept, got %q", got)
	}

	// what no retry fixes
	for _, c := range []struct{ what, customer, ref, err string }{
		{"customer of another payer", cusAda, bob.String(), "is payer"},
		{"payer with another customer", stripeId("cus"), bob.String(), "already has customer"},
		{"unknown customer, no payer", stripeId("cus"), "", "names no payer"},
		{"payer that doesn't exist", stripeId("cus"), uuid.NewString(), "is no payer"},
		{"reference not a payer id", cusBob, "order-17", "isn't a payer id"},
	} {
		id, evt := storeEvent(t, stripe.EventTypeCheckoutSessionCompleted, at, checkoutFixture(stripe.CheckoutSessionModeSubscription, c.customer, c.ref))
		t.Run(c.what, func(t *testing.T) { wantFailed(t, process(t, id), true, evt, c.err) })
	}
	if got := storedCustomer(t, bob); got != cusBob {
		t.Fatalf("want a failed checkout to leave bob's customer, got %q", got)
	}
}

// a subscription event stores what Stripe has when it's processed, whatever its own copy says: late, replayed and
// out of order ones change nothing
func TestProcessSubscriptionEvents(t *testing.T) {
	t.Parallel()
	payer := committedPayer(t)
	customer := committedCustomer(t, payer, stripeId("cus"))
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	periodEnd := at.AddDate(0, 1, 0)
	fake := &fakeStripe{}
	incomplete := subscriptionFields{id: stripeId("sub"), customer: customer.StripeCustomerId, status: "incomplete", price: "price_monthly", periodEnd: periodEnd, seats: 2}
	// apply processes an event whose payload says sent
	apply := func(eventType stripe.EventType, sent subscriptionFields) Subscription {
		t.Helper()
		id, evt := storeEvent(t, eventType, at, subscriptionFixture(sent))
		noErr(t, processWith(t, fake, id))
		wantProcessed(t, evt)
		return storedSubscription(t, sent.id)
	}
	updated := func(now subscriptionFields) Subscription {
		t.Helper()
		fake.has(now.id, subscriptionFixture(now))
		return apply(stripe.EventTypeCustomerSubscriptionUpdated, now)
	}

	// Checkout's created (incomplete) and updated (active) arrive in either order
	active := incomplete
	active.status = "active"
	got := updated(active)
	if got.Status != "active" || got.CustomerId != customer.Id || got.StripePriceId != "price_monthly" || got.Seats != 2 ||
		!got.CurrentPeriodEnd.Equal(periodEnd) || got.CancelAtPeriodEnd || got.ReadAt.IsZero() {
		t.Fatalf("got %+v", got)
	}
	if got = apply(stripe.EventTypeCustomerSubscriptionCreated, incomplete); got.Status != "active" {
		t.Fatalf("want a late created to leave it active, got %+v", got)
	}

	// canceled at the period's end, through either field
	canceling := active
	canceling.cancelAtPeriodEnd = true
	if got = updated(canceling); !got.CancelAtPeriodEnd {
		t.Fatalf("want cancel_at_period_end stored, got %+v", got)
	}
	canceling.cancelAtPeriodEnd, canceling.cancelAt = false, periodEnd
	if got = updated(canceling); !got.CancelAtPeriodEnd {
		t.Fatalf("want cancel_at at the period's end stored as canceling, got %+v", got)
	}
	canceling.cancelAt = periodEnd.AddDate(1, 0, 0)
	if got = updated(canceling); got.CancelAtPeriodEnd {
		t.Fatalf("want a cancel_at after the period not canceling it, got %+v", got)
	}
	renewed := active
	renewed.price, renewed.periodEnd = "price_yearly", periodEnd.AddDate(1, 0, 0)
	if got = updated(renewed); got.CancelAtPeriodEnd || got.StripePriceId != "price_yearly" || !got.CurrentPeriodEnd.Equal(renewed.periodEnd) {
		t.Fatalf("want the new price and period stored, got %+v", got)
	}

	// ended, then an update from before it arrives
	ended := renewed
	ended.status = "canceled"
	fake.has(ended.id, subscriptionFixture(ended))
	if got = apply(stripe.EventTypeCustomerSubscriptionDeleted, ended); got.Status != "canceled" {
		t.Fatalf("want deleted stored canceled, got %+v", got)
	}
	if got = apply(stripe.EventTypeCustomerSubscriptionUpdated, renewed); got.Status != "canceled" {
		t.Fatalf("want a late update to leave it canceled, got %+v", got)
	}
	if n := subscriptionCount(t, customer.Id); n != 1 {
		t.Fatalf("want one subscription, got %d", n)
	}
}

// of two events processed at once, the read of Stripe that started last wins, though the other finishes after it
func TestProcessSubscriptionReadsOverlap(t *testing.T) {
	t.Parallel()
	customer := committedCustomer(t, committedPayer(t), stripeId("cus"))
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	sub := subscriptionFields{id: stripeId("sub"), customer: customer.StripeCustomerId, status: "active", price: "price_monthly", periodEnd: at.AddDate(0, 1, 0)}
	canceled := sub
	canceled.status = "canceled"
	first, firstEvt := storeEvent(t, stripe.EventTypeCustomerSubscriptionUpdated, at, subscriptionFixture(sub))
	second, secondEvt := storeEvent(t, stripe.EventTypeCustomerSubscriptionDeleted, at, subscriptionFixture(canceled))

	slow := &fakeStripe{}
	slow.has(sub.id, subscriptionFixture(sub))
	// it's canceled, and that event processed, after the first event's read and before its write
	slow.afterRead = func() { noErr(t, process(t, second)) }
	noErr(t, processWith(t, slow, first))
	wantProcessed(t, firstEvt)
	wantProcessed(t, secondEvt)
	if got := storedSubscription(t, sub.id); got.Status != "canceled" {
		t.Fatalf("want the later read's canceled kept, got %+v", got)
	}
}

// a read of Stripe that fails leaves the event FAILED and to be retried
func TestProcessSubscriptionUnreadable(t *testing.T) {
	t.Parallel()
	customer := committedCustomer(t, committedPayer(t), stripeId("cus"))
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	sub := subscriptionFields{id: stripeId("sub"), customer: customer.StripeCustomerId, status: "active", price: "price_monthly", periodEnd: at.AddDate(0, 1, 0)}
	id, evt := storeEvent(t, stripe.EventTypeCustomerSubscriptionUpdated, at, subscriptionFixture(sub))
	wantFailed(t, processWith(t, &fakeStripe{}, id), false, evt, "reading subscription "+sub.id)
	noErr(t, process(t, id)) // the job's retry
	wantProcessed(t, evt)
	if got := storedSubscription(t, sub.id); got.Status != "active" {
		t.Fatalf("got %+v", got)
	}
}

// a subscription event for a customer not stored yet fails and retries, succeeding once Checkout's event linked it
func TestProcessSubscriptionBeforeItsCustomer(t *testing.T) {
	t.Parallel()
	payer := committedPayer(t)
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	cus := stripeId("cus")
	sub := subscriptionFields{id: stripeId("sub"), customer: cus, status: "active", price: "price_monthly", periodEnd: at.AddDate(0, 1, 0)}

	id, evt := storeEvent(t, stripe.EventTypeCustomerSubscriptionCreated, at, subscriptionFixture(sub))
	wantFailed(t, process(t, id), false, evt, "isn't stored yet")
	var stored int
	noErr(t, testPool.QueryRow(t.Context(), "select count(*) from billing_subscriptions where stripe_subscription_id = $1", sub.id).Scan(&stored))
	if stored != 0 {
		t.Fatalf("want the failed processing rolled back, got %d subscriptions", stored)
	}

	checkoutId, _ := storeEvent(t, stripe.EventTypeCheckoutSessionCompleted, at, checkoutFixture(stripe.CheckoutSessionModeSubscription, cus, payer.String()))
	noErr(t, process(t, checkoutId))
	noErr(t, process(t, id)) // the job's retry
	wantProcessed(t, evt)
	if got := storedSubscription(t, sub.id); got.Status != "active" {
		t.Fatalf("got %+v", got)
	}
}

// invoice events are recorded and change no subscription, whatever its status: that comes from Stripe's subscription
// events. They don't wait for the subscription to be stored either.
func TestProcessInvoices(t *testing.T) {
	t.Parallel()
	payer := committedPayer(t)
	customer := committedCustomer(t, payer, stripeId("cus"))
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	periodEnd := at.AddDate(0, 1, 0)
	invoices := []stripe.EventType{stripe.EventTypeInvoicePaid, stripe.EventTypeInvoicePaymentFailed}
	apply := func(eventType stripe.EventType, created time.Time, object string) {
		t.Helper()
		id, evt := storeEvent(t, eventType, created, object)
		noErr(t, process(t, id))
		wantProcessed(t, evt)
	}

	for _, eventType := range invoices {
		apply(eventType, at, invoiceFixture(stripeId("sub"), customer.StripeCustomerId, periodEnd))
		apply(eventType, at, invoiceFixture("", customer.StripeCustomerId, periodEnd))
	}
	if n := subscriptionCount(t, customer.Id); n != 0 {
		t.Fatalf("want invoices to store no subscription, got %d", n)
	}

	for _, status := range []string{"active", "past_due", "trialing", "incomplete", "unpaid", "paused", "canceled"} {
		sub := subscriptionFields{id: stripeId("sub"), customer: customer.StripeCustomerId, status: status, price: "price_monthly", periodEnd: periodEnd}
		apply(stripe.EventTypeCustomerSubscriptionCreated, at, subscriptionFixture(sub))
		before := storedSubscription(t, sub.id)
		for _, eventType := range invoices {
			apply(eventType, at.Add(time.Hour), invoiceFixture(sub.id, customer.StripeCustomerId, periodEnd.AddDate(0, 1, 0)))
			if got := storedSubscription(t, sub.id); got != before {
				t.Fatalf("%s, %s: want it left as %+v, got %+v", status, eventType, before, got)
			}
		}
		// a subscription event from before the invoices, arriving after them, still applies
		late := sub
		late.price = "price_yearly"
		apply(stripe.EventTypeCustomerSubscriptionUpdated, at.Add(time.Minute), subscriptionFixture(late))
		if got := storedSubscription(t, sub.id); got.Status != status || got.StripePriceId != "price_yearly" {
			t.Fatalf("%s: want the update applied, got %+v", status, got)
		}
	}
}

// payloads that can't be processed fail permanently; an event never stored too
func TestProcessMalformed(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		what      string
		eventType stripe.EventType
		object    string
		err       string
	}{
		{"no data object", stripe.EventTypeInvoicePaid, `null`, "no data object"},
		{"subscription without items", stripe.EventTypeCustomerSubscriptionUpdated,
			`{"id": "sub_x", "object": "subscription", "customer": "cus_x", "status": "active", "items": {"data": []}}`, "without an item"},
		{"subscription without customer", stripe.EventTypeCustomerSubscriptionUpdated, `{"id": "sub_x", "status": "active"}`, "without an id, customer"},
		{"subscription without id", stripe.EventTypeCustomerSubscriptionUpdated, `{"status": "active"}`, "without an id"},
		{"subscription checkout without customer", stripe.EventTypeCheckoutSessionCompleted,
			checkoutFixture(stripe.CheckoutSessionModeSubscription, "", ""), "has no customer"},
	} {
		id, evt := storeEvent(t, c.eventType, at, c.object)
		t.Run(c.what, func(t *testing.T) { wantFailed(t, process(t, id), true, evt, c.err) })
	}

	if err := process(t, uuid.New()); !isPermanent(err) {
		t.Fatalf("want an event never stored to fail permanently, got %v", err)
	}
}

// Register's handler runs queued events: done when processed, failed at once when the payload can't be
func TestRegisterRunsEvents(t *testing.T) {
	t.Parallel()
	payer := committedPayer(t)
	cus := stripeId("cus")
	at := time.Now()
	q := jobqueue.New(testPool)
	fake := &fakeStripe{}
	fake.has("sub_x", `{"id": "sub_x"}`)
	Register(q, Client{Pool: testPool, Store: Postgres{}, Stripe: fake})
	if kinds := q.Kinds(); len(kinds) != 1 || kinds[0] != EventJobKind {
		t.Fatalf("got %v", kinds)
	}
	run := func(id uuid.UUID, stripeEventId string) (status string, attempts int) {
		t.Helper()
		_, err := pgtx.Run(t.Context(), testPool, true, func(tx pgx.Tx) (int64, error) {
			return jobqueue.Enqueue(txSession{t.Context(), tx}, jobqueue.Job{Kind: EventJobKind, SubjectId: id, DedupeKey: stripeEventId})
		})
		noErr(t, err)
		if !q.RunDue(context.Background()) {
			t.Fatal("want the job run")
		}
		noErr(t, testPool.QueryRow(t.Context(), "select status, attempts from jobs where subject_id = $1", id).Scan(&status, &attempts))
		return status, attempts
	}

	id, evt := storeEvent(t, stripe.EventTypeCheckoutSessionCompleted, at, checkoutFixture(stripe.CheckoutSessionModeSubscription, cus, payer.String()))
	if status, _ := run(id, evt); status != "DONE" {
		t.Fatalf("want the job done, got %s", status)
	}
	wantProcessed(t, evt)
	if got := storedCustomer(t, payer); got != cus {
		t.Fatalf("want the customer linked, got %q", got)
	}

	id, evt = storeEvent(t, stripe.EventTypeCustomerSubscriptionUpdated, at, `{"id": "sub_x"}`)
	if status, attempts := run(id, evt); status != "FAILED" || attempts != 1 {
		t.Fatalf("want a malformed event's job failed on its first attempt, got %s after %d", status, attempts)
	}
	if got := committedEvent(t, evt); got.Status != EventFailed {
		t.Fatalf("want the event FAILED, got %+v", got)
	}

	// a job failing outside ProcessEvent's savepoint (timeouts, lost connections) records nothing on the event: when the
	// queue gives up on it, the event is FAILED with why, so a resend queues it again
	id, evt = storeEvent(t, stripe.EventTypeCheckoutSessionCompleted, at, checkoutFixture(stripe.CheckoutSessionModeSubscription, stripeId("cus"), payer.String()))
	_, err := pgtx.Run(t.Context(), testPool, true, func(tx pgx.Tx) (int64, error) {
		return jobqueue.Enqueue(txSession{t.Context(), tx}, jobqueue.Job{Kind: EventJobKind, SubjectId: id, DedupeKey: evt})
	})
	noErr(t, err)
	_, err = testPool.Exec(t.Context(), "update jobs set attempts = $2, last_error = 'context deadline exceeded' where subject_id = $1", id, EventMaxAttempts)
	noErr(t, err)
	if !q.RunDue(context.Background()) {
		t.Fatal("want the job run")
	}
	var status string
	noErr(t, testPool.QueryRow(t.Context(), "select status from jobs where subject_id = $1", id).Scan(&status))
	want := fmt.Sprintf("Gave up after %d attempts. context deadline exceeded", EventMaxAttempts)
	if got := committedEvent(t, evt); status != "FAILED" || got.Status != EventFailed || got.LastError.GetOrZero() != want {
		t.Fatalf("want the job and event FAILED with %q, got job %s, event %+v", want, status, got)
	}

	// an event processed, whose job the queue then gives up on, stays PROCESSED
	id, evt = storeEvent(t, stripe.EventTypeCheckoutSessionCompleted, at, checkoutFixture(stripe.CheckoutSessionModeSubscription, cus, payer.String()))
	noErr(t, process(t, id))
	wantProcessed(t, evt)
	_, err = pgtx.Run(t.Context(), testPool, true, func(tx pgx.Tx) (int64, error) {
		return jobqueue.Enqueue(txSession{t.Context(), tx}, jobqueue.Job{Kind: EventJobKind, SubjectId: id, DedupeKey: evt})
	})
	noErr(t, err)
	_, err = testPool.Exec(t.Context(), "update jobs set attempts = $2, last_error = 'context deadline exceeded' where subject_id = $1", id, EventMaxAttempts)
	noErr(t, err)
	if !q.RunDue(context.Background()) {
		t.Fatal("want the job run")
	}
	noErr(t, testPool.QueryRow(t.Context(), "select status from jobs where subject_id = $1", id).Scan(&status))
	if status != "FAILED" {
		t.Fatalf("want the job FAILED, got %s", status)
	}
	wantProcessed(t, evt)
}
