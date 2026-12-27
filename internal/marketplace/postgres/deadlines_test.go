package postgres_test

import (
	"context"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"zencial/internal/marketplace"
	"zencial/internal/marketplace/postgres"
	"zencial/internal/platform/pg"
)

// An order without a checkout is cancelled, which frees its listing; one with a checkout is left to Stripe.
// TEST_DATABASE_URL=postgres://zencial:zencial@localhost:5432/zencial go test ./...
func TestDeadlineQueries(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	sfx := fmt.Sprint(time.Now().UnixNano() % 1e9)
	var seller, buyer string
	must(pool.QueryRow(ctx, `insert into users (email, handle, display_name) values ($1, $2, 'S') returning id`, "ds"+sfx+"@t.dk", "ds_"+sfx).Scan(&seller))
	must(pool.QueryRow(ctx, `insert into users (email, handle, display_name) values ($1, $2, 'B') returning id`, "db"+sfx+"@t.dk", "db_"+sfx).Scan(&buyer))
	t.Cleanup(func() { pool.Exec(ctx, `delete from users where id in ($1, $2)`, seller, buyer) })
	orders := postgres.Orders{DB: pg.New(pool)}
	order := func() string {
		var l string
		must(pool.QueryRow(ctx, `insert into listings (seller_id, title, price_minor) values ($1, 'Cykel', 100) returning id`, seller).Scan(&l))
		id, err := orders.Create(ctx, marketplace.NewOrder{ListingID: l, BuyerID: buyer, SellerID: seller, Title: "Cykel", Currency: "DKK", Amount: 100, ShippingMinor: 45,
			Shipping: marketplace.Shipping{Carrier: "gls", Product: "GLSDK_SD", ParcelSize: "m"}, From: address("Sælger"), To: address("Køber")})
		must(err)
		return id
	}
	status := func(id string) (s string) {
		must(pool.QueryRow(ctx, `select status from order_state where id = $1`, id).Scan(&s))
		return
	}
	stuck, open, paid := order(), order(), order()
	must(orders.SetCheckout(ctx, open, "cs_"+sfx))
	_, _, err = orders.MarkPaid(ctx, paid, "pi_"+sfx)
	must(err)

	must(orders.CancelStale(ctx, time.Now().Add(-time.Hour)))
	if s := status(stuck); s != "pending" {
		t.Errorf("fresh order is %s", s)
	}
	must(orders.CancelStale(ctx, time.Now().Add(time.Minute)))
	if a, b, c := status(stuck), status(open), status(paid); a != "cancelled" || b != "pending" || c != "paid" {
		t.Errorf("stuck %s, open %s, paid %s", a, b, c)
	}
	late, err := orders.UnshippedSince(ctx, time.Now().Add(time.Minute), time.Now())
	must(err)
	if !slices.Contains(late, paid) || slices.Contains(late, open) {
		t.Errorf("unshipped = %v, want %s", late, paid)
	}

	// A booked label gives the carrier time to scan the parcel, then the refund is due after all.
	soon := time.Now().Add(time.Minute)
	parcel, err := orders.Parcel(ctx, paid)
	must(err)
	if parcel.From.Name != "Sælger" || parcel.To.Name != "Køber" || parcel.ToEmail != "db"+sfx+"@t.dk" || parcel.Grams != 10000 || parcel.Product != "GLSDK_SD" {
		t.Errorf("parcel = %+v", parcel)
	}
	shipment := time.Now().UnixNano()
	must(orders.SetShipment(ctx, paid, marketplace.Shipment{ID: shipment, TrackingNumber: "T1"}))
	if late, _ = orders.UnshippedSince(ctx, soon, time.Now().Add(-time.Hour)); slices.Contains(late, paid) {
		t.Error("order refunded right after its label was booked")
	}
	if late, _ = orders.UnshippedSince(ctx, soon, soon); !slices.Contains(late, paid) {
		t.Error("order with an unused label is never refunded")
	}
	if id, err := orders.PaidByShipment(ctx, shipment); err != nil || id != paid {
		t.Errorf("by shipment: %s, %v", id, err)
	}
	o, err := orders.Get(ctx, buyer, paid)
	must(err)
	if o.ShippingMinor != 45 || o.Shipping == nil || o.Shipping.TrackingNumber != "T1" || o.Shipping.ShipmentID != shipment {
		t.Errorf("order = %+v, shipping %+v", o, o.Shipping)
	}
	locked, err := orders.Lock(ctx, paid)
	must(err)
	if locked.Shipping == nil || locked.Shipping.ShipmentID != shipment || locked.Disputed {
		t.Errorf("locked shipping = %+v, disputed %v", locked.Shipping, locked.Disputed)
	}

	// A disputed order is on hold, whether it waits for a refund or a payout.
	must(orders.SetDisputed(ctx, "pi_"+sfx, true))
	must(orders.SetDisputed(ctx, "pi_"+sfx, true)) // Stripe may tell twice
	if locked, err = orders.Lock(ctx, paid); err != nil || !locked.Disputed {
		t.Errorf("disputed = %v, %v", locked.Disputed, err)
	}
	if late, _ = orders.UnshippedSince(ctx, soon, soon); slices.Contains(late, paid) {
		t.Error("disputed order is up for a refund")
	}
	must(orders.MarkShipped(ctx, paid))
	if due, err := orders.ShippedBefore(ctx, soon); err != nil || slices.Contains(due, paid) {
		t.Errorf("disputed order is up for a payout: %v", err)
	}
	must(orders.SetDisputed(ctx, "pi_"+sfx, false))
	if due, err := orders.ShippedBefore(ctx, soon); err != nil || !slices.Contains(due, paid) {
		t.Errorf("won dispute still on hold: %v", err)
	}
	if _, err := orders.PaidByShipment(ctx, shipment); err == nil {
		t.Error("shipped order still waits for a scan")
	}

	// Addresses go once the order has ended long enough ago; an open order keeps them.
	addresses := func(id string) (n int) {
		must(pool.QueryRow(ctx, `select count(*) from order_addresses where order_id = $1`, id).Scan(&n))
		return
	}
	must(orders.PurgeAddresses(ctx, time.Now().Add(-time.Hour)))
	if n := addresses(stuck); n != 2 {
		t.Errorf("just ended order has %d addresses", n)
	}
	must(orders.PurgeAddresses(ctx, soon))
	if a, b := addresses(stuck), addresses(paid); a != 0 || b != 2 {
		t.Errorf("after purge: ended order %d, shipped order %d addresses", a, b)
	}
	// Erasing an account takes its address off the order.
	_, err = pool.Exec(ctx, `delete from users where id = $1`, buyer)
	must(err)
	if n := addresses(paid); n != 1 {
		t.Errorf("%d addresses left after the buyer was erased", n)
	}
	if late, _ = orders.UnshippedSince(ctx, soon, soon); slices.Contains(late, paid) {
		t.Error("shipped order listed as unshipped")
	}
}

