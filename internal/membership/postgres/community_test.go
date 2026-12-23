package postgres

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"zencial/internal/communities"
	communitypg "zencial/internal/communities/postgres"
	"zencial/internal/core"
	"zencial/internal/membership"
	"zencial/internal/platform/pg"
)

// Supporters are added once, may leave and return, and lose access when the membership ends; nobody else gets in.
// TEST_DATABASE_URL=postgres://zencial:zencial@localhost:5432/zencial go test ./...
func TestSupporterCommunity(t *testing.T) {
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
	// Another package's test uses the same address, and packages run at the same time.
	lock, err := pool.Acquire(ctx)
	must(err)
	_, err = lock.Exec(ctx, `select pg_advisory_lock(hashtext($1))`, core.SupporterCommunity)
	must(err)
	t.Cleanup(func() { lock.Conn().Close(ctx); lock.Release() })
	slug := core.SupporterCommunity
	var taken bool
	must(pool.QueryRow(ctx, `select exists (select 1 from communities where slug = $1)`, slug).Scan(&taken))
	if taken {
		t.Skip("this database already has the supporters' community")
	}
	sfx := fmt.Sprint(time.Now().UnixNano() % 1e9)
	user := func(name string) (id string) {
		must(pool.QueryRow(ctx, `insert into users (email, handle, display_name) values ($1, $2, 'C') returning id`, name+sfx+"@t.dk", name+"_"+sfx).Scan(&id))
		t.Cleanup(func() { pool.Exec(ctx, `delete from users where id = $1`, id) }) // the admin's community goes too
		return
	}
	admin, fan, mod, other := user("adm"), user("fan"), user("mod"), user("oth")
	_, err = pool.Exec(ctx, `update users set is_admin = true where id = $1`, admin)
	must(err)
	db := pg.New(pool)
	repo, svc := Repo{DB: db}, &communities.Service{Repo: communitypg.Repo{DB: db}}
	denied := func(what, code string, err error) {
		t.Helper()
		var e *core.Error
		if !errors.As(err, &e) || e.Code != code {
			t.Errorf("%s: got %v, want %s", what, err, code)
		}
	}
	name, public := "ezencials", "public"
	for _, s := range []string{slug, "EZencials", "supporters", "stoettemedlemmer"} {
		_, err := svc.Create(ctx, other, s, communities.Fields{Name: &name})
		denied("reserved address "+s, "slug_reserved", err)
	}

	refresh := func(id, sub, status string) membership.Member {
		t.Helper()
		_, err := repo.SetCustomer(ctx, id, "cus_"+id)
		must(err)
		m, _, err := repo.Refresh(ctx, id, func(string) (membership.Subscription, error) {
			return membership.Subscription{ID: sub, Status: status, Interval: "month", StartedAt: time.Now(), PeriodEnd: time.Now().AddDate(0, 1, 0)}, nil
		})
		must(err)
		return m
	}
	if refresh(mod, "sub_early", "active").JoinedCommunity {
		t.Error("joined a community that doesn't exist")
	}
	c, err := svc.Create(ctx, admin, slug, communities.Fields{Name: &name, Visibility: &public})
	must(err)
	if c.Visibility != "private" {
		t.Error("created as public")
	}
	c, err = svc.Update(ctx, admin, "EZENCIALS", communities.Fields{Visibility: &public})
	must(err)
	if c.Visibility != "private" {
		t.Error("made public")
	}

	in := func(id string, want bool) {
		t.Helper()
		if _, role, err := svc.Repo.Role(ctx, id, slug); err != nil || (role != "") != want {
			t.Errorf("role %q, err %v, want member %v", role, err, want)
		}
	}
	for _, s := range []string{slug, "EZENCIALS"} {
		_, err = svc.Join(ctx, other, s)
		denied("not a supporter", "supporters_only", err)
	}
	in(other, false)

	if !refresh(fan, "sub_1", "active").JoinedCommunity {
		t.Error("a new supporter wasn't added")
	}
	in(fan, true)
	_, err = svc.Leave(ctx, fan, slug)
	must(err)
	refresh(fan, "sub_1", "active") // a renewal
	in(fan, false)
	_, err = pool.Exec(ctx, `update users set show_supporter = false where id = $1`, fan) // a hidden badge changes nothing
	must(err)
	_, err = svc.Join(ctx, fan, slug)
	must(err)
	in(fan, true)
	refresh(fan, "sub_1", "past_due") // Stripe is still trying the card
	in(fan, true)
	refresh(fan, "sub_1", "canceled")
	in(fan, false)
	_, err = svc.Join(ctx, fan, slug)
	denied("an ended membership", "supporters_only", err)
	refresh(fan, "sub_2", "active") // bought again
	in(fan, true)

	_, err = svc.Join(ctx, mod, slug)
	must(err)
	must(svc.SetMember(ctx, admin, slug, mod, "moderator"))
	refresh(mod, "sub_early", "canceled")
	in(mod, true)
}
