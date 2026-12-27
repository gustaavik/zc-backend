package marketplace

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"zencial/internal/core"
)

// PaymentService runs checkout with "separate charges and transfers": the buyer pays Zencial,
// and the seller is paid when the buyer confirms receipt (or AutoRelease after shipping).
// Refunds are possible until then.
type PaymentService struct {
	Orders     OrderRepository
	Listings   ListingRepository
	Gateway    PaymentGateway
	Carrier    Carrier // nil when shipping isn't configured: nothing can be ordered, open orders still finish
	Rates      Rates
	Notify     core.Notifier
	BaseURL    string // public site, for the provider's return links
	FeePercent int64
}

func (s *PaymentService) Status(ctx context.Context, user string) (connected, payouts bool, err error) {
	return s.Orders.PaymentStatus(ctx, user)
}

// Onboard creates the seller's payout account on first use, in the country of their saved address, and returns the provider's onboarding link.
func (s *PaymentService) Onboard(ctx context.Context, user string) (string, error) {
	acct, email, err := s.Orders.StripeAccount(ctx, user)
	if err != nil {
		return "", err
	}
	if acct == nil {
		addr, err := s.Listings.Address(ctx, user)
		if errors.Is(err, core.ErrNotFound) {
			return "", core.Invalid("address_required")
		}
		if err != nil {
			return "", err
		}
		id, err := s.Gateway.CreateAccount(ctx, user, email, addr.Country)
		if err != nil {
			return "", err
		}
		if err := s.Orders.SetStripeAccount(ctx, user, id); err != nil {
			return "", err
		}
		acct = &id
	}
	return s.Gateway.OnboardingURL(ctx, *acct, s.BaseURL+"/settings?stripe=retry", s.BaseURL+"/settings?stripe=done")
}

// ShippingOptions lists the carriers and prices for sending a listing to a country; none means it can't be ordered there.
func (s *PaymentService) ShippingOptions(ctx context.Context, viewer, listingID, country string) ([]ShippingOption, error) {
	l, err := s.Listings.Get(ctx, viewer, listingID)
	if err != nil || s.Carrier == nil || !l.Buyable() {
		return nil, err
	}
	return s.Rates.Options(l.SellerCountry, country, l.ParcelSize, l.Currency), nil
}

// Buy holds the listing with a pending order and returns the checkout page to send the buyer to.
func (s *PaymentService) Buy(ctx context.Context, buyer, listingID string, p Purchase) (orderID, url string, err error) {
	l, err := s.Listings.Get(ctx, buyer, listingID)
	if err != nil {
		return "", "", err
	}
	if l.Status != "active" {
		return "", "", core.ErrNotFound
	}
	if l.Seller.ID == buyer {
		return "", "", core.Invalid("own_listing")
	}
	if s.Carrier == nil || !l.Buyable() {
		return "", "", core.Invalid("not_buyable")
	}
	to, err := p.Address.clean()
	if err != nil {
		return "", "", err
	}
	from, err := s.Listings.Address(ctx, l.Seller.ID)
	if err != nil {
		return "", "", err
	}
	options := s.Rates.Options(from.Country, to.Country, l.ParcelSize, l.Currency)
	i := slices.IndexFunc(options, func(o ShippingOption) bool { return o.Carrier == p.Carrier })
	if i < 0 {
		return "", "", core.Invalid("route_unsupported")
	}
	ship := options[i]
	if p.SaveAddress {
		if err := s.Listings.SaveAddress(ctx, buyer, to); err != nil {
			return "", "", err
		}
	}
	orderID, err = s.Orders.Create(ctx, NewOrder{ListingID: l.ID, BuyerID: buyer, SellerID: l.Seller.ID, Title: l.Title,
		Currency: l.Currency, Amount: l.PriceMinor, Fee: l.PriceMinor * s.FeePercent / 100, ShippingMinor: ship.PriceMinor, From: from, To: to,
		Shipping: Shipping{Carrier: ship.Carrier, Product: ship.Rate.Product, Services: ship.Rate.Services, ParcelSize: l.ParcelSize}})
	if err != nil {
		return "", "", err // conflict "taken": someone is already buying it
	}
	session, url, err := s.Gateway.Checkout(ctx, Checkout{OrderID: orderID, Title: l.Title, Currency: l.Currency, Amount: l.PriceMinor, Shipping: ship.PriceMinor,
		ExpiresAt:  time.Now().Add(31 * time.Minute), // Stripe wants at least 30 when the request arrives
		SuccessURL: s.BaseURL + "/marketplace/orders/" + orderID + "?paid=1", CancelURL: s.BaseURL + "/marketplace/" + l.ID})
	if err != nil {
		// Even when the buyer has left: without a checkout, no expiry event would free the listing.
		if err := s.Orders.Cancel(context.WithoutCancel(ctx), orderID); err != nil {
			slog.Error("cancel after failed checkout", "order", orderID, "err", err) // the hourly job retries
		}
		return "", "", err
	}
	return orderID, url, s.Orders.SetCheckout(ctx, orderID, session)
}

