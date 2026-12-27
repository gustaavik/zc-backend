package marketplace

import (
	"context"
	"errors"
	"maps"
	"testing"
	"time"

	"zencial/internal/core"
)

// fakeOrders keeps one order in memory; Tx undoes every change when fn fails, like a rollback.
type fakeOrders struct {
	OrderRepository
	order        LockedOrder
	claimed      map[string]bool
	failMarkPaid bool
}

func (f *fakeOrders) Tx(_ context.Context, fn func(OrderRepository) error) error {
	order, claimed := f.order, maps.Clone(f.claimed)
	if err := fn(f); err != nil {
		f.order, f.claimed = order, claimed
		return err
	}
	return nil
}
func (f *fakeOrders) Lock(context.Context, string) (LockedOrder, error) { return f.order, nil }
func (f *fakeOrders) MarkShipped(context.Context, string) error {
	f.order.Status = "shipped"
	return nil
}
func (f *fakeOrders) Complete(ctx context.Context, _ LockedOrder, _ string) error {
	f.order.Status = "completed"
	return ctx.Err()
}
func (f *fakeOrders) Refund(context.Context, LockedOrder) error {
	f.order.Status = "refunded"
	return nil
}
func (f *fakeOrders) Get(_ context.Context, _, id string) (Order, error) {
	return Order{ID: id, Status: f.order.Status}, nil
}
func (f *fakeOrders) ClaimEvent(_ context.Context, id string) (bool, error) {
	if f.claimed[id] {
		return false, nil
	}
	f.claimed[id] = true
	return true, nil
}
func (f *fakeOrders) MarkPaid(context.Context, string, string) (LockedOrder, bool, error) {
	if f.failMarkPaid {
		return LockedOrder{}, false, errors.New("db down")
	}
	f.order.Status = "paid"
	return f.order, true, nil
}

type fakeGateway struct{ PaymentGateway }

func (fakeGateway) Transfer(context.Context, Transfer) (string, error) { return "tr_1", nil }
func (fakeGateway) Refund(context.Context, string, string) error       { return nil }
func (fakeGateway) ParseEvent([]byte, string) (PaymentEvent, error) {
	return PaymentEvent{ID: "evt_1", Type: EventCheckoutCompleted, OrderID: "ord_1", PaymentIntent: "pi_1", Paid: true}, nil
}

type countNotify struct{ n int }

func (c *countNotify) Notify(context.Context, string, string, string, string, string) { c.n++ }

func newService(status string) (*PaymentService, *fakeOrders, *countNotify) {
	orders := &fakeOrders{order: LockedOrder{ID: "o", BuyerID: "b", SellerID: "s", Status: status}, claimed: map[string]bool{}}
	notify := &countNotify{}
	return &PaymentService{Orders: orders, Gateway: fakeGateway{}, Notify: notify}, orders, notify
}

func TestOnlyTheRightPartyMovesAnOrder(t *testing.T) {
	ctx := context.Background()
	s, orders, _ := newService("paid")
	if _, err := s.Confirm(ctx, "s", "o"); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("seller confirmed their own sale: %v", err)
	}
	if _, err := s.Ship(ctx, "b", "o"); err == nil {
		t.Error("buyer shipped")
	}
	if _, err := s.Cancel(ctx, "b", "o"); err == nil {
		t.Error("buyer refunded their own order")
	}
	if orders.order.Status != "paid" {
		t.Fatalf("refused actions changed the order to %s", orders.order.Status)
	}
	if _, err := s.Ship(ctx, "s", "o"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Cancel(ctx, "s", "o"); err == nil {
		t.Error("seller refunded after shipping")
	}
	if o, err := s.Confirm(ctx, "b", "o"); err != nil || o.Status != "completed" {
		t.Fatalf("buyer confirm: %v, %s", err, o.Status)
	}

	s, _, _ = newService("pending")
	if _, err := s.Confirm(ctx, "b", "o"); err == nil {
		t.Error("seller paid for an unpaid order")
	}
}

