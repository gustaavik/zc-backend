package postgres

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"zencial/internal/core"
	"zencial/internal/membership"
	"zencial/internal/platform/pg"
	users "zencial/internal/users/postgres"
)

// The badge follows the subscription, can be hidden, and runs out by itself.
// TEST_DATABASE_URL=postgres://zencial:zencial@localhost:5432/zencial go test ./...
func TestRefreshGivesAndTakesTheBadge(t *testing.T) {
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
	var user string
	must(pool.QueryRow(ctx, `insert into users (email, handle, display_name) values ($1, $2, 'M') returning id`, "m"+sfx+"@t.dk", "m_"+sfx).Scan(&user))
	t.Cleanup(func() { pool.Exec(ctx, `delete from users where id = $1`, user) })
	db := pg.New(pool)
	repo, people := Repo{DB: db}, users.Repo{DB: db}
	badge := func(want bool) {
		t.Helper()
		p, err := people.Profile(ctx, user, "m_"+sfx)
		must(err)
		found, err := people.Search(ctx, user, "m_"+sfx, 1)
		must(err)
		if p.Supporter != want || found[0].User.Supporter != want {
			t.Fatalf("badge on profile %v, in lists %v, want %v", p.Supporter, found[0].User.Supporter, want)
		}
	}
	sub := membership.Subscription{ID: "sub_1", Status: "active", Interval: "month", StartedAt: time.Now(), PeriodEnd: time.Now().AddDate(0, 1, 0)}
	refresh := func() bool {
		t.Helper()
		_, started, err := repo.Refresh(ctx, user, func(string) (membership.Subscription, error) { return sub, nil })
		must(err)
		return started
	}

	if _, _, err := repo.Refresh(ctx, user, nil); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("refresh without a customer: %v", err)
	}
	for _, c := range []string{"cus_" + sfx, "cus_other"} { // the first one sticks
		if got, err := repo.SetCustomer(ctx, user, c); err != nil || got != "cus_"+sfx {
			t.Fatalf("customer %q, err %v", got, err)
		}
	}
	badge(false)
	if !refresh() || refresh() {
		t.Fatal("started should be true once")
	}
	badge(true)
	if m, err := repo.Member(ctx, user); err != nil || m.Subscription.Interval != "month" || !m.Subscription.Live() {
		t.Fatalf("member %+v, err %v", m, err)
	}
	_, err = pool.Exec(ctx, `update users set show_supporter = false where id = $1`, user)
	must(err)
	badge(false)
	_, err = pool.Exec(ctx, `update users set show_supporter = true, supporter_until = now() - interval '1 second' where id = $1`, user)
	must(err)
	badge(false)
	refresh()
	badge(true)
	sub.Status = "canceled"
	refresh()
	badge(false)
}
