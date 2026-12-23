package marketplace

import (
	"context"
	"errors"
	"testing"
	"time"

	"zencial/internal/core"
)

var (
	danish  = Address{Name: "A", Line1: "Gade 1", PostalCode: "8000", City: "Aarhus C", Country: "DK", Phone: "+45 12 34 56 78"}
	dkRates = Rates{{From: "DK", To: "DK", Carrier: "gls", Product: "GLSDK_SD", DKK: []int64{4500, 5500, 7500}, EUR: []int64{600, 750, 1000}}}
)

type fakeCarrier struct {
	Carrier
	booked, cancelled int
	moving            bool
}

func (c *fakeCarrier) Book(context.Context, Parcel) (Shipment, error) {
	c.booked++
	return Shipment{ID: 7}, nil
}
func (c *fakeCarrier) Cancel(context.Context, int64) error { c.cancelled++; return nil }
func (c *fakeCarrier) ParseEvent([]byte) (TrackingEvent, error) {
	return TrackingEvent{ShipmentID: 7, Moving: c.moving}, nil
}

func (f *fakeOrders) Parcel(context.Context, string) (Parcel, error) { return Parcel{}, nil }
func (f *fakeOrders) SetShipment(_ context.Context, _ string, s Shipment) error {
	f.order.Shipping.ShipmentID = s.ID
	return nil
}
func (f *fakeOrders) PaidByShipment(_ context.Context, id int64) (string, error) {
	if f.order.Status != "paid" || f.order.Shipping.ShipmentID != id {
		return "", core.ErrNotFound
	}
	return "o", nil
}

func TestAddress(t *testing.T) {
	with := func(country, postal string) Address {
		a := danish
		a.Country, a.PostalCode = country, postal
		return a
	}
	noPhone := danish
	noPhone.Phone = ""
	for name, c := range map[string]struct {
		a    Address
		want string
	}{
		"danish": {danish, ""}, "swedish with a space": {with("SE", "114 55"), ""}, "norwegian": {with("NO", "0150"), ""},
		"german": {with("DE", "10115"), "country_unsupported"}, "no country": {with("", "8000"), "country_unsupported"},
		"greenland": {with("DK", "3900"), "country_unsupported"}, "swedish code in denmark": {with("DK", "11455"), "address_invalid"},
		"danish code in sweden": {with("SE", "8000"), "address_invalid"}, "no phone": {noPhone, "address_invalid"},
	} {
		_, err := c.a.clean()
		if got := errString(err); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestRates(t *testing.T) {
	const good = `[{"from":"DK","to":"SE","carrier":"postnord","product":"X","dkk":[1,2,3],"eur":[4,5,6]}]`
	rs, err := ParseRates(good)
	if err != nil {
		t.Fatal(err)
	}
	if o := rs.Options("DK", "SE", "m", "EUR"); len(o) != 1 || o[0].PriceMinor != 5 {
		t.Errorf("options = %+v", o)
	}
	if o := rs.Options("SE", "DK", "m", "DKK"); len(o) != 0 {
		t.Errorf("a route without a rate has options: %+v", o)
	}
	for _, bad := range []string{``,
		`[{"from":"DK","to":"NO","carrier":"gls","product":"X","dkk":[1,2,3],"eur":[1,2,3]}]`,
		`[{"from":"NO","to":"SE","carrier":"gls","product":"X","dkk":[1,2,3],"eur":[1,2,3]}]`,
		`[{"from":"DK","to":"DK","carrier":"gls","product":"X","dkk":[1,2],"eur":[1,2,3]}]`,
		`[{"from":"DK","to":"DK","carrier":"gls","product":"X","dkk":[1,0,3],"eur":[1,2,3]}]`,
	} {
		if _, err := ParseRates(bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestBuyRefusesUnsupportedRoutes(t *testing.T) {
	s, _, _ := newService("pending")
	s.Listings, s.Carrier, s.Rates = oneListing{}, &fakeCarrier{}, dkRates
	swedish := danish
	swedish.Country, swedish.PostalCode = "SE", "11455"
	for want, p := range map[string]Purchase{
		"country_unsupported": {Address: Address{Country: "DE"}, Carrier: "gls"},
		"route_unsupported":   {Address: swedish, Carrier: "gls"},
	} {
		if _, _, err := s.Buy(context.Background(), "b", "l", p); errString(err) != want {
			t.Errorf("got %v, want %s", err, want)
		}
	}
}

func TestLabelAndTracking(t *testing.T) {
	ctx := context.Background()
	s, orders, notify := newService("paid")
	carrier := &fakeCarrier{}
	s.Carrier = carrier
	if _, err := s.BookLabel(ctx, "s", "o"); err == nil {
		t.Error("label booked for an order without shipping")
	}
	orders.order.Shipping = &Shipping{Carrier: "gls"}
	if _, err := s.BookLabel(ctx, "b", "o"); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("buyer booked the label: %v", err)
	}
	if _, err := s.Ship(ctx, "s", "o"); err == nil {
		t.Error("seller marked a carrier order as shipped by hand")
	}
	for range 2 {
		if _, err := s.BookLabel(ctx, "s", "o"); err != nil {
			t.Fatal(err)
		}
	}
	if carrier.booked != 1 {
		t.Errorf("%d labels bought", carrier.booked)
	}
	if err := s.HandleTracking(ctx, nil); err != nil || orders.order.Status != "paid" {
		t.Errorf("shipped before the carrier has it: %v, %s", err, orders.order.Status)
	}
	carrier.moving = true
	for range 2 {
		if err := s.HandleTracking(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	if orders.order.Status != "shipped" || notify.n != 1 {
		t.Errorf("order %s, %d notifications", orders.order.Status, notify.n)
	}

	s, orders, _ = newService("paid")
	s.Carrier, orders.order.Shipping = carrier, &Shipping{ShipmentID: 7}
	if _, err := s.Cancel(ctx, "s", "o"); err != nil || carrier.cancelled != 1 {
		t.Errorf("refund left the label usable: %v", err)
	}
}

func TestLabelExtendsTheRefundDeadline(t *testing.T) {
	paid := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	early, late := paid.Add(24*time.Hour), paid.Add(13*24*time.Hour)
	for _, c := range []struct {
		booked *time.Time
		want   time.Time
	}{{nil, paid.Add(AutoRefund)}, {&early, paid.Add(AutoRefund)}, {&late, late.Add(LabelGrace)}} {
		if got := (Order{PaidAt: &paid, Shipping: &Shipping{BookedAt: c.booked}}).AutoRefundAt(); !got.Equal(c.want) {
			t.Errorf("booked %v: refund at %v, want %v", c.booked, got, c.want)
		}
	}
}
