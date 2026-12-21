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

// Stripe's side sends the item's new quantity, prorated (the prorations invoiced monthly when the period is over a month,
// unless they're on a schedule already), and nothing when it already has it, the price is metered, there are several items
// or it has ended
func TestStripeSetSeats(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		quantity, usage string
		others          string // items after the first
		status          string
		days            int    // the period's length
		scheduled       string // the pending_invoice_item_interval it has
		updated         bool   // whether an update is sent
		interval        string // the update's pending_invoice_item_interval, "" for none
		fails           bool
	}{
		"monthly":   {"3", "licensed", "", "active", 31, "null", true, "", false},
		"yearly":    {"3", "licensed", "", "active", 365, "null", true, "month", false},
		"fewer":     {"9", "licensed", "", "active", 365, "null", true, "month", false},
		"scheduled": {"3", "licensed", "", "active", 365, `{"interval": "month", "interval_count": 1}`, true, "", false},
		"same":      {"5", "licensed", "", "active", 31, "null", false, "", false},
		"metered":   {"null", "metered", "", "active", 31, "null", false, "", true},
		"several":   {"3", "licensed", `, {"id": "si_addon", "quantity": 1}`, "active", 31, "null", false, "", true},
		"ended":     {"3", "licensed", "", "canceled", 31, "null", false, "", true},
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
  {"id": "si_seats", "quantity": %s, "current_period_start": 1765000000, "current_period_end": %d, "price": {"id": "price_team", "recurring": {"usage_type": %q}}}%s]}}`, c.status, c.scheduled, c.quantity, 1765000000+c.days*86400, c.usage, c.others)
		}))
		defer server.Close()
		api := must(NewStripe(StripeConfig{SecretKey: "sk_test_fake", URL: server.URL}))(t)
		if err := api.SetSeats(context.Background(), "sub_1", 5); (err != nil) != c.fails || (c.status == "canceled") != errors.Is(err, ErrSubscriptionNotFound) {
			t.Errorf("%s: got %v, want an error %t", name, err, c.fails)
		}
		if (len(updates) == 1) != c.updated || len(updates) > 1 {
			t.Errorf("%s: got updates %v, want one: %t", name, updates, c.updated)
		}
		for _, form := range updates {
			if form.Get("items[0][id]") != "si_seats" || form.Get("items[0][quantity]") != "5" || form.Get("proration_behavior") != "create_prorations" ||
				form.Get("pending_invoice_item_interval[interval]") != c.interval {
				t.Errorf("%s: got %v", name, form)
			}
		}
	}
}