// List shows the user's orders as buyer or seller, without unpaid checkouts.
func (s *PaymentService) List(ctx context.Context, user string) ([]Order, error) {
	return s.Orders.List(ctx, user)
}

func (s *PaymentService) Get(ctx context.Context, user, id string) (Order, error) {
	return s.Orders.Get(ctx, user, id)
}

const system = "" // the hourly deadlines job acts as nobody

// settle is a transition that moves the money, which a dispute forbids. Callers pass a context that isn't cancelled
// when the user leaves: after Stripe has moved the money, saving that must not be undone.
func (s *PaymentService) settle(ctx context.Context, id, user, role string, from []string, fn func(OrderRepository, LockedOrder) error) error {
	return s.transition(ctx, id, user, role, from, func(tx OrderRepository, o LockedOrder) error {
		if o.Disputed {
			return core.Conflict("order_state")
		}
		return fn(tx, o)
	})
}

// transition locks the order, checks who may act and from which status, then runs fn in the same transaction.
func (s *PaymentService) transition(ctx context.Context, id, user, role string, from []string, fn func(OrderRepository, LockedOrder) error) error {
	return s.Orders.Tx(ctx, func(tx OrderRepository) error {
		o, err := tx.Lock(ctx, id)
		if err != nil {
			return err
		}
		if (role == "buyer" && o.BuyerID != user) || (role == "seller" && o.SellerID != user) {
			return core.ErrNotFound
		}
		if !slices.Contains(from, o.Status) {
			return core.Conflict("order_state")
		}
		return fn(tx, o)
	})
}

// Ship is for orders made before labels. The others ship when the carrier scans the parcel.
func (s *PaymentService) Ship(ctx context.Context, seller, id string) (Order, error) {
	var buyer string
	err := s.transition(ctx, id, seller, "seller", []string{"paid"}, func(tx OrderRepository, o LockedOrder) error {
		if o.Shipping != nil {
			return core.Conflict("order_state")
		}
		buyer = o.BuyerID
		return tx.MarkShipped(ctx, o.ID)
	})
	if err != nil {
		return Order{}, err
	}
	s.Notify.Notify(ctx, buyer, seller, "order", "order", id)
	return s.Orders.Get(ctx, seller, id)
}

// BookLabel buys the order's shipping label. The order stays locked while the carrier answers, so asking twice buys one.
func (s *PaymentService) BookLabel(ctx context.Context, seller, id string) (Order, error) {
	ctx = context.WithoutCancel(ctx) // a label that was bought must be saved, even when the seller has left
	err := s.transition(ctx, id, seller, "seller", []string{"paid"}, func(tx OrderRepository, o LockedOrder) error {
		if o.Shipping == nil || s.Carrier == nil {
			return core.Conflict("order_state")
		}
		if o.Shipping.ShipmentID != 0 {
			return nil
		}
		p, err := tx.Parcel(ctx, id)
		if err != nil {
			return err
		}
		sh, err := s.Carrier.Book(ctx, p)
		if err != nil {
			slog.Error("label booking failed", "order", id, "err", err)
			return core.Conflict("label_failed")
		}
		if err := tx.SetShipment(ctx, id, sh); err != nil {
			slog.Error("label booked but not saved", "order", id, "shipment", sh.ID, "err", err)
			return err
		}
		return nil
	})
	if err != nil {
		return Order{}, err
	}
	return s.Orders.Get(ctx, seller, id)
}

