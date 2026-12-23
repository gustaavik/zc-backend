package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	stripeapi "github.com/stripe/stripe-go/v86"
	"github.com/stripe/stripe-go/v86/webhook"

	"zencial/internal/marketplace"
	"zencial/internal/marketplace/postgres"
	"zencial/internal/marketplace/stripe"
	"zencial/internal/platform/pg"
)

type countNotify struct{ n int }

func (x *countNotify) Notify(context.Context, string, string, string, string, string) { x.n++ }

// Runs the webhook through every layer against a migrated database:
// TEST_DATABASE_URL=postgres://zencial:zencial@localhost:5432/zencial go test ./...
func TestWebhookMarksOrderPaidOnce(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close) // registered first, so it runs after the data cleanup

	sfx := fmt.Sprint(time.Now().UnixNano() % 1e9)
	var seller, buyer, listing string
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(pool.QueryRow(ctx, `insert into users (email, handle, display_name) values ($1, $2, 'S') returning id`, "s"+sfx+"@t.dk", "s_"+sfx).Scan(&seller))
	must(pool.QueryRow(ctx, `insert into users (email, handle, display_name) values ($1, $2, 'B') returning id`, "b"+sfx+"@t.dk", "b_"+sfx).Scan(&buyer))
	// The order itself stays: orders are append-only, deleting the users only unlinks it.
	t.Cleanup(func() { pool.Exec(ctx, `delete from users where id in ($1, $2)`, seller, buyer) })
	must(pool.QueryRow(ctx, `insert into listings (seller_id, title, price_minor) values ($1, 'Cykel', 10000) returning id`, seller).Scan(&listing))
	db := pg.New(pool)
	orders := postgres.Orders{DB: db}
	order, err := orders.Create(ctx, marketplace.NewOrder{ListingID: listing, BuyerID: buyer, SellerID: seller, Title: "Cykel", Currency: "DKK", Amount: 10000, Fee: 500, Shipping: marketplace.Shipping{Carrier: "gls", ParcelSize: "s"}})
	must(err)
	// No SetCheckout: as if the API died right after creating the checkout. The order must still be found.
	if _, err := orders.Create(ctx, marketplace.NewOrder{ListingID: listing, BuyerID: buyer, SellerID: seller, Title: "Cykel", Currency: "DKK", Amount: 1, Fee: 0, Shipping: marketplace.Shipping{Carrier: "gls", ParcelSize: "s"}}); err == nil {
		t.Fatal("second live order on one listing was allowed")
	}

	notify := &countNotify{}
	h := &Handler{Payments: &marketplace.PaymentService{Orders: orders, Listings: postgres.Listings{DB: db},
		Gateway: stripe.Gateway{WebhookSecret: "whsec_test"}, Notify: notify}}
	payload := fmt.Sprintf(`{"id":"evt_%s","object":"event","type":"checkout.session.completed","api_version":"%s",
		"data":{"object":{"id":"cs_%s","object":"checkout.session","client_reference_id":"%s","payment_status":"paid","payment_intent":"pi_%s"}}}`,
		sfx, stripeapi.APIVersion, sfx, order, sfx)

	send := func(sig string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/payments/webhook", strings.NewReader(payload))
		req.Header.Set("Stripe-Signature", sig)
		rec := httptest.NewRecorder()
		h.Webhook(rec, req)
		return rec.Code
	}
	if code := send("t=1,v1=bad"); code != http.StatusBadRequest {
		t.Fatalf("unsigned event accepted: %d", code)
	}
	signed := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: []byte(payload), Secret: "whsec_test"})
	for range 2 { // Stripe redelivers; the second must be a no-op
		if code := send(signed.Header); code != http.StatusOK {
			t.Fatalf("webhook status %d", code)
		}
	}
	var status, lstatus string
	must(pool.QueryRow(ctx, `select o.status, l.status from order_state o join listings l on l.id = o.listing_id where o.id = $1`, order).Scan(&status, &lstatus))
	if status != "paid" || lstatus != "reserved" || notify.n != 1 {
		t.Fatalf("order %s, listing %s, notifications %d", status, lstatus, notify.n)
	}
	var history string
	must(pool.QueryRow(ctx, `select string_agg(status || coalesce(':' || checkout_session, '') || coalesce(':' || payment_intent, ''), ' ' order by id)
		from order_events where order_id = $1`, order).Scan(&history))
	if want := "pending paid:pi_" + sfx; history != want {
		t.Fatalf("history %q, want %q", history, want)
	}
	for _, q := range []string{`update orders set title = 'x' where id = $1`, `delete from orders where id = $1`,
		`update order_events set status = 'completed' where order_id = $1`, `delete from order_events where order_id = $1`} {
		if _, err := pool.Exec(ctx, q, order); err == nil {
			t.Fatalf("allowed: %s", q)
		}
	}
	if _, err := pool.Exec(ctx, `insert into order_events (order_id, status) values ($1, 'pending')`, order); err == nil {
		t.Fatal("paid order went back to pending")
	}

	// A refund made in the Stripe dashboard puts the listing back on sale, like an in-app refund.
	payload = fmt.Sprintf(`{"id":"evt_r%s","object":"event","type":"charge.refunded","api_version":"%s",
		"data":{"object":{"id":"ch_%s","object":"charge","refunded":true,"payment_intent":"pi_%s"}}}`, sfx, stripeapi.APIVersion, sfx, sfx)
	signed = webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: []byte(payload), Secret: "whsec_test"})
	if code := send(signed.Header); code != http.StatusOK {
		t.Fatalf("refund webhook status %d", code)
	}
	must(pool.QueryRow(ctx, `select o.status, l.status from order_state o join listings l on l.id = o.listing_id where o.id = $1`, order).Scan(&status, &lstatus))
	if status != "refunded" || lstatus != "active" {
		t.Fatalf("after provider refund: order %s, listing %s", status, lstatus)
	}
}
