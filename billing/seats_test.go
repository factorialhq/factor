package billing

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stripe/stripe-go/v87"
)

// SetSeats reaches Stripe only for a live subscription of the payer's own
func TestSetSeats(t *testing.T) {
	t.Parallel()
	org, other := committedPayer(t), committedPayer(t)
	customer := committedCustomer(t, org, stripeId("cus"))
	live, ended := stripeId("sub"), stripeId("sub")
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for id, status := range map[string]string{live: "active", ended: "canceled"} {
		event, _ := storeEvent(t, stripe.EventTypeCustomerSubscriptionUpdated, at, subscriptionFixture(subscriptionFields{
			id: id, customer: customer.StripeCustomerId, status: status, price: "price_team", periodEnd: at.AddDate(0, 1, 0), seats: 3}))
		noErr(t, process(t, event))
	}
	fake := &fakeStripe{}
	client, ctx := Client{Pool: testPool, Store: Postgres{}, Stripe: fake}, context.Background()

	noErr(t, client.SetSeats(ctx, org, live, 5))
	for name, c := range map[string]struct {
		payer uuid.UUID
		id    string
	}{"another payer's": {other, live}, "ended": {org, ended}, "unknown": {org, "sub_unknown"}} {
		if err := client.SetSeats(ctx, c.payer, c.id, 7); !errors.Is(err, ErrSubscriptionNotFound) {
			t.Errorf("%s: want ErrSubscriptionNotFound, got %v", name, err)
		}
	}
	if err := client.SetSeats(ctx, org, live, 0); err == nil {
		t.Error("want 0 seats refused")
	}
	if want := map[string]int64{live: 5}; !maps.Equal(fake.seats, want) {
		t.Fatalf("seats set: got %v, want %v", fake.seats, want)
	}
	// the stored number changes only with Stripe's event
	if got := storedSubscription(t, live).Seats; got != 3 {
		t.Fatalf("stored seats: got %d, want 3 until the event", got)
	}
	event, _ := storeEvent(t, stripe.EventTypeCustomerSubscriptionUpdated, at.Add(time.Minute), subscriptionFixture(subscriptionFields{
		id: live, customer: customer.StripeCustomerId, status: "active", price: "price_team", periodEnd: at.AddDate(0, 1, 0), seats: 5}))
	noErr(t, process(t, event))
	if got := storedSubscription(t, live).Seats; got != 5 {
		t.Fatalf("stored seats: got %d, want the event's 5", got)
	}
}

// Stripe's side sends the item's new quantity, prorated (the prorations invoiced monthly when the price bills less often,
// unless they're on a schedule already, and the schedule cleared when it bills monthly), and nothing when it already
// has it, the price is metered, there are several items, it isn't paid up or it has ended
func TestStripeSetSeats(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		quantity, usage string
		others          string // items after the first
		status          string
		interval        string // the price's
		count           int    // the price's interval_count
		scheduled       string // the pending_invoice_item_interval it has
		updated         bool   // whether an update is sent
		sets            string // the update's pending_invoice_item_interval[interval], "" for none
		unsets          bool   // whether the update clears pending_invoice_item_interval
		err             error  // nil for none, errAny for one that's no sentinel
	}{
		"monthly":     {"3", "licensed", "", "active", "month", 1, "null", true, "", false, nil},
		"yearly":      {"3", "licensed", "", "active", "year", 1, "null", true, "month", false, nil},
		"fewer":       {"9", "licensed", "", "active", "year", 1, "null", true, "month", false, nil},
		"quarterly":   {"3", "licensed", "", "active", "month", 3, "null", true, "month", false, nil},
		"trial":       {"3", "licensed", "", "trialing", "year", 1, "null", true, "month", false, nil},
		"scheduled":   {"3", "licensed", "", "active", "year", 1, `{"interval": "month", "interval_count": 1}`, true, "", false, nil},
		"now monthly": {"3", "licensed", "", "active", "month", 1, `{"interval": "month", "interval_count": 1}`, true, "", true, nil},
		"same":        {"5", "licensed", "", "active", "month", 1, "null", false, "", false, nil},
		"metered":     {"null", "metered", "", "active", "month", 1, "null", false, "", false, errAny},
		"several":     {"3", "licensed", `, {"id": "si_addon", "quantity": 1}`, "active", "month", 1, "null", false, "", false, errAny},
		"past due":    {"3", "licensed", "", "past_due", "year", 1, "null", false, "", false, ErrSubscriptionUnpaid},
		"unpaid":      {"3", "licensed", "", "unpaid", "year", 1, "null", false, "", false, ErrSubscriptionUnpaid},
		"ended":       {"3", "licensed", "", "canceled", "month", 1, "null", false, "", false, ErrSubscriptionNotFound},
	} {
		var updates []url.Values
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/subscriptions/sub_1" {
				http.NotFound(w, r)
				return
			}
			if r.Method == http.MethodPost {
				body, _ := io.ReadAll(r.Body)
				form, _ := url.ParseQuery(string(body))
				updates = append(updates, form)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"id": "sub_1", "object": "subscription", "status": %q, "pending_invoice_item_interval": %s, "items": {"object": "list", "data": [
  {"id": "si_seats", "quantity": %s, "price": {"id": "price_team", "recurring": {"usage_type": %q, "interval": %q, "interval_count": %d}}}%s]}}`,
				c.status, c.scheduled, c.quantity, c.usage, c.interval, c.count, c.others)
		}))
		defer server.Close()
		api := must(NewStripe(StripeConfig{SecretKey: "sk_test_fake", URL: server.URL}))(t)
		err := api.SetSeats(context.Background(), "sub_1", 5)
		if (err != nil) != (c.err != nil) || c.err != nil && c.err != errAny && !errors.Is(err, c.err) {
			t.Errorf("%s: got %v, want %v", name, err, c.err)
		}
		if (len(updates) == 1) != c.updated || len(updates) > 1 {
			t.Errorf("%s: got updates %v, want one: %t", name, updates, c.updated)
		}
		for _, form := range updates {
			if form.Get("items[0][id]") != "si_seats" || form.Get("items[0][quantity]") != "5" || form.Get("proration_behavior") != "create_prorations" ||
				form.Get("pending_invoice_item_interval[interval]") != c.sets || form.Has("pending_invoice_item_interval") != c.unsets {
				t.Errorf("%s: got %v", name, form)
			}
		}
	}
}

// errAny is a test's want of some error, no sentinel in particular
var errAny = errors.New("any error")
