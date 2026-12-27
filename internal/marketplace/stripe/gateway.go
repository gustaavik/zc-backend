// Package stripe implements marketplace.PaymentGateway with Stripe Connect.
package stripe

import (
	"context"
	"errors"
	"strings"

	stripe "github.com/stripe/stripe-go/v86"
	"github.com/stripe/stripe-go/v86/webhook"

	"zencial/internal/marketplace"
)

type Gateway struct {
	Client        *stripe.Client
	WebhookSecret string
}

var _ marketplace.PaymentGateway = Gateway{}

// CreateAccount makes an Express account in the seller's country that can receive transfers.
func (g Gateway) CreateAccount(ctx context.Context, userID, email, country string) (string, error) {
	params := &stripe.AccountCreateParams{
		Type: stripe.String("express"), Country: stripe.String(country), Email: stripe.String(email),
		Capabilities: &stripe.AccountCreateCapabilitiesParams{Transfers: &stripe.AccountCreateCapabilitiesTransfersParams{Requested: stripe.Bool(true)}},
		Metadata:     map[string]string{"user_id": userID},
	}
	params.SetIdempotencyKey("account-" + userID + "-" + country) // a double click must not open two accounts
	a, err := g.Client.V1Accounts.Create(ctx, params)
	if err != nil {
		return "", err
	}
	return a.ID, nil
}

func (g Gateway) OnboardingURL(ctx context.Context, account, refreshURL, returnURL string) (string, error) {
	link, err := g.Client.V1AccountLinks.Create(ctx, &stripe.AccountLinkCreateParams{
		Account: stripe.String(account), Type: stripe.String("account_onboarding"),
		RefreshURL: stripe.String(refreshURL), ReturnURL: stripe.String(returnURL),
	})
	if err != nil {
		return "", err
	}
	return link.URL, nil
}

func lineItem(name, currency string, amount int64) *stripe.CheckoutSessionCreateLineItemParams {
	return &stripe.CheckoutSessionCreateLineItemParams{
		Quantity: stripe.Int64(1),
		PriceData: &stripe.CheckoutSessionCreateLineItemPriceDataParams{
			Currency: stripe.String(strings.ToLower(currency)), UnitAmount: stripe.Int64(amount),
			ProductData: &stripe.CheckoutSessionCreateLineItemPriceDataProductDataParams{Name: stripe.String(name)},
		},
	}
}

func (g Gateway) Checkout(ctx context.Context, c marketplace.Checkout) (string, string, error) {
	s, err := g.Client.V1CheckoutSessions.Create(ctx, &stripe.CheckoutSessionCreateParams{
		Mode:              stripe.String("payment"),
		ClientReferenceID: stripe.String(c.OrderID),
		ExpiresAt:         stripe.Int64(c.ExpiresAt.Unix()),
		SuccessURL:        stripe.String(c.SuccessURL),
		CancelURL:         stripe.String(c.CancelURL),
		LineItems: []*stripe.CheckoutSessionCreateLineItemParams{
			lineItem(c.Title, c.Currency, c.Amount), lineItem("Fragt / Shipping", c.Currency, c.Shipping),
		},
		PaymentIntentData: &stripe.CheckoutSessionCreatePaymentIntentDataParams{
			TransferGroup: stripe.String(c.OrderID), Metadata: map[string]string{"order_id": c.OrderID},
		},
	})
	if err != nil {
		return "", "", err
	}
	return s.ID, s.URL, nil
}

func (g Gateway) Transfer(ctx context.Context, t marketplace.Transfer) (string, error) {
	pi, err := g.Client.V1PaymentIntents.Retrieve(ctx, t.PaymentIntent, nil)
	if err != nil {
		return "", err
	}
	params := &stripe.TransferCreateParams{
		Amount: stripe.Int64(t.Amount), Currency: stripe.String(strings.ToLower(t.Currency)),
		Destination: stripe.String(t.Destination), TransferGroup: stripe.String(t.OrderID),
	}
	if pi.LatestCharge != nil {
		params.SourceTransaction = stripe.String(pi.LatestCharge.ID) // lets the transfer use funds still pending
	}
	params.SetIdempotencyKey("release-" + t.OrderID)
	tr, err := g.Client.V1Transfers.Create(ctx, params)
	if err != nil {
		return "", err
	}
	return tr.ID, nil
}

func (g Gateway) Refund(ctx context.Context, orderID, paymentIntent string) error {
	params := &stripe.RefundCreateParams{PaymentIntent: stripe.String(paymentIntent)}
	params.SetIdempotencyKey("refund-" + orderID)
	_, err := g.Client.V1Refunds.Create(ctx, params)
	return err
}

// ParseEvent checks the signature (and that the event matches this library's API version) and decodes what we use.
func (g Gateway) ParseEvent(payload []byte, signature string) (marketplace.PaymentEvent, error) {
	if g.WebhookSecret == "" { // an empty key would let anyone sign
		return marketplace.PaymentEvent{}, errors.New("STRIPE_WEBHOOK_SECRET is not set")
	}
	ev, err := webhook.ConstructEvent(payload, signature, g.WebhookSecret)
	if err != nil {
		return marketplace.PaymentEvent{}, err
	}
	out := marketplace.PaymentEvent{ID: ev.ID}
	switch ev.Type {
	case "checkout.session.completed", "checkout.session.expired",
		// Some payment methods only pay, or fail to, after the checkout is completed.
		"checkout.session.async_payment_succeeded", "checkout.session.async_payment_failed":
		var s stripe.CheckoutSession
		if err := s.UnmarshalJSON(ev.Data.Raw); err != nil {
			return out, err
		}
		if s.Mode == stripe.CheckoutSessionModeSubscription {
			break // a membership, handled by its own webhook
		}
		out.Type, out.OrderID = marketplace.EventCheckoutExpired, s.ClientReferenceID
		if ev.Type == "checkout.session.completed" || ev.Type == "checkout.session.async_payment_succeeded" {
			out.Type, out.Paid = marketplace.EventCheckoutCompleted, s.PaymentStatus == stripe.CheckoutSessionPaymentStatusPaid
		}
		if s.PaymentIntent != nil {
			out.PaymentIntent = s.PaymentIntent.ID
		}
	case "account.updated":
		var a stripe.Account
		if err := a.UnmarshalJSON(ev.Data.Raw); err != nil {
			return out, err
		}
		out.Type, out.Account, out.PayoutsEnabled = marketplace.EventAccountUpdated, a.ID, a.PayoutsEnabled
	case "charge.refunded":
		var c stripe.Charge
		if err := c.UnmarshalJSON(ev.Data.Raw); err != nil {
			return out, err
		}
		if c.PaymentIntent != nil && c.Refunded {
			out.Type, out.PaymentIntent = marketplace.EventRefunded, c.PaymentIntent.ID
		}
	case "charge.dispute.created", "charge.dispute.closed":
		var d stripe.Dispute
		if err := d.UnmarshalJSON(ev.Data.Raw); err != nil {
			return out, err
		}
		if d.PaymentIntent == nil {
			break
		}
		out.Type, out.PaymentIntent = marketplace.EventDisputeOpened, d.PaymentIntent.ID
		if ev.Type == "charge.dispute.closed" {
			out.Type = marketplace.EventDisputeClosed
			if d.Status == stripe.DisputeStatusLost {
				out.Type = marketplace.EventDisputeLost
			}
		}
	}
	return out, nil
}
