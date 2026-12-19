package billing

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/factorialhq/factor/pgtx"
	"github.com/factorialhq/factor/psql"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// subscribed stores a subscription in status for user userId's customer (made the first time), in a transaction of its
// own
func subscribed(t *testing.T, userId uuid.UUID, status string) {
	t.Helper()
	subscribedTo(t, userId, status, "price_monthly")
}

func subscribedTo(t *testing.T, userId uuid.UUID, status string, priceId string) {
	t.Helper()
	ctx := context.Background()
	customer := committedCustomer(t, userId, "cus_gate_"+userId.String())
	_, err := pgtx.Run(ctx, testPool, true, func(tx pgx.Tx) (Subscription, error) {
		return Postgres{}.UpsertSubscription(txSession{ctx, tx}, SubscriptionUpsert{CustomerId: customer.Id,
			StripeSubscriptionId: "sub_gate_" + uuid.NewString(), Status: status, StripePriceId: priceId,
			CurrentPeriodEnd: time.Now().AddDate(0, 1, 0), StripeUpdatedAt: time.Now().Truncate(time.Second)})
	})
	if err != nil {
		t.Fatal(err)
	}
}

// gateResult is what a request through a gate got: through to the handler, or denied and why
type gateResult struct {
	through bool
	denial  Denial
	status  int
}

// serve sends a request as user userId (none when uuid.Nil) through gate
func serve(gate Gate, userId uuid.UUID) gateResult {
	var result gateResult
	if gate.UserId == nil {
		gate.UserId = func(*http.Request) (uuid.UUID, bool, error) { return userId, userId != uuid.Nil, nil }
	}
	gate.Denied = func(w http.ResponseWriter, _ *http.Request, why Denial) {
		result.denial = why
		w.WriteHeader(http.StatusPaymentRequired)
	}
	handler := gate.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		result.through = true
	}))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/paid", nil))
	result.status = recorder.Code
	return result
}

// a user gets through with a subscription in an access status, and is denied with none, or none in one
func TestGateStatuses(t *testing.T) {
	t.Parallel()
	if testPool == nil {
		t.Skip("DATABASE_URL isn't set")
	}
	gate := Gate{Pool: testPool, Store: Postgres{}}
	through := gateResult{through: true, status: http.StatusOK}
	noSubscription := gateResult{denial: DeniedNoSubscription, status: http.StatusPaymentRequired}

	for status, want := range map[string]gateResult{
		"active": through, "trialing": through, "past_due": through,
		"incomplete": noSubscription, "incomplete_expired": noSubscription, "unpaid": noSubscription,
		"paused": noSubscription, "canceled": noSubscription,
	} {
		userId := committedUser(t)
		subscribed(t, userId, status)
		if got := serve(gate, userId); got != want {
			t.Errorf("%s: got %+v, want %+v", status, got, want)
		}
	}

	// one subscription in an access status is enough
	both := committedUser(t)
	subscribed(t, both, "canceled")
	subscribed(t, both, "active")
	if got := serve(gate, both); got != through {
		t.Errorf("canceled and active: got %+v, want through", got)
	}

	if got := serve(gate, committedUser(t)); got != noSubscription {
		t.Errorf("no customer: got %+v, want %+v", got, noSubscription)
	}
	if got, want := serve(gate, uuid.Nil), (gateResult{denial: DeniedNoUser, status: http.StatusPaymentRequired}); got != want {
		t.Errorf("no user: got %+v, want %+v", got, want)
	}
}

// Access.Statuses replaces the default set
func TestGateAccessStatuses(t *testing.T) {
	t.Parallel()
	if testPool == nil {
		t.Skip("DATABASE_URL isn't set")
	}
	gate := Gate{Pool: testPool, Store: Postgres{}, Access: Access{Statuses: []string{"active"}}}
	pastDue, active := committedUser(t), committedUser(t)
	subscribed(t, pastDue, "past_due")
	subscribed(t, active, "active")
	if got := serve(gate, pastDue); got.through || got.denial != DeniedNoSubscription {
		t.Errorf("past_due with only active granting: got %+v, want denied", got)
	}
	if got := serve(gate, active); !got.through {
		t.Errorf("active: got %+v, want through", got)
	}
}

