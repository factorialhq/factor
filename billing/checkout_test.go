package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/factorialhq/factor/pgtx"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stripe/stripe-go/v87"
)

// fakeStripe is StripeAPI in memory: customers are cus_<payer id>_<n>, each session's URL names its customer
type fakeStripe struct {
	mu        sync.Mutex
	customers []string // id of each customer made
	sessions  []fakeSession
	portals   []fakePortal
	seats     map[string]int64 // set by SetSeats, by subscription
	// subscriptions are what Stripe has now, as subscriptionFixture's JSON by id
	subscriptions map[string]string
	// afterRead runs in GetSubscription, once it has read the subscription and before it answers
	afterRead func()
	// beforeCustomer runs inside CreateCustomer, before it answers
	beforeCustomer func()
	customerErr    error
	sessionErr     error
	portalErr      error
}

type fakePortal struct {
	customer  string
	returnURL string
}

type fakeSession struct {
	customer string
	params   Params
}

func (f *fakeStripe) CreateCustomer(_ context.Context, payerId uuid.UUID) (string, error) {
	if f.beforeCustomer != nil {
		f.beforeCustomer()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.customerErr != nil {
		return "", f.customerErr
	}
	id := fmt.Sprintf("cus_%s_%d", payerId, len(f.customers)+1)
	f.customers = append(f.customers, id)
	return id, nil
}

func (f *fakeStripe) CreateCheckoutSession(_ context.Context, stripeCustomerId string, params Params) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sessionErr != nil {
		return "", f.sessionErr
	}
	f.sessions = append(f.sessions, fakeSession{customer: stripeCustomerId, params: params})
	return "https://checkout.stripe.test/" + stripeCustomerId, nil
}

func (f *fakeStripe) CreatePortalSession(_ context.Context, stripeCustomerId string, returnURL string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.portalErr != nil {
		return "", f.portalErr
	}
	f.portals = append(f.portals, fakePortal{customer: stripeCustomerId, returnURL: returnURL})
	return "https://billing.stripe.test/" + stripeCustomerId, nil
}

func (f *fakeStripe) SetSeats(_ context.Context, stripeSubscriptionId string, seats int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.seats == nil {
		f.seats = map[string]int64{}
	}
	f.seats[stripeSubscriptionId] = seats
	return nil
}

func (f *fakeStripe) GetSubscription(_ context.Context, stripeSubscriptionId string) (*stripe.Subscription, error) {
	f.mu.Lock()
	object, ok := f.subscriptions[stripeSubscriptionId]
	f.mu.Unlock()
	if !ok {
		return nil, &stripe.Error{Code: stripe.ErrorCodeResourceMissing, Msg: "No such subscription: " + stripeSubscriptionId}
	}
	if f.afterRead != nil {
		f.afterRead()
	}
	var subscription stripe.Subscription
	return &subscription, json.Unmarshal([]byte(object), &subscription)
}

// has makes object what Stripe has for subscription id from now on
func (f *fakeStripe) has(id string, object string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.subscriptions == nil {
		f.subscriptions = map[string]string{}
	}
	f.subscriptions[id] = object
}

// committedPayer adds a payer in a transaction of its own, as Client reads and writes in its own
func committedPayer(t *testing.T) uuid.UUID {
	t.Helper()
	if testPool == nil {
		t.Skip("DATABASE_URL isn't set")
	}
	ctx := context.Background()
	return must(pgtx.Run(ctx, testPool, true, func(tx pgx.Tx) (uuid.UUID, error) { return payer(t, txSession{ctx, tx}), nil }))(t)
}

// storedCustomer is payer payerId's stored Stripe customer id, or "" without one
func storedCustomer(t *testing.T, payerId uuid.UUID) string {
	t.Helper()
	ctx := context.Background()
	customer, err := pgtx.Run(ctx, testPool, false, func(tx pgx.Tx) (Customer, error) {
		return Postgres{}.CustomerForPayer(txSession{ctx, tx}, payerId)
	})
	if errors.Is(err, ErrCustomerNotFound) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return customer.StripeCustomerId
}

var subscription = Params{Mode: ModeSubscription, PriceID: "price_monthly", SuccessURL: "https://app.test/ok", CancelURL: "https://app.test/back"}

