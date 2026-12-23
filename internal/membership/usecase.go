package membership

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"zencial/internal/core"
)

type Service struct {
	Repo             Repository
	Gateway          Gateway
	Mail             Mailer
	BaseURL, Contact string
}

func (s *Service) page() string { return s.BaseURL + "/membership" }

func (s *Service) Member(ctx context.Context, userID string) (Member, error) {
	return s.Repo.Member(ctx, userID)
}

// Checkout returns the Stripe page where the user pays for a new membership.
func (s *Service) Checkout(ctx context.Context, userID, interval string) (string, error) {
	amount, ok := Prices[interval]
	if !ok {
		return "", core.Invalid("membership_interval")
	}
	m, err := s.Repo.Member(ctx, userID)
	if err != nil {
		return "", err
	}
	if m.CustomerID == "" {
		id, err := s.Gateway.CreateCustomer(ctx, m.UserID, m.Email, m.Locale)
		if err != nil {
			return "", err
		}
		if m.CustomerID, err = s.Repo.SetCustomer(ctx, userID, id); err != nil {
			return "", err
		}
	} else if m, err = s.Sync(ctx, userID); err != nil { // ask Stripe: our copy may be behind
		return "", err
	}
	if m.Subscription.Live() {
		return "", core.Conflict("already_member")
	}
	return s.Gateway.Checkout(ctx, Checkout{Customer: m.CustomerID, Interval: interval, Locale: m.Locale, Amount: amount,
		SuccessURL: s.page() + "?paid=1", CancelURL: s.page()})
}

// Portal returns the Stripe page for changing card, seeing receipts and cancelling.
func (s *Service) Portal(ctx context.Context, userID string) (string, error) {
	m, err := s.Repo.Member(ctx, userID)
	if err != nil {
		return "", err
	}
	if m.CustomerID == "" {
		return "", core.ErrNotFound
	}
	return s.Gateway.PortalURL(ctx, m.CustomerID, m.Locale, s.page())
}

// Sync copies the subscription from Stripe and welcomes a new member.
func (s *Service) Sync(ctx context.Context, userID string) (Member, error) {
	m, started, err := s.Repo.Refresh(ctx, userID, func(customer string) (Subscription, error) {
		return s.Gateway.Subscription(ctx, customer)
	})
	if errors.Is(err, core.ErrNotFound) { // never been to checkout
		return s.Repo.Member(ctx, userID)
	}
	if err != nil {
		return Member{}, err
	}
	if started && m.Subscription.Live() {
		s.send(m, s.welcome(m))
	}
	return m, nil
}

// Withdraw is the legal right to regret: all money back and the membership ends now.
func (s *Service) Withdraw(ctx context.Context, userID string) (Member, error) {
	m, err := s.Sync(ctx, userID)
	if err != nil {
		return Member{}, err
	}
	now := time.Now()
	if !m.Subscription.Withdrawable(now) {
		return Member{}, core.Conflict("withdraw_expired")
	}
	ctx = context.WithoutCancel(ctx) // finish even if they close the page
	if err := s.Gateway.Withdraw(ctx, m.CustomerID, now.Add(-withdrawWindow)); err != nil {
		return Member{}, err
	}
	s.send(m, s.withdrawn(m, now))
	return s.Sync(ctx, userID)
}

// Close ends the membership before the account is erased, or they'd keep paying.
func (s *Service) Close(ctx context.Context, userID string) error {
	m, err := s.Repo.Member(ctx, userID)
	if err != nil || m.CustomerID == "" {
		return err
	}
	return s.Gateway.DeleteCustomer(ctx, m.CustomerID)
}

// HandleWebhook refreshes whoever the event is about. The event's own data isn't used, so order and repeats don't matter.
func (s *Service) HandleWebhook(ctx context.Context, payload []byte, signature string) error {
	customer, err := s.Gateway.ParseEvent(payload, signature)
	if err != nil {
		return ErrBadSignature
	}
	if customer == "" {
		return nil
	}
	user, err := s.Repo.UserOf(ctx, customer)
	if errors.Is(err, core.ErrNotFound) {
		return nil // the account is deleted
	}
	if err != nil {
		return err
	}
	_, err = s.Sync(ctx, user)
	return err
}

func (s *Service) send(m Member, l letter) {
	if err := s.Mail.Send(m.Email, l.subject, l.body); err != nil {
		slog.Error("membership email failed", "user", m.UserID, "err", err)
	}
}
