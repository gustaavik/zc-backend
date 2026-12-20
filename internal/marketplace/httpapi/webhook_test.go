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
	var seller, buyer, listing, order string
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(pool.QueryRow(ctx, `insert into users (email, handle, display_name) values ($1, $2, 'S') returning id`, "s"+sfx+"@t.dk", "s_"+sfx).Scan(&seller))
	must(pool.QueryRow(ctx, `insert into users (email, handle, display_name) values ($1, $2, 'B') returning id`, "b"+sfx+"@t.dk", "b_"+sfx).Scan(&buyer))
	t.Cleanup(func() {
		pool.Exec(ctx, `delete from orders where id = $1`, order)
		pool.Exec(ctx, `delete from users where id in ($1, $2)`, seller, buyer)
	})
	must(pool.QueryRow(ctx, `insert into listings (seller_id, title, price_minor) values ($1, 'Cykel', 10000) returning id`, seller).Scan(&listing))
	must(pool.QueryRow(ctx, `insert into orders (listing_id, buyer_id, seller_id, title, amount_minor, fee_minor, currency, checkout_session)
		values ($1, $2, $3, 'Cykel', 10000, 500, 'DKK', $4) returning id`, listing, buyer, seller, "cs_"+sfx).Scan(&order))

	notify := &countNotify{}
	db := pg.New(pool)
	h := &Handler{Payments: &marketplace.PaymentService{Orders: postgres.Orders{DB: db}, Listings: postgres.Listings{DB: db},
		Gateway: stripe.Gateway{WebhookSecret: "whsec_test"}, Notify: notify}}
	payload := fmt.Sprintf(`{"id":"evt_%s","object":"event","type":"checkout.session.completed","api_version":"%s",
		"data":{"object":{"id":"cs_%s","object":"checkout.session","payment_status":"paid","payment_intent":"pi_%s"}}}`, sfx, stripeapi.APIVersion, sfx, sfx)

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
	must(pool.QueryRow(ctx, `select o.status, l.status from orders o join listings l on l.id = o.listing_id where o.id = $1`, order).Scan(&status, &lstatus))
	if status != "paid" || lstatus != "reserved" || notify.n != 1 {
		t.Fatalf("order %s, listing %s, notifications %d", status, lstatus, notify.n)
	}
}
