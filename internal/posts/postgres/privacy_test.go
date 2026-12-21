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
	friendspg "zencial/internal/friends/postgres"
	"zencial/internal/platform/pg"
	"zencial/internal/posts"
	"zencial/internal/posts/postgres"
	userspg "zencial/internal/users/postgres"
)

// Profile privacy settings hide posts, friends and location from owner / friend / stranger as chosen.
// TEST_DATABASE_URL=postgres://zencial:zencial@localhost:5432/zencial go test ./...
func TestProfilePrivacy(t *testing.T) {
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
	db := pg.New(pool)
	sfx := fmt.Sprint(time.Now().UnixNano() % 1e9)
	ids := map[string]string{}
	for _, n := range []string{"owner", "friend", "stranger", "fof"} {
		var id string
		must(pool.QueryRow(ctx, `insert into users (email, handle, display_name, location) values ($1, $2, 'X', 'Aarhus') returning id`,
			n+sfx+"@t.dk", n[:3]+"_"+sfx).Scan(&id))
		ids[n] = id
	}
	t.Cleanup(func() {
		pool.Exec(ctx, `delete from users where id in ($1, $2, $3, $4)`, ids["owner"], ids["friend"], ids["stranger"], ids["fof"])
	})
	_, err = pool.Exec(ctx, `insert into friendships (requester_id, addressee_id, status) values ($1, $2, 'accepted'), ($2, $3, 'accepted')`,
		ids["owner"], ids["friend"], ids["fof"])
	must(err)
	var post, share string
	must(pool.QueryRow(ctx, `insert into posts (author_id, target_type, target_id, body) values ($1, 'profile', $1, 'hej') returning id`, ids["owner"]).Scan(&post))
	// The friend reshares it to their own wall while it's still public.
	must(pool.QueryRow(ctx, `insert into posts (author_id, target_type, target_id, shared_post_id) values ($1, 'profile', $1, $2) returning id`, ids["friend"], post).Scan(&share))

	svc := &posts.Service{Repo: postgres.Repo{DB: db}}
	urepo, frepo := userspg.Repo{DB: db}, friendspg.Repo{DB: db}
	handle := "own_" + sfx

	for _, level := range []string{"everyone", "friends", "only_me"} {
		_, err := pool.Exec(ctx, `update users set posts_visibility = $2, friends_visibility = $2, location_visibility = $2 where id = $1`, ids["owner"], level)
		must(err)
		want := map[string]bool{"owner": true, "friend": level != "only_me", "stranger": level == "everyone"}
		for viewer, ok := range want {
			_, getErr := svc.Get(ctx, ids[viewer], post)
			if getErr != nil && !errors.Is(getErr, core.ErrNotFound) {
				t.Fatal(getErr)
			}
			wall, err := svc.ByTarget(ctx, ids[viewer], "profile", ids["owner"], core.Page{Limit: 10})
			must(err)
			p, err := urepo.Profile(ctx, ids[viewer], handle)
			must(err)
			fs, err := frepo.Friends(ctx, ids[viewer], ids["owner"])
			must(err)
			sh, err := svc.Get(ctx, ids[viewer], share)
			must(err)
			got := map[string]bool{"get": getErr == nil, "wall": len(wall) == 1, "location": p.Location == "Aarhus",
				"can_see_posts": p.CanSeePosts, "friends": len(fs) == 1, "can_see_friends": p.CanSeeFriends, "shared": sh.Shared != nil}
			for what, g := range got {
				if g != ok {
					t.Errorf("%s at %s: %s sees %s = %v, want %v", viewer, level, viewer, what, g, ok)
				}
			}
		}
		// Only public profile posts can be shared again.
		m, err := svc.Get(ctx, ids["owner"], post)
		must(err)
		if m.Shareable != (level == "everyone") {
			t.Errorf("at %s shareable = %v", level, m.Shareable)
		}
	}

	// Friend requests: fof shares a friend with owner, stranger doesn't.
	for level, want := range map[string]string{"everyone": "[true true]", "friends_of_friends": "[true false]", "nobody": "[false false]"} {
		_, err := pool.Exec(ctx, `update users set requests_from = $2 where id = $1`, ids["owner"], level)
		must(err)
		var got []bool
		for _, v := range []string{"fof", "stranger"} {
			ok, err := frepo.TakesRequests(ctx, ids[v], ids["owner"])
			must(err)
			p, err := urepo.Profile(ctx, ids[v], handle)
			must(err)
			if p.AcceptsRequests != ok {
				t.Errorf("%s at %s: profile says %v, repo %v", v, level, p.AcceptsRequests, ok)
			}
			got = append(got, ok)
		}
		if fmt.Sprint(got) != want {
			t.Errorf("requests_from %s: fof, stranger may ask = %v, want %s", level, got, want)
		}
	}
}
