package postgres_test

import (
	"context"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"zencial/internal/auth"
	authpg "zencial/internal/auth/postgres"
	"zencial/internal/gdpr"
	"zencial/internal/gdpr/postgres"
	"zencial/internal/platform/pg"
	"zencial/internal/posts"
	postpg "zencial/internal/posts/postgres"
	userpg "zencial/internal/users/postgres"
)

// A waiting account is logged out and hidden, a login brings it back, and only one that waited long enough is deleted.
// TEST_DATABASE_URL=postgres://zencial:zencial@localhost:5432/zencial go test ./...
func TestDeletion(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close) // after the deletes below, which are cleanups too
	db, sfx := pg.New(pool), fmt.Sprint(time.Now().UnixNano()%1e8)
	id := func(sql string, args ...any) (s string) {
		t.Helper()
		if err := pool.QueryRow(ctx, sql+` returning id`, args...).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	user := func(n string) string {
		u := id(`insert into users (email, handle, display_name) values ($1, $2, 'N')`, "del_"+n+sfx+"@x.dk", "del_"+n+sfx)
		t.Cleanup(func() { pool.Exec(ctx, `delete from users where id = $1`, u) })
		return u
	}
	anna, other, seller := user("anna"), user("other"), user("seller")
	post := id(`insert into posts (author_id, target_type, target_id, body) values ($1::uuid, 'profile', $1::uuid, 'x')`, anna)
	key := "del/" + sfx
	id(`insert into media (owner_id, kind, status, key, mime, size_bytes) values ($1, 'image', 'ready', $2, 'image/webp', 1)`, anna, key)
	t.Cleanup(func() { pool.Exec(ctx, `delete from blob_trash where key = $1`, key) })
	exec(`insert into memberships (user_id, customer_id) values ($1, $2)`, anna, "cus_"+sfx)
	exec(`update users set supporter_until = now() + interval '1 day' where id = $1`, anna)

	repo, sessions := postgres.Repo{DB: db}, &auth.Service{Repo: authpg.Repo{DB: db}}
	check := func(when string, want bool) {
		t.Helper()
		if _, err := (userpg.Repo{DB: db}).Profile(ctx, other, "del_anna"+sfx); (err == nil) != want {
			t.Errorf("%s: profile: %v", when, err)
		}
		if ms, err := (userpg.Repo{DB: db}).Search(ctx, other, "del_anna"+sfx, 10); err != nil || (len(ms) == 1) != want {
			t.Errorf("%s: search: %v, %v", when, ms, err)
		}
		if _, err := (&posts.Service{Repo: postpg.Repo{DB: db}}).Get(ctx, other, post); (err == nil) != want {
			t.Errorf("%s: post: %v", when, err)
		}
		if a, err := repo.Account(ctx, anna); err != nil || a.Waiting == want {
			t.Errorf("%s: account = %+v, %v", when, a, err)
		}
		ws, err := repo.Waiting(ctx)
		if err != nil || slices.ContainsFunc(ws, func(w gdpr.Waiting) bool {
			return w.User.ID == anna && w.User.Handle == "del_anna"+sfx && w.Email == "del_anna"+sfx+"@x.dk"
		}) == want {
			t.Errorf("%s: waiting = %+v, %v", when, ws, err)
		}
	}
	login := func() string {
		t.Helper()
		token, err := sessions.NewSession(ctx, anna)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}

	token := login()
	check("before", true)
	if err := repo.RequestDeletion(ctx, anna); err != nil {
		t.Fatal(err)
	}
	check("waiting", false)
	if who, err := sessions.Authenticate(ctx, token); who != "" || err != nil {
		t.Errorf("still logged in: %q, %v", who, err)
	}
	var left bool
	if err := pool.QueryRow(ctx, `select exists (select 1 from memberships where user_id = $1) or supporter_until is not null
		from users where id = $1`, anna).Scan(&left); err != nil || left {
		t.Errorf("membership left: %v, %v", left, err)
	}

	// A suspended user can't log in, so trying to must not cancel anything.
	exec(`update users set access_revoked_at = now() where id = $1`, anna)
	if _, err := sessions.NewSession(ctx, anna); err == nil {
		t.Error("a suspended user logged in")
	}
	exec(`update users set access_revoked_at = null where id = $1`, anna)
	check("after a refused login", false)
	login()
	check("restored", true)

	exists := func(u string) (ok bool) {
		t.Helper()
		if err := pool.QueryRow(ctx, `select exists (select 1 from users where id = $1)`, u).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return
	}
	waited := func(u string, days int) {
		exec(`update users set deletion_requested_at = now() - make_interval(days => $2) where id = $1`, u, days)
	}
	purge := func() {
		t.Helper()
		if _, err := repo.Purge(ctx, time.Now().Add(-gdpr.Grace)); err != nil {
			t.Fatal(err)
		}
	}
	listing := id(`insert into listings (seller_id, title, price_minor) values ($1, 'x', 100)`, seller)
	order := id(`insert into orders (listing_id, buyer_id, seller_id, title, amount_minor, fee_minor, currency) values ($1, $2, $3, 'x', 100, 0, 'DKK')`, listing, other, seller)
	id(`insert into order_events (order_id, status) values ($1, 'pending')`, order)
	t.Cleanup(func() { pool.Exec(ctx, `delete from orders where id = $1`, order) })
	waited(anna, 6)
	waited(seller, 8)
	purge()
	if !exists(anna) || !exists(other) || !exists(seller) {
		t.Fatal("deleted too early, an active user, or one with an open order")
	}
	waited(anna, 8)
	purge()
	if exists(anna) {
		t.Fatal("not deleted after the wait")
	}
	var trashed bool
	if err := pool.QueryRow(ctx, `select exists (select 1 from blob_trash where key = $1)`, key).Scan(&trashed); err != nil || !trashed {
		t.Fatalf("file not queued for deletion: %v", err)
	}
}