// the first checkout makes and stores the payer's Stripe customer, later ones reuse it
func TestCheckoutCustomer(t *testing.T) {
	t.Parallel()
	ctx, fake := context.Background(), &fakeStripe{}
	client := Client{Pool: testPool, Store: Postgres{}, Stripe: fake}
	ada := committedPayer(t)

	got := must(client.CreateCheckoutSession(ctx, ada, subscription))(t)
	customer := "cus_" + ada.String() + "_1"
	if want := "https://checkout.stripe.test/" + customer; got != want {
		t.Fatalf("URL: got %q, want %q", got, want)
	}
	if stored := storedCustomer(t, ada); stored != customer {
		t.Fatalf("stored customer: got %q, want %q", stored, customer)
	}

	payment := Params{Mode: ModePayment, PriceID: "price_once", SuccessURL: "https://app.test/paid", CancelURL: "https://app.test/cart"}
	must(client.CreateCheckoutSession(ctx, ada, payment))(t)
	if len(fake.customers) != 1 {
		t.Fatalf("want one Stripe customer made, got %v", fake.customers)
	}
	want := []fakeSession{{customer: customer, params: subscription}, {customer: customer, params: payment}}
	if len(fake.sessions) != 2 || fake.sessions[0] != want[0] || fake.sessions[1] != want[1] {
		t.Fatalf("sessions: got %+v, want %+v", fake.sessions, want)
	}
}

// a customer stored while Stripe made another (a double click) is the one checkout uses
func TestCheckoutCustomerStoredMeanwhile(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	bob := committedPayer(t)
	fake := &fakeStripe{beforeCustomer: func() {
		_, err := pgtx.Run(ctx, testPool, true, func(tx pgx.Tx) (Customer, error) {
			return Postgres{}.CreateCustomer(txSession{ctx, tx}, bob, "cus_first_click")
		})
		if err != nil {
			t.Error(err)
		}
	}}
	client := Client{Pool: testPool, Store: Postgres{}, Stripe: fake}

	must(client.CreateCheckoutSession(ctx, bob, subscription))(t)
	if stored := storedCustomer(t, bob); stored != "cus_first_click" {
		t.Fatalf("stored customer: got %q, want the first click's", stored)
	}
	if len(fake.sessions) != 1 || fake.sessions[0].customer != "cus_first_click" {
		t.Fatalf("want the session for the first click's customer, got %+v", fake.sessions)
	}
}

// Stripe's errors come back, and a customer Stripe didn't make isn't stored
func TestCheckoutStripeErrors(t *testing.T) {
	t.Parallel()
	ctx, refused := context.Background(), errors.New("stripe said no")

	carol := committedPayer(t)
	client := Client{Pool: testPool, Store: Postgres{}, Stripe: &fakeStripe{customerErr: refused}}
	if _, err := client.CreateCheckoutSession(ctx, carol, subscription); !errors.Is(err, refused) {
		t.Fatalf("customer refused: got %v", err)
	}
	if stored := storedCustomer(t, carol); stored != "" {
		t.Fatalf("want no customer stored, got %q", stored)
	}

	dan := committedPayer(t)
	client.Stripe = &fakeStripe{sessionErr: refused}
	if _, err := client.CreateCheckoutSession(ctx, dan, subscription); !errors.Is(err, refused) {
		t.Fatalf("session refused: got %v", err)
	}
	// the customer Stripe made is kept for the next try
	if stored := storedCustomer(t, dan); stored == "" {
		t.Fatal("want the customer stored")
	}
}

// params checkout can't use are refused before any Stripe call or query
func TestCheckoutParams(t *testing.T) {
	t.Parallel()
	fake := &fakeStripe{}
	client := Client{Store: Postgres{}, Stripe: fake}
	for name, params := range map[string]Params{
		"no mode":              {PriceID: "price_x", SuccessURL: "https://a.test/ok", CancelURL: "https://a.test/no"},
		"unknown mode":         {Mode: "setup", PriceID: "price_x", SuccessURL: "https://a.test/ok", CancelURL: "https://a.test/no"},
		"no price":             {Mode: ModePayment, SuccessURL: "https://a.test/ok", CancelURL: "https://a.test/no"},
		"negative seats":       {Mode: ModeSubscription, PriceID: "price_x", Seats: -1, SuccessURL: "https://a.test/ok", CancelURL: "https://a.test/no"},
		"metered with seats":   {Mode: ModeSubscription, PriceID: "price_x", Seats: 3, Metered: true, SuccessURL: "https://a.test/ok", CancelURL: "https://a.test/no"},
		"no success URL":       {Mode: ModePayment, PriceID: "price_x", CancelURL: "https://a.test/no"},
		"no cancel URL":        {Mode: ModeSubscription, PriceID: "price_x", SuccessURL: "https://a.test/ok"},
		"relative success URL": {Mode: ModePayment, PriceID: "price_x", SuccessURL: "/ok", CancelURL: "https://a.test/no"},
		"relative cancel URL":  {Mode: ModePayment, PriceID: "price_x", SuccessURL: "https://a.test/ok", CancelURL: "/no"},
		"metered once":         {Mode: ModePayment, PriceID: "price_x", SuccessURL: "https://a.test/ok", CancelURL: "https://a.test/no", Metered: true},
	} {
		if _, err := client.CreateCheckoutSession(context.Background(), uuid.New(), params); err == nil {
			t.Errorf("%s: want it refused", name)
		}
	}
	if len(fake.customers)+len(fake.sessions) != 0 {
		t.Fatalf("want no Stripe calls, got %+v", fake)
	}
}

