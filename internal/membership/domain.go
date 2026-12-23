// Package membership sells the supporter membership: a Stripe subscription that gives a badge.
package membership

import (
	"context"
	"errors"
	"time"
)

// Prices in øre, VAT included. Changing one only affects new members: a running subscription keeps its price.
var Prices = map[string]int64{"month": 29_00, "year": 290_00}

const Currency = "DKK"

const (
	// renewalGrace keeps the badge while a renewal's webhook is on its way; Stripe retries for three days.
	renewalGrace = 3 * 24 * time.Hour
	// withdrawWindow is the legal 14 days plus five, because a deadline on a weekend or holiday moves to the next
	// working day and Easter is the longest such stretch.
	withdrawWindow = 19 * 24 * time.Hour
)

// ErrBadSignature means a webhook didn't come from Stripe.
var ErrBadSignature = errors.New("bad webhook signature")

// Subscription is Stripe's state. The zero value means the user never had one.
type Subscription struct {
	ID, Status, Interval string
	StartedAt, PeriodEnd time.Time
	Cancels              bool
}

// Live is true until the subscription has ended, also while a payment is failing.
func (s Subscription) Live() bool { return s.ID != "" && s.Status != "canceled" }

// Withdrawable is true while the buyer can regret the purchase and get everything back.
func (s Subscription) Withdrawable(now time.Time) bool {
	return s.Live() && now.Before(s.StartedAt.Add(withdrawWindow))
}

// SupporterUntil is when the badge runs out; nil when it isn't paid for. (While a payment fails, Stripe has already
// moved PeriodEnd to the unpaid period.)
func (s Subscription) SupporterUntil() *time.Time {
	if s.Status != "active" && s.Status != "trialing" {
		return nil
	}
	t := s.PeriodEnd.Add(renewalGrace)
	return &t
}

type Member struct {
	UserID, Email, Locale string
	CustomerID            string // empty until the first checkout
	Subscription          Subscription
	JoinedCommunity       bool // this refresh added them to the supporters' community
}

type Checkout struct {
	Customer, Interval, Locale string
	Amount                     int64
	SuccessURL, CancelURL      string
}

type Repository interface {
	Member(ctx context.Context, userID string) (Member, error)
	// UserOf finds whose customer it is; core.ErrNotFound when it isn't one of ours.
	UserOf(ctx context.Context, customer string) (string, error)
	// SetCustomer links a new customer, unless the user already has one, and returns the linked one.
	SetCustomer(ctx context.Context, userID, customer string) (string, error)
	// Refresh stores what fetch returns for the user's customer, one refresh at a time so an old answer can't
	// overwrite a newer one. started is true the first time a subscription is stored. A new subscription adds the user
	// to the supporters' community and an ended one removes them; in between they come and go as they like.
	Refresh(ctx context.Context, userID string, fetch func(customer string) (Subscription, error)) (m Member, started bool, err error)
}

type Gateway interface {
	CreateCustomer(ctx context.Context, userID, email, locale string) (string, error)
	// Checkout opens a payment page and closes the customer's earlier ones, so nobody pays twice.
	Checkout(ctx context.Context, c Checkout) (url string, err error)
	PortalURL(ctx context.Context, customer, locale, returnURL string) (string, error)
	Subscription(ctx context.Context, customer string) (Subscription, error)
	// Withdraw refunds every payment since the given time and ends the customer's subscriptions. Safe to repeat.
	Withdraw(ctx context.Context, customer string, since time.Time) error
	// DeleteCustomer also ends their subscriptions at once.
	DeleteCustomer(ctx context.Context, customer string) error
	// ParseEvent checks the signature and returns the customer the event is about, if any.
	ParseEvent(payload []byte, signature string) (customer string, err error)
}

type Mailer interface {
	Send(to, subject, body string) error
}
