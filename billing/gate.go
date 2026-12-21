package billing

import (
	"context"
	"net/http"
	"slices"

	"github.com/factorialhq/factor/pgtx"
	"github.com/factorialhq/factor/psql"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

/*
DefaultAccessStatuses are the Stripe subscription statuses Gate lets through when it's given none:
  - active: paid up.
  - trialing: in a trial Stripe granted.
  - past_due: a payment failed and Stripe is retrying it, so access doesn't end at the first declined card. It ends when
    Stripe moves the subscription on after its last retry, which it does only when the Stripe account's failed-payment
    setting says so. Set it to mark the subscription unpaid: paying the invoice later makes it active again. Cancelling
    is final, which a declined seat change (see Client.SetSeats) would make the end of a year already paid for. Leaving
    it past_due, the setting's other choice, lets a payer who never pays through for good.

Not: incomplete (the first payment hasn't gone through), incomplete_expired, unpaid, paused (a trial that ended without
a payment method) and canceled. A subscription set to cancel at its period end stays active until then, and Stripe
cancels it at that end, so Gate goes by the status and doesn't look at dates. That holds as long as Stripe's events get
applied: one ending a subscription that never is (its billing_events row FAILED or stuck RECEIVED, or the webhook
endpoint disabled) leaves the access it should have ended, and one starting it keeps a paying payer out, so an app
alerts on events not applied (see Register).
*/
var DefaultAccessStatuses = []string{"active", "trialing", "past_due"}

// Denial is why Gate refused a request
type Denial string

const (
	// DeniedNoPayer is a request PayerId found no payer for: not logged in, or in no org when orgs pay
	DeniedNoPayer Denial = "NO_PAYER"
	// DeniedNoSubscription is a payer without a subscription that grants access
	DeniedNoSubscription Denial = "NO_SUBSCRIPTION"
)

// Access is what subscription grants access: one in Statuses, to a price in PriceIds
type Access struct {
	// Statuses are the Stripe statuses that grant access; nil is DefaultAccessStatuses
	Statuses []string
	// PriceIds are the Stripe prices that do, matched against the subscription's first item; nil is any price, only right
	// for an app where every subscription buys the same access. One selling several plans or add-ons lists those that
	// open the route, old prices with subscribers still on them included.
	PriceIds []string
}

func (a Access) grants(s Subscription) bool {
	statuses := a.Statuses
	if statuses == nil {
		statuses = DefaultAccessStatuses
	}
	return slices.Contains(statuses, s.Status) && (a.PriceIds == nil || slices.Contains(a.PriceIds, s.StripePriceId))
}

/*
Gate is middleware that lets a request through only when its payer has a subscription that grants Access, as
billing_subscriptions has it: the webhook events Stripe sent, never a Stripe call. It reads in a read-only transaction
of its own and releases the connection before the next handler runs, so it goes before an app's read and write
middlewares (pkg/web's), which open theirs: wrap the route's handler, or add Middleware to a router group. Pool, Store,
PayerId and Denied are required.

Gate costs its own connection and its own payer lookup in PayerId. A route under pkg/web's Reads or Writes can gate in
their Authorize instead, with HasAccess on the session and payer it already has, in the transaction the read already
holds.

Checkout's SuccessURL must be a page Gate doesn't cover: Stripe sends the user there before its webhook events have
stored the subscription, so a gated page would deny them. That page waits for the subscription to appear (polling
Allows, say) and then sends them on.
*/
type Gate struct {
	Pool  *pgxpool.Pool
	Store Store
	// PayerId is who pays for the request: its user, or the org it works in. False when it has none (not logged in). It
	// runs before Gate's transaction, so one that looks the payer up in the database holds its connection only while it
	// runs. A lookup that failed returns its error, for Error to answer: false would treat someone logged in as if they
	// weren't.
	PayerId func(r *http.Request) (uuid.UUID, bool, error)
	// Access is what subscription opens the gate; the zero value is any in DefaultAccessStatuses, whatever its price
	Access Access
	// Denied answers a request Gate refused, and why: a redirect to login for DeniedNoPayer, or to the app's plans for
	// DeniedNoSubscription, say
	Denied func(w http.ResponseWriter, r *http.Request, why Denial)
	// Error answers a request whose payer or subscriptions couldn't be read; nil answers 500
	Error func(w http.ResponseWriter, r *http.Request, err error)
}

// Middleware wraps next in the gate, for a router's Use or around one handler. It panics when a required field is
// missing, so a misconfigured gate fails when routes are built, not on a request.
func (g Gate) Middleware(next http.Handler) http.Handler {
	if g.Pool == nil || g.Store == nil || g.PayerId == nil || g.Denied == nil {
		panic("billing: Gate needs a Pool, a Store, PayerId and Denied")
	}
	failed := func(w http.ResponseWriter, r *http.Request, err error) {
		if g.Error != nil {
			g.Error(w, r, err)
			return
		}
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		payerId, ok, err := g.PayerId(r)
		if err != nil {
			failed(w, r, err)
			return
		}
		if !ok {
			g.Denied(w, r, DeniedNoPayer)
			return
		}
		allowed, err := g.Allows(r.Context(), payerId)
		if err != nil {
			failed(w, r, err)
			return
		}
		if !allowed {
			g.Denied(w, r, DeniedNoSubscription)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Allows is whether payer payerId has a subscription that opens the gate, read in a read-only transaction of its own
func (g Gate) Allows(ctx context.Context, payerId uuid.UUID) (bool, error) {
	return pgtx.Run(ctx, g.Pool, false, func(tx pgx.Tx) (bool, error) {
		return HasAccess(txSession{ctx, tx}, g.Store, payerId, g.Access)
	}, pgx.TxOptions{AccessMode: pgx.ReadOnly})
}

/*
HasAccess is whether payer payerId has a subscription that grants access, read from store in session's transaction:
Gate's decision, for an app that gates inside a transaction it already holds, as in pkg/web's Authorize, rather than
with Gate's own.
*/
func HasAccess(session psql.Session, store Store, payerId uuid.UUID, access Access) (bool, error) {
	subscriptions, err := store.SubscriptionsForPayer(session, payerId)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(subscriptions, access.grants), nil
}
