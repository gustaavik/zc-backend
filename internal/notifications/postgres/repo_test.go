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
	"zencial/internal/platform/pg"
)

// Changing or toggling a reaction must not notify (and push) again; comments always do.
// TEST_DATABASE_URL=postgres://zencial:zencial@localhost:5432/zencial go test ./...
func TestReactionNotifiesOnce(t *testing.T) {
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
	var user, actor string
	must(pool.QueryRow(ctx, `insert into users (email, handle, display_name) values ($1, $2, 'U') returning id`, "nu"+sfx+"@t.dk", "nu_"+sfx).Scan(&user))
	must(pool.QueryRow(ctx, `insert into users (email, handle, display_name) values ($1, $2, 'A') returning id`, "na"+sfx+"@t.dk", "na_"+sfx).Scan(&actor))
	t.Cleanup(func() { pool.Exec(ctx, `delete from users where id in ($1, $2)`, user, actor) })
	r := Repo{DB: pg.New(pool)}
	name, _, err := r.Insert(ctx, user, actor, "reaction", "post", user)
	if err != nil || name != "A" {
		t.Fatalf("first reaction: %q, %v", name, err)
	}
	if _, _, err := r.Insert(ctx, user, actor, "reaction", "post", user); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("second reaction: %v", err)
	}
	if _, _, err := r.Insert(ctx, user, actor, "reaction", "post", actor); err != nil {
		t.Errorf("reaction to another post: %v", err)
	}
	for range 2 {
		if _, _, err := r.Insert(ctx, user, actor, "comment", "post", user); err != nil {
			t.Errorf("comment: %v", err)
		}
	}

	// Withdrawing and inviting again doesn't notify again either; a community invite opens the community.
	var community string
	slug := "nc-" + sfx
	must(pool.QueryRow(ctx, `insert into communities (slug, name, owner_id) values ($1, 'C', $2) returning id`, slug, actor).Scan(&community))
	if _, url, err := r.Insert(ctx, user, actor, "community_invite", "community", community); err != nil || url != "/c/"+slug {
		t.Errorf("community invite: %q, %v", url, err)
	}
	if _, _, err := r.Insert(ctx, user, actor, "community_invite", "community", community); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("second community invite: %v", err)
	}
	ns, err := r.List(ctx, user, core.Page{Limit: 1})
	must(err)
	if len(ns) != 1 || ns[0].Slug == nil || *ns[0].Slug != slug {
		t.Errorf("listed %+v, want slug %s", ns, slug)
	}
}