// Label is the PDF of a booked label, for the seller until the order ends.
func (s *PaymentService) Label(ctx context.Context, seller, id string) ([]byte, error) {
	var shipment int64
	err := s.transition(ctx, id, seller, "seller", []string{"paid", "shipped"}, func(_ OrderRepository, o LockedOrder) error {
		if o.Shipping == nil || o.Shipping.ShipmentID == 0 || s.Carrier == nil {
			return core.ErrNotFound
		}
		shipment = o.Shipping.ShipmentID
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.Carrier.Label(ctx, shipment)
}

// HandleTracking marks an order as shipped once the carrier has the parcel. Later events find no order waiting.
func (s *PaymentService) HandleTracking(ctx context.Context, payload []byte) error {
	ev, err := s.Carrier.ParseEvent(payload)
	if err != nil {
		return ErrBadSignature
	}
	if !ev.Moving {
		return nil
	}
	id, err := s.Orders.PaidByShipment(ctx, ev.ShipmentID)
	if errors.Is(err, core.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	var o LockedOrder
	err = s.transition(ctx, id, system, "system", []string{"paid"}, func(tx OrderRepository, locked LockedOrder) error {
		o = locked
		return tx.MarkShipped(ctx, id)
	})
	if err != nil {
		return err
	}
	s.Notify.Notify(ctx, o.BuyerID, o.SellerID, "order", "order", id)
	return nil
}

// cancelShipment stops a refunded order's label from being used. The refund stands even if the carrier refuses.
func (s *PaymentService) cancelShipment(ctx context.Context, o LockedOrder) {
	if o.Shipping == nil || o.Shipping.ShipmentID == 0 || s.Carrier == nil {
		return
	}
	if err := s.Carrier.Cancel(ctx, o.Shipping.ShipmentID); err != nil {
		slog.Error("shipment not cancelled", "order", o.ID, "shipment", o.Shipping.ShipmentID, "err", err)
	}
}

// Confirm is the buyer saying the item arrived; the seller is paid.
func (s *PaymentService) Confirm(ctx context.Context, buyer, id string) (Order, error) {
	if err := s.release(ctx, id, buyer); err != nil {
		return Order{}, err
	}
	return s.Orders.Get(ctx, buyer, id)
}

func (s *PaymentService) release(ctx context.Context, id, user string) error {
	ctx = context.WithoutCancel(ctx)
	role := "buyer"
	if user == system {
		role = "system"
	}
	var o LockedOrder
	err := s.settle(ctx, id, user, role, []string{"paid", "shipped"}, func(tx OrderRepository, locked LockedOrder) error {
		o = locked
		transfer, err := s.Gateway.Transfer(ctx, Transfer{OrderID: o.ID, PaymentIntent: o.PaymentIntent, Destination: o.SellerAccount,
			Currency: o.Currency, Amount: o.Amount - o.Fee})
		if err != nil {
			return err
		}
		return tx.Complete(ctx, o, transfer)
	})
	if err == nil {
		s.Notify.Notify(ctx, o.SellerID, o.BuyerID, "order", "order", id)
	}
	return err
}

// Cancel lets the seller refund a paid order that hasn't shipped.
func (s *PaymentService) Cancel(ctx context.Context, seller, id string) (Order, error) {
	ctx = context.WithoutCancel(ctx)
	var o LockedOrder
	err := s.settle(ctx, id, seller, "seller", []string{"paid"}, func(tx OrderRepository, locked LockedOrder) error {
		o = locked
		if err := s.Gateway.Refund(ctx, o.ID, o.PaymentIntent); err != nil {
			return err
		}
		return tx.Refund(ctx, o)
	})
	if err != nil {
		return Order{}, err
	}
	s.cancelShipment(ctx, o)
	s.Notify.Notify(ctx, o.BuyerID, seller, "order", "order", id)
	return s.Orders.Get(ctx, seller, id)
}

var ErrBadSignature = core.Invalid("bad_signature")

// HandleWebhook verifies and applies a provider event, once per event id. Claiming and applying share one
// transaction, so a failure un-claims the event and the provider's retry runs it again.
func (s *PaymentService) HandleWebhook(ctx context.Context, payload []byte, signature string) error {
	ev, err := s.Gateway.ParseEvent(payload, signature)
	if err != nil {
		return ErrBadSignature
	}
	var paid *LockedOrder
	err = s.Orders.Tx(ctx, func(tx OrderRepository) error {
		first, err := tx.ClaimEvent(ctx, ev.ID)
		if err != nil || !first {
			return err // a redelivery is fine
		}
		paid, err = apply(ctx, tx, ev)
		return err
	})
	if err != nil {
		slog.Error("payment event failed", "type", ev.Type, "id", ev.ID, "err", err)
		return err
	}
	if paid != nil {
		s.Notify.Notify(ctx, paid.SellerID, paid.BuyerID, "order", "order", paid.ID)
	}
	return nil
}

// apply runs one event in tx; it returns the order a checkout just paid, for the seller's notification.
func apply(ctx context.Context, tx OrderRepository, ev PaymentEvent) (*LockedOrder, error) {
	switch ev.Type {
	case EventCheckoutCompleted:
		if !ev.Paid || ev.PaymentIntent == "" || ev.OrderID == "" {
			return nil, nil
		}
		o, ok, err := tx.MarkPaid(ctx, ev.OrderID, ev.PaymentIntent)
		if !ok || err != nil {
			return nil, err
		}
		return &o, nil
	case EventCheckoutExpired:
		return nil, tx.ExpireCheckout(ctx, ev.OrderID)
	case EventAccountUpdated:
		return nil, tx.SetPayouts(ctx, ev.Account, ev.PayoutsEnabled)
	case EventRefunded:
		return nil, tx.RefundedByProvider(ctx, ev.PaymentIntent)
	case EventDisputeOpened:
		slog.Warn("payment disputed: answer it in Stripe; its order is on hold", "payment", ev.PaymentIntent)
		return nil, tx.SetDisputed(ctx, ev.PaymentIntent, true)
	case EventDisputeLost:
		if err := tx.RefundedByProvider(ctx, ev.PaymentIntent); err != nil {
			return nil, err
		}
		return nil, tx.SetDisputed(ctx, ev.PaymentIntent, false)
	case EventDisputeClosed:
		return nil, tx.SetDisputed(ctx, ev.PaymentIntent, false)
	}
	return nil, nil
}

// refundUnshipped gives the buyer the money back when the seller never shipped.
func (s *PaymentService) refundUnshipped(ctx context.Context, id string) error {
	ctx = context.WithoutCancel(ctx)
	var o LockedOrder
	err := s.settle(ctx, id, system, "system", []string{"paid"}, func(tx OrderRepository, locked LockedOrder) error {
		o = locked
		if err := s.Gateway.Refund(ctx, o.ID, o.PaymentIntent); err != nil {
			return err
		}
		return tx.Refund(ctx, o)
	})
	if err != nil {
		return err
	}
	s.cancelShipment(ctx, o)
	s.Notify.Notify(ctx, o.BuyerID, o.SellerID, "order", "order", id)
	s.Notify.Notify(ctx, o.SellerID, o.BuyerID, "order", "order", id)
	return nil
}

// RunDeadlines moves orders nobody acted on, hourly: it pays sellers AutoRelease after shipping, refunds buyers
// AutoRefund after paying for something never shipped, and frees listings held by a checkout that never started. It also deletes old orders' addresses.
func (s *PaymentService) RunDeadlines(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		s.deadlines(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *PaymentService) deadlines(ctx context.Context, now time.Time) {
	if err := s.Orders.CancelStale(ctx, now.Add(-time.Hour)); err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("cancel stale orders failed", "err", err)
	}
	if err := s.Orders.PurgeAddresses(ctx, now.Add(-AddressRetention)); err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("purge order addresses failed", "err", err)
	}
	each := func(what string, ids []string, err error, act func(id string) error) {
		if err != nil && !errors.Is(err, context.Canceled) {
			slog.Error(what+" query failed", "err", err)
		}
		for _, id := range ids {
			if err := act(id); err != nil {
				slog.Error(what+" failed", "order", id, "err", err)
			}
		}
	}
	ids, err := s.Orders.ShippedBefore(ctx, now.Add(-AutoRelease))
	each("auto release", ids, err, func(id string) error { return s.release(ctx, id, system) })
	ids, err = s.Orders.UnshippedSince(ctx, now.Add(-AutoRefund), now.Add(-LabelGrace))
	each("auto refund", ids, err, func(id string) error { return s.refundUnshipped(ctx, id) })
}