func address(name string) marketplace.Address {
	return marketplace.Address{Name: name, Line1: "Gade 1", PostalCode: "8000", City: "Aarhus C", Country: "DK", Phone: "12345678"}
}

// A listing can be ordered only while its seller has a saved address and it has a parcel size.
func TestBuyableNeedsAddressAndParcel(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	sfx := fmt.Sprint(time.Now().UnixNano() % 1e9)
	var seller string
	if err := pool.QueryRow(ctx, `insert into users (email, handle, display_name, stripe_payouts_enabled) values ($1, $2, 'S', true) returning id`, "ba"+sfx+"@t.dk", "ba_"+sfx).Scan(&seller); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Exec(ctx, `delete from users where id = $1`, seller) })
	s := &marketplace.ListingService{Repo: postgres.Listings{DB: pg.New(pool)}}
	title, price, size, pickup := "Cykel", int64(100), "s", ""
	if _, err := s.Create(ctx, seller, marketplace.ListingFields{Title: &title, PriceMinor: &price, ParcelSize: &size}); err == nil {
		t.Fatal("shipping offered without an address")
	}
	if _, err := s.SaveAddress(ctx, seller, address("S")); err != nil {
		t.Fatal(err)
	}
	l, err := s.Create(ctx, seller, marketplace.ListingFields{Title: &title, PriceMinor: &price, ParcelSize: &size})
	if err != nil || !l.Buyable() {
		t.Fatalf("not buyable: %+v, %v", l, err)
	}
	if l, err = s.Update(ctx, seller, l.ID, marketplace.ListingFields{ParcelSize: &pickup}); err != nil || l.Buyable() {
		t.Fatalf("pickup only is buyable: %v", err)
	}
	if l, err = s.Update(ctx, seller, l.ID, marketplace.ListingFields{ParcelSize: &size}); err != nil || !l.Buyable() {
		t.Fatalf("not buyable again: %v", err)
	}
	if err := s.DeleteAddress(ctx, seller); err != nil {
		t.Fatal(err)
	}
	if l, err = s.Get(ctx, seller, l.ID); err != nil || l.Buyable() {
		t.Fatalf("buyable without an address: %v", err)
	}
}