// with PriceIds, only a subscription to one of them opens the gate, and it must be in an access status itself
func TestGatePriceIds(t *testing.T) {
	t.Parallel()
	if testPool == nil {
		t.Skip("DATABASE_URL isn't set")
	}
	pro := Gate{Pool: testPool, Store: Postgres{}, Access: Access{PriceIds: []string{"price_pro", "price_pro_old"}}}
	addOn, proOld, lapsed := committedUser(t), committedUser(t), committedUser(t)
	subscribedTo(t, addOn, "active", "price_addon")
	subscribedTo(t, proOld, "active", "price_addon")
	subscribedTo(t, proOld, "active", "price_pro_old")
	subscribedTo(t, lapsed, "canceled", "price_pro")
	subscribedTo(t, lapsed, "active", "price_addon")
	for what, c := range map[string]struct {
		userId uuid.UUID
		want   bool
	}{"add-on only": {addOn, false}, "an older pro price": {proOld, true}, "pro canceled, add-on active": {lapsed, false}} {
		if got := serve(pro, c.userId); got.through != c.want {
			t.Errorf("%s: got %+v, want through %v", what, got, c.want)
		}
	}
	// a list that came out empty (missing config) opens nothing
	if got := serve(Gate{Pool: testPool, Store: Postgres{}, Access: Access{PriceIds: []string{}}}, proOld); got.through {
		t.Errorf("no prices listed: got %+v, want denied", got)
	}
}

// HasAccess decides as Gate does, in a transaction the caller holds
func TestHasAccess(t *testing.T) {
	t.Parallel()
	if testPool == nil {
		t.Skip("DATABASE_URL isn't set")
	}
	ctx := context.Background()
	pastDue, none := committedUser(t), committedUser(t)
	subscribed(t, pastDue, "past_due")
	_, err := pgtx.Run(ctx, testPool, false, func(tx pgx.Tx) (struct{}, error) {
		session := txSession{ctx, tx}
		for _, c := range []struct {
			userId uuid.UUID
			access Access
			want   bool
		}{{pastDue, Access{}, true}, {pastDue, Access{Statuses: []string{"active"}}, false}, {none, Access{}, false}} {
			got, err := HasAccess(session, Postgres{}, c.userId, c.access)
			if err != nil {
				return struct{}{}, err
			}
			if got != c.want {
				t.Errorf("%v with %v: got %v, want %v", c.userId, c.access, got, c.want)
			}
		}
		return struct{}{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// failingStore is Postgres whose subscription read fails
type failingStore struct {
	Postgres
	err error
}

func (f failingStore) SubscriptionsForUser(psql.Session, uuid.UUID) ([]Subscription, error) {
	return nil, f.err
}

// a failed read answers through Error, or 500 without one, and never lets the request through or denies it
func TestGateError(t *testing.T) {
	t.Parallel()
	if testPool == nil {
		t.Skip("DATABASE_URL isn't set")
	}
	broken := errors.New("database is down")
	gate := Gate{Pool: testPool, Store: failingStore{err: broken}}
	if got := serve(gate, uuid.New()); got.through || got.denial != "" || got.status != http.StatusInternalServerError {
		t.Errorf("without Error: got %+v, want a 500", got)
	}

	var reported error
	gate.Error = func(w http.ResponseWriter, _ *http.Request, err error) {
		reported = err
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	if got := serve(gate, uuid.New()); got.through || got.denial != "" || got.status != http.StatusServiceUnavailable || !errors.Is(reported, broken) {
		t.Errorf("with Error: got %+v and %v", got, reported)
	}

	// a user lookup that failed is an error too, not someone logged out
	noUser := errors.New("session lookup failed")
	gate.UserId = func(*http.Request) (uuid.UUID, bool, error) { return uuid.Nil, false, noUser }
	if got := serve(gate, uuid.Nil); got.through || got.denial != "" || got.status != http.StatusServiceUnavailable || !errors.Is(reported, noUser) {
		t.Errorf("user lookup failing: got %+v and %v", got, reported)
	}
}

// a gate missing a required field fails when it's built, not on a request
func TestGateNeedsHooks(t *testing.T) {
	t.Parallel()
	defer func() {
		if recover() == nil {
			t.Fatal("want a gate without Pool, UserId and Denied to panic")
		}
	}()
	Gate{Store: Postgres{}}.Middleware(http.NotFoundHandler())
}
