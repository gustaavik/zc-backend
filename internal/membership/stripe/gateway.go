// Package stripe implements membership.Gateway with Stripe Billing.
package stripe

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	stripe "github.com/stripe/stripe-go/v86"
	"github.com/stripe/stripe-go/v86/webhook"

	"zencial/internal/membership"
)

type Gateway struct {
	Client        *stripe.Client
	WebhookSecret string
	TaxRate       string // optional Stripe tax rate id, so receipts show the VAT
}

var _ membership.Gateway = Gateway{}

func (g Gateway) CreateCustomer(ctx context.Context, userID, email, locale string) (string, error) {
	params := &stripe.CustomerCreateParams{Email: stripe.String(email), PreferredLocales: []*string{stripe.String(locale)},
		Metadata: map[string]string{"user_id": userID}}
	params.SetIdempotencyKey("member-" + userID + "-" + locale)
	c, err := g.Client.V1Customers.Create(ctx, params)
	if err != nil {
		return "", err
	}
	return c.ID, nil
}

func (g Gateway) Checkout(ctx context.Context, c membership.Checkout) (string, error) {
	open := &stripe.CheckoutSessionListParams{Customer: stripe.String(c.Customer), Status: stripe.String("open")}
	for s, err := range g.Client.V1CheckoutSessions.List(ctx, open).All(ctx) {
		if err != nil {
			return "", err
		}
		if _, err := g.Client.V1CheckoutSessions.Expire(ctx, s.ID, nil); err != nil {
			return "", err // perhaps just paid: better to stop than sell a second one
		}
	}
	name := "Zencial støttemedlemskab"
	if c.Locale == "en" {
		name = "Zencial supporter membership"
	}
	item := &stripe.CheckoutSessionCreateLineItemParams{
		Quantity: stripe.Int64(1),
		PriceData: &stripe.CheckoutSessionCreateLineItemPriceDataParams{
			Currency: stripe.String(strings.ToLower(membership.Currency)), UnitAmount: stripe.Int64(c.Amount),
			Recurring:   &stripe.CheckoutSessionCreateLineItemPriceDataRecurringParams{Interval: stripe.String(c.Interval)},
			ProductData: &stripe.CheckoutSessionCreateLineItemPriceDataProductDataParams{Name: stripe.String(name)},
		},
	}
	if g.TaxRate != "" {
		item.TaxRates = []*string{stripe.String(g.TaxRate)}
	}
	s, err := g.Client.V1CheckoutSessions.Create(ctx, &stripe.CheckoutSessionCreateParams{
		Mode: stripe.String("subscription"), Customer: stripe.String(c.Customer), Locale: stripe.String(c.Locale),
		SuccessURL: stripe.String(c.SuccessURL), CancelURL: stripe.String(c.CancelURL),
		LineItems: []*stripe.CheckoutSessionCreateLineItemParams{item},
	})
	if err != nil {
		return "", err
	}
	return s.URL, nil
}

func (g Gateway) PortalURL(ctx context.Context, customer, locale, returnURL string) (string, error) {
	s, err := g.Client.V1BillingPortalSessions.Create(ctx, &stripe.BillingPortalSessionCreateParams{
		Customer: stripe.String(customer), Locale: stripe.String(locale), ReturnURL: stripe.String(returnURL)})
	if err != nil {
		return "", err
	}
	return s.URL, nil
}

// Subscription is the customer's live subscription, or else their latest one.
func (g Gateway) Subscription(ctx context.Context, customer string) (out membership.Subscription, err error) {
	params := &stripe.SubscriptionListParams{Customer: stripe.String(customer), Status: stripe.String("all")}
	for s, err := range g.Client.V1Subscriptions.List(ctx, params).All(ctx) { // newest first
		if err != nil {
			return membership.Subscription{}, err
		}
		if s.Status == stripe.SubscriptionStatusIncomplete || s.Status == stripe.SubscriptionStatusIncompleteExpired {
			continue // the first payment never went through
		}
		if m := subscriptionOf(s); m.Live() {
			return m, nil
		} else if out.ID == "" {
			out = m
		}
	}
	return out, nil
}

func subscriptionOf(s *stripe.Subscription) membership.Subscription {
	m := membership.Subscription{ID: s.ID, Status: string(s.Status), StartedAt: time.Unix(s.StartDate, 0),
		Cancels: s.CancelAtPeriodEnd || s.CancelAt != 0}
	if s.Items != nil && len(s.Items.Data) > 0 {
		i := s.Items.Data[0]
		m.PeriodEnd = time.Unix(i.CurrentPeriodEnd, 0)
		if i.Price != nil && i.Price.Recurring != nil {
			m.Interval = string(i.Price.Recurring.Interval)
		}
	}
	return m
}

func (g Gateway) Withdraw(ctx context.Context, customer string, since time.Time) error {
	// Refund first: if something fails halfway the subscription is still live, so the user can try again.
	charges := &stripe.ChargeListParams{Customer: stripe.String(customer), CreatedRange: &stripe.RangeQueryParams{GreaterThanOrEqual: since.Unix()}}
	for c, err := range g.Client.V1Charges.List(ctx, charges).All(ctx) {
		if err != nil {
			return err
		}
		if !c.Paid || c.Refunded {
			continue
		}
		params := &stripe.RefundCreateParams{Charge: stripe.String(c.ID)}
		params.SetIdempotencyKey("withdraw-" + c.ID)
		if _, err := g.Client.V1Refunds.Create(ctx, params); err != nil {
			return err
		}
	}
	for s, err := range g.Client.V1Subscriptions.List(ctx, &stripe.SubscriptionListParams{Customer: stripe.String(customer)}).All(ctx) {
		if err != nil {
			return err
		}
		if _, err := g.Client.V1Subscriptions.Cancel(ctx, s.ID, nil); err != nil {
			return err
		}
	}
	return nil
}

func (g Gateway) DeleteCustomer(ctx context.Context, customer string) error {
	_, err := g.Client.V1Customers.Delete(ctx, customer, nil)
	var se *stripe.Error
	if errors.As(err, &se) && se.Code == stripe.ErrorCodeResourceMissing {
		return nil // deleted by an earlier attempt
	}
	return err
}

func (g Gateway) ParseEvent(payload []byte, signature string) (string, error) {
	// Any API version will do: only the customer id is read, and `stripe listen` sends the account's newest.
	ev, err := webhook.ConstructEventWithOptions(payload, signature, g.WebhookSecret, webhook.ConstructEventOptions{IgnoreAPIVersionMismatch: true})
	if err != nil {
		return "", err
	}
	var object struct {
		Customer *stripe.Customer `json:"customer"` // an id, or null
	}
	if err := json.Unmarshal(ev.Data.Raw, &object); err != nil || object.Customer == nil {
		return "", nil // not an event about a customer
	}
	return object.Customer.ID, nil
}
