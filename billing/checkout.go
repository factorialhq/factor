package billing

import (
	"context"
	"errors"
	"fmt"
	"net/url"

	"github.com/factorialhq/factor/pgtx"
	"github.com/factorialhq/factor/psql"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stripe/stripe-go/v87"
)

// Mode is what a Checkout session sells: a subscription or a one-time payment
type Mode string

const (
	ModeSubscription Mode = "subscription"
	ModePayment      Mode = "payment"
)

/*
ErrStripeCustomerMissing is a checkout or portal session for a stored customer Stripe doesn't have: deleted in Stripe's
dashboard, or made with another account's or mode's key (test, live). Every one for the payer fails with it until their
billing_customers row names a customer Stripe has. Client doesn't make a new one itself: with the wrong key configured
it would overwrite good customers' ids.
*/
var ErrStripeCustomerMissing = errors.New("billing: Stripe doesn't have the stored customer")

// Params is a Checkout session to start: one of PriceID, bought in Mode, sending the person paying back to SuccessURL
// once paid or to CancelURL when they leave, both absolute http or https URLs. All but Seats and Metered are required.
type Params struct {
	Mode       Mode
	PriceID    string
	SuccessURL string
	CancelURL  string
	// Seats is how many of PriceID to buy, for a plan sold per person; 0 is one
	Seats int64
	// Metered is whether PriceID bills by usage (its recurring.usage_type is metered), only in ModeSubscription: the
	// session then names no quantity, which Stripe refuses for such a price
	Metered bool
}

func (p Params) validate() error {
	if p.Mode != ModeSubscription && p.Mode != ModePayment {
		return fmt.Errorf("billing: unknown checkout mode %q", p.Mode)
	}
	if p.PriceID == "" {
		return errors.New("billing: checkout needs a price")
	}
	if !absoluteURL(p.SuccessURL) || !absoluteURL(p.CancelURL) {
		return fmt.Errorf("billing: checkout needs absolute success and cancel URLs, got %q and %q", p.SuccessURL, p.CancelURL)
	}
	if p.Seats < 0 || p.Metered && p.Seats != 0 {
		return fmt.Errorf("billing: checkout can't buy %d seats (metered: %t)", p.Seats, p.Metered)
	}
	if p.Metered && p.Mode != ModeSubscription {
		return errors.New("billing: a metered price is only sold as a subscription")
	}
	return nil
}

// absoluteURL is whether s is an absolute http or https URL with a host, the only kind Stripe sends a user back to
func absoluteURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// StripeAPI is the slice of Stripe's API that Client calls: Stripe (on stripe-go) in an app, a fake in tests
type StripeAPI interface {
	// CreateCustomer makes a Stripe customer for payer payerId and returns its id. Each call makes a new one.
	CreateCustomer(ctx context.Context, payerId uuid.UUID) (string, error)
	// CreateCheckoutSession starts a Checkout session for customer stripeCustomerId and returns the URL to send them to,
	// or ErrStripeCustomerMissing when Stripe has no such customer
	CreateCheckoutSession(ctx context.Context, stripeCustomerId string, params Params) (string, error)
	// CreatePortalSession starts a customer portal session for customer stripeCustomerId, sending them back to returnURL,
	// and returns the URL to send them to, or ErrStripeCustomerMissing when Stripe has no such customer
	CreatePortalSession(ctx context.Context, stripeCustomerId string, returnURL string) (string, error)
	// GetSubscription is subscription stripeSubscriptionId as Stripe has it now, ended ones included
	GetSubscription(ctx context.Context, stripeSubscriptionId string) (*stripe.Subscription, error)
	// SetSeats has subscription stripeSubscriptionId pay for seats of its one item's price from now on, the rest of the
	// period prorated. One that already does is left alone, one with several items is refused, and one that has ended is
	// ErrSubscriptionNotFound.
	SetSeats(ctx context.Context, stripeSubscriptionId string, seats int64) error
}

/*
Client starts Stripe Checkout for a payer, as the Stripe customer it keeps for them in Store (made the first time), and
processes Stripe's webhook events (see processor.go).
Stripe calls run outside any transaction: a slow one never holds a connection or a lock. All fields are required.
*/
type Client struct {
	Pool   *pgxpool.Pool
	Store  Store
	Stripe StripeAPI
}

/*
CreateCheckoutSession starts a Checkout session for payer payerId and returns its URL, which the person paying is sent
to. The session is for the payer's Stripe customer: the stored one, or one made in Stripe and stored now. Two at once
for a payer without one (a double click) both use the first one stored; the other one Stripe made is left unused. No
idempotency key ties the customer to the payer: Stripe replays a key's first response for a day, errors too, so one
failed create would block the payer's checkout for that long.

Each call starts a new session, and doesn't look at what the payer already pays for: some apps sell a payer several
subscriptions. One that sells a single one must check for a live one first, and also turn on Stripe's setting that
limits customers to one subscription, since two open sessions (a double click) can both be paid.

The customer is made without an email: Checkout asks for one and sets it on the customer, and Stripe's receipts use it.
*/
func (c Client) CreateCheckoutSession(ctx context.Context, payerId uuid.UUID, params Params) (string, error) {
	if err := params.validate(); err != nil {
		return "", err
	}
	customerId, err := c.customerFor(ctx, payerId)
	if err != nil {
		return "", err
	}
	return c.Stripe.CreateCheckoutSession(ctx, customerId, params)
}

