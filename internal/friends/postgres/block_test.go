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
	"zencial/internal/events"
	eventpg "zencial/internal/events/postgres"
	"zencial/internal/friends"
	"zencial/internal/friends/postgres"
	"zencial/internal/marketplace"
	marketpg "zencial/internal/marketplace/postgres"
	"zencial/internal/messages"
	messagepg "zencial/internal/messages/postgres"
	notifypg "zencial/internal/notifications/postgres"
	"zencial/internal/platform/pg"
	"zencial/internal/posts"
	postpg "zencial/internal/posts/postgres"
	userpg "zencial/internal/users/postgres"
)

type quiet struct{}

func (quiet) Notify(context.Context, string, string, string, string, string) {}
func (quiet) Message(string, messages.Message)                               {}
func (quiet) Reaction(string, messages.ReactionEvent)                        {}

// A block hides two people from each other everywhere, whoever made it, and unblocking brings it all back but the friendship.
// TEST_DATABASE_URL=postgres://zencial:zencial@localhost:5432/zencial go test ./...
func TestBlock(t *testing.T) {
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
	db := pg.New(pool)
	word := fmt.Sprintf("blk%d", time.Now().UnixNano()%1e8)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	id := func(sql string, args ...any) (s string) {
		t.Helper()
		must(pool.QueryRow(ctx, sql+` returning id`, args...).Scan(&s))
		return
	}
	user := func(n string, admin bool) string {
		u := id(`insert into users (email, handle, display_name, is_admin) values ($1, $2, 'N', $3)`, n+word+"@x.dk", n+word, admin)
		t.Cleanup(func() { pool.Exec(ctx, `delete from users where id = $1`, u) })
		return u
	}
	a, b, c, admin := user("a_", false), user("b_", false), user("c_", false), user("adm_", true)
	handle := map[string]string{a: "a_" + word, b: "b_" + word}
	post := map[string]string{}
	for _, u := range []string{a, b, c} {
		post[u] = id(`insert into posts (author_id, target_type, target_id, body) values ($1::uuid, 'profile', $1::uuid, $2)`, u, word)
	}
	listing := map[string]string{}
	for _, u := range []string{a, b} {
		id(`insert into comments (post_id, author_id, body) values ($1, $2, 'x')`, post[c], u)
		listing[u] = id(`insert into listings (seller_id, title, price_minor) values ($1, $2, 100)`, u, word)
		id(`insert into events (host_id, title, starts_at) values ($1, $2, now() + interval '1 day')`, u, word)
	}
	for _, p := range [][2]string{{a, b}, {a, c}, {b, c}} {
		_, err := pool.Exec(ctx, `insert into friendships (requester_id, addressee_id, status) values ($1, $2, 'accepted')`, p[0], p[1])
		must(err)
	}
	repo := postgres.Repo{DB: db}
	svc := &friends.Service{Repo: repo, Notify: quiet{}}
	postRepo, people, eventRepo, market, notes := postpg.Repo{DB: db}, userpg.Repo{DB: db}, eventpg.Repo{DB: db}, marketpg.Listings{DB: db}, notifypg.Repo{DB: db}
	chat := &messages.Service{Repo: messagepg.Repo{DB: db}, Live: quiet{}}
	conv, err := chat.Open(ctx, a, []string{b})
	must(err)
	group, err := chat.Open(ctx, a, []string{b, c})
	must(err)
	t.Cleanup(func() { pool.Exec(ctx, `delete from conversations where id in ($1, $2)`, conv.ID, group.ID) })
	msg, err := chat.Send(ctx, a, conv.ID, messages.Outgoing{Body: "hi"})
	must(err)

	page := core.Page{Limit: 50}
	// sees checks every place me could meet them: all of them, or none.
	sees := func(when string, me, them string, want bool) {
		t.Helper()
		check := func(what string, got bool, err error) {
			t.Helper()
			if err != nil && !errors.Is(err, core.ErrNotFound) {
				t.Errorf("%s: %s: %v", when, what, err)
			} else if got != want {
				t.Errorf("%s: %s = %v, want %v", when, what, got, want)
			}
		}
		byThem := func(ps []posts.Post) bool {
			for _, p := range ps {
				if p.Author.ID == them {
					return true
				}
			}
			return false
		}
		has := func(us []core.UserRef) bool {
			for _, u := range us {
				if u.ID == them {
					return true
				}
			}
			return false
		}
		ps, err := postRepo.Search(ctx, me, word, 50)
		check("post search", byThem(ps), err)
		ps, err = postRepo.ByTarget(ctx, me, "profile", them, page)
		check("profile posts", byThem(ps), err)
		m, err := postRepo.Meta(ctx, me, post[them])
		check("opening a post", m.Visible, err)
		cs, err := postRepo.Comments(ctx, me, post[c], nil, 50)
		found := false
		for _, x := range cs {
			found = found || x.Author.ID == them
		}
		check("comments", found, err)
		_, err = people.Profile(ctx, me, handle[them])
		check("profile", err == nil, err)
		ms, err := people.Search(ctx, me, handle[them], 10)
		check("people search", len(ms) == 1, err)
		fs, err := repo.Friends(ctx, me, c)
		check("a friend's friends", has(fs), err)
		es, err := eventRepo.Search(ctx, me, word, 50)
		found = false
		for _, e := range es {
			found = found || e.Host.ID == them
		}
		check("event search", found, err)
		es, err = eventRepo.List(ctx, me, events.ListQuery{Limit: 100, Q: word})
		found = false
		for _, e := range es {
			found = found || e.Host.ID == them
		}
		check("events", found, err)
		ls, err := market.Search(ctx, me, word, 50)
		found = false
		for _, l := range ls {
			found = found || l.Seller.ID == them
		}
		check("listing search", found, err)
		ls, err = market.List(ctx, marketplace.ListingQuery{Q: word, Viewer: me, Max: 1000, Page: page})
		found = false
		for _, l := range ls {
			found = found || l.Seller.ID == them
		}
		check("listings", found, err)
		_, err = market.Get(ctx, me, listing[them])
		check("a listing by its link", err == nil, err)
		_, _, err = notes.Insert(ctx, me, them, "mention", "post", post[c])
		check("being notified", err == nil, err)
		ok, err := repo.TakesRequests(ctx, me, them)
		check("friend requests", ok, err)
		_, err = chat.Open(ctx, me, []string{them})
		check("opening a conversation", err == nil, ignoreBlocked(err))
		_, err = chat.Send(ctx, me, conv.ID, messages.Outgoing{Body: "x"})
		check("messaging", err == nil, ignoreBlocked(err))
		err = chat.React(ctx, me, msg.ID, messages.Reaction{Emoji: "👍"})
		check("reacting to a message", err == nil, ignoreBlocked(err))
		ns, err := notes.List(ctx, me, page)
		found = false
		for _, n := range ns {
			found = found || n.Actor != nil && n.Actor.ID == them
		}
		check("old notifications", found, err)
	}

	sees("before", a, b, true)
	sees("before", b, a, true)
	if err := svc.Block(ctx, a, admin); err == nil {
		t.Error("an admin could be blocked")
	}
	must(svc.Block(ctx, a, b))
	must(svc.Block(ctx, a, b)) // again changes nothing
	sees("the one who blocked", a, b, false)
	sees("the one blocked", b, a, false)
	if ms, err := chat.Messages(ctx, b, conv.ID, page); err != nil || len(ms) == 0 {
		t.Errorf("the old conversation should stay readable: %v", err)
	}
	if _, err := chat.Send(ctx, b, group.ID, messages.Outgoing{Body: "x"}); err != nil {
		t.Errorf("groups should keep working: %v", err)
	}
	if us, err := svc.Blocks(ctx, a); err != nil || len(us) != 1 || us[0].ID != b {
		t.Errorf("blocks = %v, %v", us, err)
	}
	must(svc.Unblock(ctx, b, a)) // not theirs to lift
	sees("after the blocked one tried to unblock", b, a, false)
	must(svc.Unblock(ctx, a, b))
	sees("unblocked", a, b, true)
	sees("unblocked", b, a, true)
	if fs, _ := repo.Friends(ctx, a, a); len(fs) != 1 || fs[0].ID != c {
		t.Errorf("the friendship should have ended: %v", fs)
	}
}

func ignoreBlocked(err error) error {
	var e *core.Error
	if errors.As(err, &e) && e.Code == "blocked" {
		return nil
	}
	return err
}
