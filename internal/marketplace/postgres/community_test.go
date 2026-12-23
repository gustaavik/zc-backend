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
	"zencial/internal/marketplace"
	"zencial/internal/marketplace/postgres"
	moderationpg "zencial/internal/moderation/postgres"
	"zencial/internal/platform/pg"
	"zencial/internal/posts"
	postspg "zencial/internal/posts/postgres"
)

// Only members can list in groups, a private group's listings are for its members only, and each group
// gets a post for the listing that lives in members' feeds until the listing is deleted.
// TEST_DATABASE_URL=postgres://zencial:zencial@localhost:5432/zencial go test ./...
func TestGroupListings(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	sfx := fmt.Sprint(time.Now().UnixNano() % 1e9)
	var member, outsider, group, open string
	must(pool.QueryRow(ctx, `insert into users (email, handle, display_name) values ($1, $2, 'M') returning id`, "m"+sfx+"@t.dk", "m_"+sfx).Scan(&member))
	must(pool.QueryRow(ctx, `insert into users (email, handle, display_name) values ($1, $2, 'O') returning id`, "o"+sfx+"@t.dk", "o_"+sfx).Scan(&outsider))
	t.Cleanup(func() { pool.Exec(ctx, `delete from users where id in ($1, $2)`, member, outsider) })
	must(pool.QueryRow(ctx, `insert into communities (slug, name, owner_id, visibility) values ($1, 'Lukket', $2, 'private') returning id`, "lk-"+sfx, member).Scan(&group))
	must(pool.QueryRow(ctx, `insert into communities (slug, name, owner_id) values ($1, 'Åben', $2) returning id`, "ab-"+sfx, member).Scan(&open))
	t.Cleanup(func() { pool.Exec(ctx, `delete from communities where id in ($1, $2)`, group, open) })
	_, err = pool.Exec(ctx, `insert into community_members (community_id, user_id, role) values ($1, $3, 'owner'), ($2, $3, 'owner')`, group, open, member)
	must(err)

	svc := &marketplace.ListingService{Repo: postgres.Listings{DB: pg.New(pool)}}
	title, price := "Cykel", int64(100)
	f := marketplace.ListingFields{Title: &title, PriceMinor: &price, CommunityIDs: []string{group, open, group}}
	if _, err := svc.Create(ctx, outsider, f); !errors.Is(err, core.ErrForbidden) {
		t.Fatalf("outsider listing in groups: got %v", err)
	}
	l, err := svc.Create(ctx, member, f)
	must(err)
	if len(l.Communities) != 2 {
		t.Fatalf("communities = %v, want %s and %s", l.Communities, group, open)
	}
	// The outsider sees only the public group on the listing.
	if got, err := svc.Get(ctx, outsider, l.ID); err != nil || len(got.Communities) != 1 || got.Communities[0].ID != open {
		t.Errorf("outsider sees groups %v (%v), want only %s", got.Communities, err, open)
	}
	for _, c := range []struct {
		group, viewer string
		want          int
	}{{group, member, 1}, {group, outsider, 0}, {open, outsider, 1}} {
		ls, err := svc.List(ctx, marketplace.ListingQuery{Community: c.group, Viewer: c.viewer, Page: core.Page{Limit: 10}})
		must(err)
		if len(ls) != c.want {
			t.Errorf("group %s, viewer %s: %d listings, want %d", c.group, c.viewer, len(ls), c.want)
		}
	}

	feed := postspg.Repo{DB: pg.New(pool)}
	inFeed := func(viewer string) int {
		ps, err := feed.Feed(ctx, viewer, posts.FeedQuery{Page: core.Page{Limit: 50}})
		must(err)
		n := 0
		for _, p := range ps {
			if p.Listing != nil && p.Listing.ID == l.ID {
				n++
			}
		}
		return n
	}
	if n := inFeed(member); n != 2 {
		t.Errorf("member's feed has %d listing posts, want 2", n)
	}
	ps, err := feed.ByTarget(ctx, outsider, "community", group, core.Page{Limit: 10})
	must(err)
	if len(ps) != 0 {
		t.Errorf("outsider sees %d posts in the private group", len(ps))
	}
	must(svc.Delete(ctx, member, l.ID))
	if n := inFeed(member); n != 0 {
		t.Errorf("after delete, member's feed has %d listing posts", n)
	}

	// Removed by a moderator, its posts go too instead of staying behind empty.
	l, err = svc.Create(ctx, member, f)
	must(err)
	_, err = moderationpg.Repo{DB: pg.New(pool)}.Remove(ctx, "listing", l.ID)
	must(err)
	if ps, err := feed.ByTarget(ctx, member, "community", group, core.Page{Limit: 10}); err != nil || len(ps) != 0 {
		t.Errorf("after moderation, the group has %d posts (%v)", len(ps), err)
	}

	// A deleted post lets go of its media, so the orphan cleanup can remove the files.
	var media, post string
	must(pool.QueryRow(ctx, `insert into media (owner_id, kind, status, mime, key, size_bytes) values ($1, 'image', 'ready', 'image/webp', $2, 1) returning id`, member, "k"+sfx).Scan(&media))
	must(pool.QueryRow(ctx, `insert into posts (author_id, target_type, target_id) values ($1, 'profile', $1) returning id`, member).Scan(&post))
	_, err = pool.Exec(ctx, `insert into post_media (post_id, media_id, position) values ($1, $2, 0)`, post, media)
	must(err)
	must(feed.Delete(ctx, post))
	var held bool
	must(pool.QueryRow(ctx, `select exists (select 1 from post_media where media_id = $1)`, media).Scan(&held))
	if held {
		t.Error("deleted post still holds its media")
	}
}