// customerFor is payer payerId's Stripe customer id, made in Stripe and stored if they have none yet
func (c Client) customerFor(ctx context.Context, payerId uuid.UUID) (string, error) {
	customer, err := pgtx.Run(ctx, c.Pool, false, func(tx pgx.Tx) (Customer, error) {
		return c.Store.CustomerForPayer(txSession{ctx, tx}, payerId)
	})
	if err == nil {
		return customer.StripeCustomerId, nil
	}
	if !errors.Is(err, ErrCustomerNotFound) {
		return "", err
	}
	stripeId, err := c.Stripe.CreateCustomer(ctx, payerId)
	if err != nil {
		return "", err
	}
	// a customer stored since the lookup (another click) wins: CreateCustomer returns it and leaves stripeId unstored
	customer, err = pgtx.Run(ctx, c.Pool, true, func(tx pgx.Tx) (Customer, error) {
		return c.Store.CreateCustomer(txSession{ctx, tx}, payerId, stripeId)
	})
	if err != nil {
		return "", err
	}
	return customer.StripeCustomerId, nil
}

// StripeConfig is how Stripe connects to Stripe's API
type StripeConfig struct {
	// SecretKey is the account's secret API key (sk_...), required. The app reads it from its own config.
	SecretKey string
	// URL overrides Stripe's API URL, for stripe-mock or a test server. Empty is Stripe's.
	URL string
}

// Stripe is StripeAPI on Stripe's API, through stripe-go
type Stripe struct {
	client *stripe.Client
}

var _ StripeAPI = Stripe{}

// NewStripe is Stripe with config's key, refusing an empty one
func NewStripe(config StripeConfig) (Stripe, error) {
	if config.SecretKey == "" {
		return Stripe{}, errors.New("billing: Stripe needs a secret key")
	}
	var options []stripe.ClientOption
	if config.URL != "" {
		options = append(options, stripe.WithBackends(stripe.NewBackendsWithConfig(&stripe.BackendConfig{URL: stripe.String(config.URL)})))
	}
	return Stripe{client: stripe.NewClient(config.SecretKey, options...)}, nil
}

// CreateCustomer makes the customer with the payer's id in its metadata, so Stripe's dashboard leads back to the payer.
// stripe-go's own retries of the request share a key it makes per call, so a retry doesn't make a second customer.
func (s Stripe) CreateCustomer(ctx context.Context, payerId uuid.UUID) (string, error) {
	params := &stripe.CustomerCreateParams{}
	params.AddMetadata("payer_id", payerId.String())
	customer, err := s.client.V1Customers.Create(ctx, params)
	if err != nil {
		return "", err
	}
	return customer.ID, nil
}

// CreateCheckoutSession starts a session buying params.Seats of params.PriceID, or its usage when params.Metered
func (s Stripe) CreateCheckoutSession(ctx context.Context, stripeCustomerId string, params Params) (string, error) {
	item := &stripe.CheckoutSessionCreateLineItemParams{Price: stripe.String(params.PriceID)}
	if !params.Metered {
		item.Quantity = stripe.Int64(max(params.Seats, 1))
	}
	session, err := s.client.V1CheckoutSessions.Create(ctx, &stripe.CheckoutSessionCreateParams{
		Mode:       stripe.String(string(params.Mode)),
		Customer:   stripe.String(stripeCustomerId),
		SuccessURL: stripe.String(params.SuccessURL),
		CancelURL:  stripe.String(params.CancelURL),
		LineItems:  []*stripe.CheckoutSessionCreateLineItemParams{item},
	})
	if err != nil {
		return "", customerMissing(stripeCustomerId, err)
	}
	if session.URL == "" {
		return "", fmt.Errorf("billing: Stripe returned checkout session %s without a URL", session.ID)
	}
	return session.URL, nil
}

// customerMissing is err, wrapped in ErrStripeCustomerMissing when Stripe refused the request for not having customer
// stripeCustomerId
func customerMissing(stripeCustomerId string, err error) error {
	var refusal *stripe.Error
	if errors.As(err, &refusal) && refusal.Code == stripe.ErrorCodeResourceMissing && refusal.Param == "customer" {
		return fmt.Errorf("%w (%s): %w", ErrStripeCustomerMissing, stripeCustomerId, err)
	}
	return err
}

// txSession is a psql.Session on a pgtx transaction
type txSession struct {
	ctx context.Context
	tx  pgx.Tx
}

func (s txSession) Context() context.Context { return s.ctx }
func (s txSession) Querier() psql.Querier    { return s.tx }