// the portal is for the payer's stored customer, and never makes one
func TestPortal(t *testing.T) {
	t.Parallel()
	ctx, fake := context.Background(), &fakeStripe{}
	client := Client{Pool: testPool, Store: Postgres{}, Stripe: fake}
	ada, bob := committedPayer(t), committedPayer(t)
	committedCustomer(t, ada, "cus_portal_ada")

	got := must(client.CreatePortalSession(ctx, ada, "https://app.test/account"))(t)
	if want := "https://billing.stripe.test/cus_portal_ada"; got != want {
		t.Fatalf("URL: got %q, want %q", got, want)
	}
	if want := (fakePortal{customer: "cus_portal_ada", returnURL: "https://app.test/account"}); len(fake.portals) != 1 || fake.portals[0] != want {
		t.Fatalf("portals: got %+v, want %+v", fake.portals, want)
	}

	if _, err := client.CreatePortalSession(ctx, bob, "https://app.test/account"); !errors.Is(err, ErrCustomerNotFound) {
		t.Fatalf("payer without a customer: got %v, want ErrCustomerNotFound", err)
	}
	if len(fake.customers) != 0 || len(fake.portals) != 1 || storedCustomer(t, bob) != "" {
		t.Fatalf("want no customer made and no other session, got %+v", fake)
	}

	refused := errors.New("stripe said no")
	client.Stripe = &fakeStripe{portalErr: refused}
	if _, err := client.CreatePortalSession(ctx, ada, "https://app.test/account"); !errors.Is(err, refused) {
		t.Fatalf("portal refused: got %v", err)
	}
}

// a return URL that isn't absolute http(s) is refused before any query or Stripe call
func TestPortalReturnURL(t *testing.T) {
	t.Parallel()
	fake := &fakeStripe{}
	client := Client{Store: Postgres{}, Stripe: fake}
	for _, returnURL := range []string{"", "/account", "app.test/account", "//app.test/account", "ftp://app.test/account", "https://"} {
		if _, err := client.CreatePortalSession(context.Background(), uuid.New(), returnURL); err == nil {
			t.Errorf("%q: want it refused", returnURL)
		}
	}
	if len(fake.portals) != 0 {
		t.Fatalf("want no Stripe calls, got %+v", fake.portals)
	}
}

func TestNewStripeNeedsKey(t *testing.T) {
	t.Parallel()
	if _, err := NewStripe(StripeConfig{}); err == nil {
		t.Fatal("want an empty secret key refused")
	}
}

