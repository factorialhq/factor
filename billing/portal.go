package billing

import (
	"context"
	"fmt"

	"github.com/factorialhq/factor/pgtx"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stripe/stripe-go/v87"
)

/*
CreatePortalSession starts a Stripe customer portal session for payer payerId, where they change plans, update their
card and cancel, and returns its URL, which the person paying is sent to. Stripe sends them back to returnURL (required,
an absolute http or https URL) when they leave. The session is for the payer's stored Stripe customer: one who never
checked out has none, and gets ErrCustomerNotFound, as a portal for a new customer would show nothing to manage. What
they change there reaches billing_subscriptions through Stripe's webhook events, as checkout's do.
*/
func (c Client) CreatePortalSession(ctx context.Context, payerId uuid.UUID, returnURL string) (string, error) {
	if !absoluteURL(returnURL) {
		return "", fmt.Errorf("billing: a portal session needs an absolute return URL, got %q", returnURL)
	}
	customer, err := pgtx.Run(ctx, c.Pool, false, func(tx pgx.Tx) (Customer, error) {
		return c.Store.CustomerForPayer(txSession{ctx, tx}, payerId)
	}, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return "", err
	}
	return c.Stripe.CreatePortalSession(ctx, customer.StripeCustomerId, returnURL)
}

// CreatePortalSession starts a session on the account's default portal configuration, set in Stripe's dashboard: it
// decides what the customer may change there
func (s Stripe) CreatePortalSession(ctx context.Context, stripeCustomerId string, returnURL string) (string, error) {
	session, err := s.client.V1BillingPortalSessions.Create(ctx, &stripe.BillingPortalSessionCreateParams{
		Customer:  stripe.String(stripeCustomerId),
		ReturnURL: stripe.String(returnURL),
	})
	if err != nil {
		return "", customerMissing(stripeCustomerId, err)
	}
	if session.URL == "" {
		return "", fmt.Errorf("billing: Stripe returned portal session %s without a URL", session.ID)
	}
	return session.URL, nil
}
