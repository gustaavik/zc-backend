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
		id, err := orders.Create(ctx, marketplace.NewOrder{ListingID: l, BuyerID: buyer, SellerID: seller, Title: "Cykel", Currency: "DKK", Amount: 100})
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
	late, err := orders.UnshippedSince(ctx, time.Now().Add(time.Minute))
	must(err)
	if !slices.Contains(late, paid) || slices.Contains(late, open) {
		t.Errorf("unshipped = %v, want %s", late, paid)
	}
	must(orders.MarkShipped(ctx, paid))
	if late, _ = orders.UnshippedSince(ctx, time.Now().Add(time.Minute)); slices.Contains(late, paid) {
		t.Error("shipped order listed as unshipped")
	}
}
