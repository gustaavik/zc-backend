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

// A post in a private community is visible to its members only, on every read path.
// TEST_DATABASE_URL=postgres://zencial:zencial@localhost:5432/zencial go test ./...
func TestPrivateCommunityPostsStayPrivate(t *testing.T) {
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
	word := "hemmelig" + sfx // unique, so search finds only this post
	var member, outsider, community, post string
	must(pool.QueryRow(ctx, `insert into users (email, handle, display_name) values ($1, $2, 'M') returning id`, "m"+sfx+"@t.dk", "m_"+sfx).Scan(&member))
	must(pool.QueryRow(ctx, `insert into users (email, handle, display_name) values ($1, $2, 'O') returning id`, "o"+sfx+"@t.dk", "o_"+sfx).Scan(&outsider))
	t.Cleanup(func() { pool.Exec(ctx, `delete from users where id in ($1, $2)`, member, outsider) })
	must(pool.QueryRow(ctx, `insert into communities (slug, name, owner_id, visibility) values ($1, 'Lukket', $2, 'private') returning id`, "lukket-"+sfx, member).Scan(&community))
	_, err = pool.Exec(ctx, `insert into community_members (community_id, user_id, role) values ($1, $2, 'owner')`, community, member)
	must(err)
	must(pool.QueryRow(ctx, `insert into posts (author_id, target_type, target_id, body) values ($1, 'community', $2, $3) returning id`, member, community, word).Scan(&post))

	svc := &posts.Service{Repo: postgres.Repo{DB: pg.New(pool)}}
	page := core.Page{Limit: 50}
	seen := func(viewer string) (out []string) {
		if _, err := svc.Get(ctx, viewer, post); err == nil {
			out = append(out, "get")
		} else if !errors.Is(err, core.ErrNotFound) {
			t.Fatal(err)
		}
		lists := map[string]func() ([]posts.Post, error){
			"target": func() ([]posts.Post, error) { return svc.ByTarget(ctx, viewer, "community", community, page) },
			"search": func() ([]posts.Post, error) { return postgres.Repo{DB: pg.New(pool)}.Search(ctx, viewer, word, 10) },
			"feed":   func() ([]posts.Post, error) { return svc.Feed(ctx, viewer, posts.FeedQuery{Page: page}) },
			"top":    func() ([]posts.Post, error) { return svc.Feed(ctx, viewer, posts.FeedQuery{Top: true, Page: page}) },
		}
		for _, name := range []string{"target", "search", "feed", "top"} {
			ps, err := lists[name]()
			must(err)
			for _, p := range ps {
				if p.ID == post {
					out = append(out, name)
				}
			}
		}
		return out
	}
	if got := fmt.Sprint(seen(member)); got != "[get target search feed top]" {
		t.Errorf("member sees %s", got)
	}
	if got := seen(outsider); len(got) > 0 {
		t.Errorf("outsider sees the private post via %v", got)
	}

	// Deleting the community (owner leaves the site, or an admin removes it) must not make its posts public.
	_, err = pool.Exec(ctx, `delete from communities where id = $1`, community)
	must(err)
	if got := seen(outsider); len(got) > 0 {
		t.Errorf("outsider sees a deleted private community's post via %v", got)
	}
}
