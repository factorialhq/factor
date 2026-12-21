package billing

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/factorialhq/factor/pgtx"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stripe/stripe-go/v87"
)

/*
SetSeats has payer payerId's subscription stripeSubscriptionId (from Store.SubscriptionsForPayer) pay for seats from now
on, at least 1: an org's members. ErrSubscriptionNotFound when the payer has no such subscription, or it has ended. One
with several items (made outside CreateCheckoutSession, which sells one) is refused: nothing says which of them is the
seats.

Stripe prorates the rest of the period. Billed monthly or more often, that goes on the next invoice. Billed less often
(yearly), the next invoice can be a year away, so SetSeats has Stripe invoice the subscription's prorations monthly (its
pending_invoice_item_interval, unless it has one already). Not at once: a team joining over an afternoon would be a
charge for each pass of the job below, and Stripe refuses more than 20 invoices a day for a subscription. An immediate
cancellation never sends the prorations still waiting.

A seat invoice that can't be charged makes the subscription past_due, as a failed renewal does, and so may end a year
already paid for when Stripe's retries run out. An app selling yearly seats should warn its payer before then.

It sets the number rather than adding to it, and does nothing when Stripe already has it, so calling it again is safe.
Don't call it inside a transaction, as it waits on Stripe. The stored Seats follow through Stripe's webhook event.

Call it from a job that compares every org's members with its stored seats, each minute (pkg/server's StartTickJob runs
it on one instance), not as each member joins or leaves. One pass covers many changes, retries what failed, and catches
someone who joined between Checkout starting, which fixes the seats it sells, and the subscription being stored. What
it finds to fix, for an app whose orgs pay for their members (add a price filter when it sells other plans too):

	select c.payer_id, s.stripe_subscription_id, count(*) as seats
	from billing_subscriptions s
	join billing_customers c on c.id = s.customer_id
	join org_members m on m.org_id = c.payer_id
	where s.status in ('active', 'trialing')
	group by c.payer_id, s.id
	having count(*) <> s.seats

It leaves past_due out: Stripe credits a removed seat for the rest of the period even when that was never paid for. The
first pass after the payer pays catches up.

Leave changing quantities off in Stripe's portal settings (its default): a customer could lower their own seats, until
the next pass puts them back.
*/
func (c Client) SetSeats(ctx context.Context, payerId uuid.UUID, stripeSubscriptionId string, seats int64) error {
	if seats < 1 {
		return fmt.Errorf("billing: a subscription pays for at least 1 seat, got %d", seats)
	}
	subscriptions, err := pgtx.Run(ctx, c.Pool, false, func(tx pgx.Tx) ([]Subscription, error) {
		return c.Store.SubscriptionsForPayer(txSession{ctx, tx}, payerId)
	}, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(subscriptions, func(s Subscription) bool {
		return s.StripeSubscriptionId == stripeSubscriptionId && !slices.Contains(terminalStatuses, s.Status)
	}) {
		return ErrSubscriptionNotFound
	}
	return c.Stripe.SetSeats(ctx, stripeSubscriptionId, seats)
}

// GetSubscription retrieves the subscription
func (s Stripe) GetSubscription(ctx context.Context, stripeSubscriptionId string) (*stripe.Subscription, error) {
	return s.client.V1Subscriptions.Retrieve(ctx, stripeSubscriptionId, nil)
}

// overAMonth is whether item's period is longer than a month, so its next invoice is too far off to carry a seat change
func overAMonth(item *stripe.SubscriptionItem) bool {
	return time.Duration(item.CurrentPeriodEnd-item.CurrentPeriodStart)*time.Second > 31*24*time.Hour
}

// SetSeats reads the subscription for its item and sets that item's quantity when it's another number
func (s Stripe) SetSeats(ctx context.Context, stripeSubscriptionId string, seats int64) error {
	subscription, err := s.GetSubscription(ctx, stripeSubscriptionId)
	if err != nil {
		return err
	}
	// it can have ended with its event not processed yet: Stripe refuses to change it, however often it's asked
	if slices.Contains(terminalStatuses, string(subscription.Status)) {
		return ErrSubscriptionNotFound
	}
	if subscription.Items == nil || len(subscription.Items.Data) != 1 {
		return fmt.Errorf("billing: subscription %s doesn't have exactly one item, so its seats can't be set", stripeSubscriptionId)
	}
	item := subscription.Items.Data[0]
	if item.Price != nil && item.Price.Recurring != nil && item.Price.Recurring.UsageType == stripe.PriceRecurringUsageTypeMetered {
		return errors.New("billing: a metered price has no seats")
	}
	if item.Quantity == seats {
		return nil
	}
	params := &stripe.SubscriptionUpdateParams{
		Items:             []*stripe.SubscriptionUpdateItemParams{{ID: stripe.String(item.ID), Quantity: stripe.Int64(seats)}},
		ProrationBehavior: stripe.String("create_prorations"),
	}
	// only when unset: setting it again could put off the invoice it has scheduled
	if overAMonth(item) && subscription.PendingInvoiceItemInterval == nil {
		params.PendingInvoiceItemInterval = &stripe.SubscriptionUpdatePendingInvoiceItemIntervalParams{
			Interval: stripe.String(string(stripe.SubscriptionPendingInvoiceItemIntervalIntervalMonth)),
		}
	}
	_, err = s.client.V1Subscriptions.Update(ctx, stripeSubscriptionId, params)
	return err
}
