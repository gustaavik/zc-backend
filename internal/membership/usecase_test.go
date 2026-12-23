package membership

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"zencial/internal/core"
)

type fakeRepo struct{ m Member }

func (f *fakeRepo) Member(context.Context, string) (Member, error) { return f.m, nil }
func (f *fakeRepo) UserOf(_ context.Context, c string) (string, error) {
	if c != f.m.CustomerID {
		return "", core.ErrNotFound
	}
	return f.m.UserID, nil
}
func (f *fakeRepo) SetCustomer(_ context.Context, _, c string) (string, error) {
	f.m.CustomerID = c
	return c, nil
}
func (f *fakeRepo) Refresh(_ context.Context, _ string, fetch func(string) (Subscription, error)) (Member, bool, error) {
	if f.m.CustomerID == "" {
		return Member{}, false, core.ErrNotFound
	}
	sub, err := fetch(f.m.CustomerID)
	started := sub.ID != f.m.Subscription.ID
	f.m.Subscription, f.m.JoinedCommunity = sub, started
	return f.m, started, err
}

type fakeGateway struct {
	Gateway
	sub       Subscription
	checkouts []Checkout
	withdrawn int
	deleted   string
}

func (g *fakeGateway) CreateCustomer(context.Context, string, string, string) (string, error) {
	return "cus_1", nil
}
func (g *fakeGateway) Checkout(_ context.Context, c Checkout) (string, error) {
	g.checkouts = append(g.checkouts, c)
	return "https://pay", nil
}
func (g *fakeGateway) Subscription(context.Context, string) (Subscription, error) { return g.sub, nil }
func (g *fakeGateway) Withdraw(context.Context, string, time.Time) error {
	g.withdrawn++
	g.sub.Status = "canceled"
	return nil
}
func (g *fakeGateway) DeleteCustomer(_ context.Context, c string) error { g.deleted = c; return nil }
func (g *fakeGateway) ParseEvent(p []byte, sig string) (string, error) {
	if sig != "ok" {
		return "", errors.New("bad")
	}
	return string(p), nil
}

type fakeMail struct{ subjects, bodies []string }

func (f *fakeMail) Send(_, subject, body string) error {
	if strings.Contains(body, "%!") { // a broken format string
		return errors.New(body)
	}
	f.subjects, f.bodies = append(f.subjects, subject), append(f.bodies, body)
	return nil
}

func code(err error) string {
	var e *core.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func TestMembershipFromCheckoutToWithdrawal(t *testing.T) {
	ctx := context.Background()
	for _, locale := range []string{"da", "en"} {
		repo, gw, mail := &fakeRepo{m: Member{UserID: "u", Email: "a@b.dk", Locale: locale}}, &fakeGateway{}, &fakeMail{}
		s := &Service{Repo: repo, Gateway: gw, Mail: mail, BaseURL: "https://z"}
		if _, err := s.Checkout(ctx, "u", "week"); code(err) != "membership_interval" {
			t.Fatalf("unknown interval: %v", err)
		}
		if _, err := s.Checkout(ctx, "u", "year"); err != nil || gw.checkouts[0].Amount != 290_00 || gw.checkouts[0].Customer != "cus_1" {
			t.Fatalf("checkout %+v, err %v", gw.checkouts, err)
		}
		gw.sub = Subscription{ID: "sub_1", Status: "active", Interval: "year", StartedAt: time.Now(), PeriodEnd: time.Now().AddDate(1, 0, 0)}
		if err := s.HandleWebhook(ctx, []byte("cus_1"), "forged"); err != ErrBadSignature {
			t.Fatalf("forged event: %v", err)
		}
		for range 2 { // Stripe sends several events per purchase; one welcome is enough
			if err := s.HandleWebhook(ctx, []byte("cus_1"), "ok"); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.HandleWebhook(ctx, []byte("cus_gone"), "ok"); err != nil {
			t.Fatalf("event about a deleted account: %v", err)
		}
		if len(mail.subjects) != 1 || !strings.Contains(mail.bodies[0], "https://z/c/ezencials") {
			t.Fatalf("mails %v", mail.bodies)
		}
		if _, err := s.Checkout(ctx, "u", "month"); code(err) != "already_member" {
			t.Fatalf("second membership: %v", err)
		}
		if m, err := s.Withdraw(ctx, "u"); err != nil || m.Subscription.Live() || gw.withdrawn != 1 || len(mail.subjects) != 2 {
			t.Fatalf("withdraw %+v, err %v, mails %v", m, err, mail.subjects)
		}
		if _, err := s.Withdraw(ctx, "u"); code(err) != "withdraw_expired" || gw.withdrawn != 1 {
			t.Fatalf("second withdrawal: %v", err)
		}
		if err := s.Close(ctx, "u"); err != nil || gw.deleted != "cus_1" {
			t.Fatalf("close: %v, deleted %q", err, gw.deleted)
		}
	}
}

func TestSubscriptionRules(t *testing.T) {
	now := time.Now()
	s := Subscription{ID: "s", Status: "active", StartedAt: now.AddDate(0, 0, -14), PeriodEnd: now.AddDate(0, 0, 16)}
	if !s.Withdrawable(now) || s.SupporterUntil() == nil {
		t.Error("a two week old membership should be withdrawable and give a badge")
	}
	if s.StartedAt = now.AddDate(0, 0, -20); s.Withdrawable(now) {
		t.Error("withdrawable after the window")
	}
	if s.Status = "past_due"; s.SupporterUntil() != nil || !s.Live() {
		t.Error("a failed payment should take the badge but keep the membership open for a new card")
	}
}
