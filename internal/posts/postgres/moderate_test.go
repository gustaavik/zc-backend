package postgres_test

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
	"zencial/internal/posts"
	"zencial/internal/posts/postgres"
)

// Blocking a community's owner must not put a member's posts and comments out of the owner's reach, and only there.
// TEST_DATABASE_URL=postgres://zencial:zencial@localhost:5432/zencial go test ./...
func TestBlockedModeratorStillModerates(t *testing.T) {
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
	id := func(sql string, args ...any) (s string) {
		t.Helper()
		if err := pool.QueryRow(ctx, sql+` returning id`, args...).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return
	}
	user := func(n string) string {
		return id(`insert into users (email, handle, display_name) values ($1, $2, 'B')`, n+sfx+"@t.dk", n+"_"+sfx)
	}
	owner, member, pest := user("bo"), user("bm"), user("bp")
	group := id(`insert into communities (slug, name, owner_id) values ($1, 'G', $2)`, "bg-"+sfx, owner)
	t.Cleanup(func() {
		pool.Exec(ctx, `delete from communities where id = $1`, group)
		pool.Exec(ctx, `delete from users where id in ($1, $2, $3)`, owner, member, pest)
	})
	if _, err := pool.Exec(ctx, `with m as (insert into community_members (community_id, user_id, role) values ($1, $2, 'owner'), ($1, $3, 'member'), ($1, $4, 'member'))
		insert into blocks (blocker_id, blocked_id) values ($4, $2), ($4, $3)`, group, owner, member, pest); err != nil {
		t.Fatal(err)
	}
	post := id(`insert into posts (author_id, target_type, target_id, body) values ($1, 'community', $2, 'spam')`, pest, group)
	comment := id(`insert into comments (post_id, author_id, body) values ($1, $2, 'spam')`, post, pest)
	wall := id(`insert into posts (author_id, target_type, target_id, body) values ($1, 'profile', $1, 'mine')`, pest)

	repo := postgres.Repo{DB: pg.New(pool)}
	svc := &posts.Service{Repo: repo}
	for viewer, want := range map[string]int{owner: 1, member: 0} {
		ps, err := repo.ByTarget(ctx, viewer, "community", group, core.Page{Limit: 10})
		cs, err2 := repo.Comments(ctx, viewer, post, nil, 10)
		if err != nil || err2 != nil || len(ps) != want || len(cs) != want {
			t.Errorf("owner %v: %d posts, %d comments, want %d (%v, %v)", viewer == owner, len(ps), len(cs), want, err, err2)
		}
	}
	if ps, err := repo.Feed(ctx, owner, posts.FeedQuery{Page: core.Page{Limit: 10}}); err != nil || len(ps) != 0 {
		t.Errorf("the block should still hold in the feed: %d posts, %v", len(ps), err)
	}
	if _, err := svc.Get(ctx, owner, wall); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("the block should still hold on their profile: %v", err)
	}
	if err := svc.Delete(ctx, member, post); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("member deleting: %v", err)
	}
	if err := svc.DeleteComment(ctx, owner, comment); err != nil {
		t.Errorf("owner deleting the comment: %v", err)
	}
	if err := svc.Delete(ctx, owner, post); err != nil {
		t.Errorf("owner deleting the post: %v", err)
	}
}