func TestWebhookIsRetriedAfterAFailure(t *testing.T) {
	ctx := context.Background()
	s, orders, notify := newService("pending")
	orders.failMarkPaid = true
	if err := s.HandleWebhook(ctx, nil, ""); err == nil {
		t.Fatal("failure not reported, so Stripe would not retry")
	}
	orders.failMarkPaid = false
	if err := s.HandleWebhook(ctx, nil, ""); err != nil || orders.order.Status != "paid" {
		t.Fatalf("retry: %v, status %s", err, orders.order.Status)
	}
	if err := s.HandleWebhook(ctx, nil, ""); err != nil || notify.n != 1 {
		t.Fatalf("redelivery: %v, %d notifications", err, notify.n)
	}
}

type oneListing struct{ ListingRepository }

func (oneListing) Get(context.Context, string, string) (Listing, error) {
	return Listing{ID: "l", Status: "active", SellerPayouts: true, PriceMinor: 100, Seller: core.UserRef{ID: "s"}, ParcelSize: "s", SellerCountry: "DK"}, nil
}
func (oneListing) Address(context.Context, string) (Address, error) { return danish, nil }

type brokenCheckout struct{ PaymentGateway }

func (brokenCheckout) Checkout(context.Context, Checkout) (string, string, error) {
	return "", "", context.Canceled
}

func (f *fakeOrders) Create(context.Context, NewOrder) (string, error) { return "o", nil }
func (f *fakeOrders) Cancel(ctx context.Context, _ string) error {
	if ctx.Err() == nil {
		f.order.Status = "cancelled"
	}
	return ctx.Err()
}
func (f *fakeOrders) PurgeAddresses(context.Context, time.Time) error { return nil }
func (f *fakeOrders) CancelStale(context.Context, time.Time) error    { return nil }
func (f *fakeOrders) ShippedBefore(context.Context, time.Time) ([]string, error) {
	return nil, nil
}
func (f *fakeOrders) UnshippedSince(context.Context, time.Time, time.Time) ([]string, error) {
	return []string{"o"}, nil
}

// A buyer who leaves while the checkout is being made must not keep the listing held.
func TestFailedCheckoutFreesTheListing(t *testing.T) {
	s, orders, _ := newService("pending")
	s.Listings, s.Gateway, s.Carrier, s.Rates = oneListing{}, brokenCheckout{}, &fakeCarrier{}, dkRates
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := s.Buy(ctx, "b", "l", Purchase{Address: danish, Carrier: "gls"}); err == nil || orders.order.Status != "cancelled" {
		t.Fatalf("err %v, order %s", err, orders.order.Status)
	}
}

func TestUnshippedOrderIsRefunded(t *testing.T) {
	s, orders, notify := newService("paid")
	s.deadlines(context.Background(), time.Now())
	if orders.order.Status != "refunded" || notify.n != 2 {
		t.Fatalf("order %s, %d notifications", orders.order.Status, notify.n)
	}
	s, orders, _ = newService("shipped") // shipped just as the job ran
	s.deadlines(context.Background(), time.Now())
	if orders.order.Status != "shipped" {
		t.Fatalf("shipped order became %s", orders.order.Status)
	}
}

// A buyer who closes the page while Stripe pays the seller must not undo the order, or the payout is made twice or refunded too.
func TestPayoutIsSavedWhenTheBuyerLeaves(t *testing.T) {
	s, orders, _ := newService("shipped")
	ctx, cancel := context.WithCancel(context.Background())
	s.Gateway = leaving{leave: cancel}
	if _, err := s.Confirm(ctx, "b", "o"); err != nil || orders.order.Status != "completed" {
		t.Fatalf("err %v, order %s", err, orders.order.Status)
	}
}

type leaving struct {
	fakeGateway
	leave func()
}

func (l leaving) Transfer(context.Context, Transfer) (string, error) {
	l.leave()
	return "tr_1", nil
}

func TestDisputedOrderMovesNoMoney(t *testing.T) {
	s, orders, _ := newService("paid")
	orders.order.Disputed = true
	if _, err := s.Confirm(context.Background(), "b", "o"); err == nil {
		t.Error("paid the seller during a dispute")
	}
	if _, err := s.Cancel(context.Background(), "s", "o"); err == nil {
		t.Error("refunded during a dispute")
	}
	s.deadlines(context.Background(), time.Now())
	if orders.order.Status != "paid" {
		t.Errorf("order became %s", orders.order.Status)
	}
}