// Stripe sends what checkout needs to Stripe's API, here a local server standing in for it
func TestStripeRequests(t *testing.T) {
	t.Parallel()
	type request struct {
		path, auth, idempotencyKey string
		form                       url.Values
	}
	var mu sync.Mutex
	var requests []request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(body))
		mu.Lock()
		requests = append(requests, request{r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Idempotency-Key"), form})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/customers":
			_, _ = io.WriteString(w, `{"id": "cus_123", "object": "customer"}`)
		case "/v1/checkout/sessions":
			_, _ = io.WriteString(w, `{"id": "cs_123", "object": "checkout.session", "url": "https://checkout.stripe.com/c/pay/cs_123"}`)
		case "/v1/billing_portal/sessions":
			_, _ = io.WriteString(w, `{"id": "bps_123", "object": "billing_portal.session", "url": "https://billing.stripe.com/p/session/bps_123"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	api := must(NewStripe(StripeConfig{SecretKey: "sk_test_fake", URL: server.URL}))(t)
	ctx, payerId := context.Background(), uuid.New()

	if got := must(api.CreateCustomer(ctx, payerId))(t); got != "cus_123" {
		t.Fatalf("customer id: got %q", got)
	}
	payment := Params{Mode: ModePayment, PriceID: "price_once", SuccessURL: "https://app.test/paid", CancelURL: "https://app.test/cart"}
	if got := must(api.CreateCheckoutSession(ctx, "cus_123", payment))(t); got != "https://checkout.stripe.com/c/pay/cs_123" {
		t.Fatalf("session URL: got %q", got)
	}

	if got := must(api.CreatePortalSession(ctx, "cus_123", "https://app.test/account"))(t); got != "https://billing.stripe.com/p/session/bps_123" {
		t.Fatalf("portal URL: got %q", got)
	}

	if len(requests) != 3 {
		t.Fatalf("want 3 requests, got %+v", requests)
	}
	customer, session, portal := requests[0], requests[1], requests[2]
	if portal.path != "/v1/billing_portal/sessions" || portal.form.Get("customer") != "cus_123" ||
		portal.form.Get("return_url") != "https://app.test/account" {
		t.Fatalf("portal request: got %+v", portal)
	}
	// no key of ours: stripe-go makes one per call, which its retries share
	if customer.path != "/v1/customers" || customer.idempotencyKey == "" ||
		customer.form.Get("metadata[payer_id]") != payerId.String() || !strings.Contains(customer.auth, "sk_test_fake") {
		t.Fatalf("customer request: got %+v", customer)
	}
	want := map[string]string{
		"mode": "payment", "customer": "cus_123", "success_url": "https://app.test/paid", "cancel_url": "https://app.test/cart",
		"line_items[0][price]": "price_once", "line_items[0][quantity]": "1",
	}
	if session.path != "/v1/checkout/sessions" {
		t.Fatalf("session request path: got %q", session.path)
	}
	for key, value := range want {
		if got := session.form.Get(key); got != value {
			t.Errorf("session %s: got %q, want %q", key, got, value)
		}
	}
}

// a plan sold per person buys its seats; a metered price is sent without a quantity, which Stripe refuses for one
func TestStripeQuantity(t *testing.T) {
	t.Parallel()
	var form url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		form, _ = url.ParseQuery(string(body))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id": "cs_123", "object": "checkout.session", "url": "https://checkout.stripe.com/c/pay/cs_123"}`)
	}))
	defer server.Close()
	api := must(NewStripe(StripeConfig{SecretKey: "sk_test_fake", URL: server.URL}))(t)

	team := subscription
	team.Seats = 4
	must(api.CreateCheckoutSession(context.Background(), "cus_123", team))(t)
	if got := form.Get("line_items[0][quantity]"); got != "4" {
		t.Fatalf("seats: got quantity %q, want 4", got)
	}

	metered := subscription
	metered.Metered = true
	must(api.CreateCheckoutSession(context.Background(), "cus_123", metered))(t)
	if form.Get("line_items[0][price]") != metered.PriceID || form.Has("line_items[0][quantity]") {
		t.Fatalf("want the price without a quantity, got %v", form)
	}
}

// only Stripe not having the customer is ErrStripeCustomerMissing, for checkout and the portal: a missing price is Stripe's own error
func TestStripeCustomerMissing(t *testing.T) {
	t.Parallel()
	for param, missing := range map[string]bool{"customer": true, "line_items[0][price]": false} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, `{"error": {"type": "invalid_request_error", "code": "resource_missing", "param": %q, "message": "No such thing"}}`, param)
		}))
		defer server.Close()
		api := must(NewStripe(StripeConfig{SecretKey: "sk_test_fake", URL: server.URL}))(t)
		_, err := api.CreateCheckoutSession(context.Background(), "cus_gone", subscription)
		if err == nil || errors.Is(err, ErrStripeCustomerMissing) != missing {
			t.Errorf("checkout, %s missing: got %v, want ErrStripeCustomerMissing %v", param, err, missing)
		}
		_, err = api.CreatePortalSession(context.Background(), "cus_gone", "https://app.test/account")
		if err == nil || errors.Is(err, ErrStripeCustomerMissing) != missing {
			t.Errorf("portal, %s missing: got %v, want ErrStripeCustomerMissing %v", param, err, missing)
		}
	}
}
