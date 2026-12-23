package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"zencial/internal/core"
	notificationpg "zencial/internal/notifications/postgres"
	"zencial/internal/platform/pg"
	"zencial/internal/posts"
	"zencial/internal/posts/postgres"
)

type notifier chan string

func (n notifier) Notify(_ context.Context, user, actor, kind, stype, id string) {
	n <- fmt.Sprint(user, actor, kind, stype, id)
}

// Polls by those who run the supporters' community are announced to it; members get one vote each, which they can change until it ends.
// TEST_DATABASE_URL=postgres://zencial:zencial@localhost:5432/zencial go test ./...
func TestPolls(t *testing.T) {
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
	sfx := fmt.Sprint(time.Now().UnixNano() % 1e9)
	user := func(name string) (id string) {
		must(pool.QueryRow(ctx, `insert into users (email, handle, display_name) values ($1, $2, 'P') returning id`, name+sfx+"@t.dk", name+"_"+sfx).Scan(&id))
		t.Cleanup(func() { pool.Exec(ctx, `delete from users where id = $1`, id) })
		return
	}
	owner, fan, other := user("own"), user("fan"), user("oth")
	community := func(slug string) (id string) {
		must(pool.QueryRow(ctx, `insert into communities (slug, name, visibility, owner_id) values ($1, 'P', 'private', $2)
			on conflict do nothing returning id`, slug, owner).Scan(&id))
		_, err := pool.Exec(ctx, `insert into community_members (community_id, user_id, role) values ($1, $2, 'owner'), ($1, $3, 'member')`, id, owner, fan)
		must(err)
		return
	}
	var taken bool
	must(pool.QueryRow(ctx, `select exists (select 1 from communities where slug = $1)`, core.SupporterCommunity).Scan(&taken))
	if taken {
		t.Skip("this database already has the supporters' community")
	}
	club, plain := community(core.SupporterCommunity), community("plain-"+sfx)

	told := make(notifier, 10)
	svc := &posts.Service{Repo: postgres.Repo{DB: pg.New(pool)}, Notify: told}
	create := func(by, target string, options ...string) (posts.Post, error) {
		return svc.Create(ctx, posts.NewPost{AuthorID: by, TargetType: "community", TargetID: target, Body: "Hvad nu?",
			Poll: &posts.NewPoll{Options: options, Days: 7}})
	}
	if _, err := create(other, plain, "A", "B"); !errors.Is(err, core.ErrForbidden) {
		t.Errorf("poll by a non-member: %v", err)
	}
	pending := user("pen") // hasn't been let in, so isn't told
	_, err = pool.Exec(ctx, `insert into community_members (community_id, user_id, status) values ($1, $2, 'pending')`, club, pending)
	must(err)
	p, err := create(owner, club, "Mørkt tema", " Grupper ", "Kalender")
	must(err)
	select {
	case got := <-told:
		if want := fmt.Sprint(fan, owner, "poll", "post", p.ID); got != want {
			t.Errorf("told %s, want %s", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Error("the member wasn't told about the poll")
	}
	if p.Poll == nil || !reflect.DeepEqual(p.Poll.Options, []string{"Mørkt tema", "Grupper", "Kalender"}) || p.Poll.ShowsResults() {
		t.Fatalf("poll %+v", p.Poll)
	}

	due := func(kind string, want ...string) {
		t.Helper()
		notices, err := svc.Repo.PollNotices(ctx)
		must(err)
		var got []string
		for _, r := range notices {
			if r.PostID == p.ID && r.Kind == kind { // other tests share the database
				got = append(got, r.UserID)
			}
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s due to %v, want %v", kind, got, want)
		}
	}
	late := user("lat")
	_, err = pool.Exec(ctx, `insert into community_members (community_id, user_id) values ($1, $2)`, club, late)
	must(err)
	due("poll_ending") // a week left
	_, err = pool.Exec(ctx, `update polls set ends_at = now() + interval '23 hours' where post_id = $1`, p.ID)
	must(err)
	due("poll_ending", fan, late) // not the author, nor someone who isn't let in
	_, _, err = notificationpg.Repo{DB: pg.New(pool)}.Insert(ctx, late, owner, "poll_ending", "post", p.ID)
	must(err)
	due("poll_ending", fan)

	votes := func(p posts.Post, choice int, want ...int) {
		t.Helper()
		if !reflect.DeepEqual(p.Poll.Votes, want) || p.Poll.MyChoice == nil || *p.Poll.MyChoice != choice {
			t.Errorf("poll %+v, want votes %v and choice %d", p.Poll, want, choice)
		}
	}
	p, err = svc.Vote(ctx, fan, p.ID, 2)
	must(err)
	votes(p, 2, 0, 0, 1)
	due("poll_ending") // voted, or already told
	p, err = svc.Vote(ctx, owner, p.ID, 0)
	must(err)
	votes(p, 0, 1, 0, 1)
	p, err = svc.Vote(ctx, fan, p.ID, 0) // changed, not added
	must(err)
	votes(p, 0, 2, 0, 0)

	if _, err := svc.Vote(ctx, other, p.ID, 0); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("vote by a non-member: %v", err)
	}
	code := func(err error) string {
		var e *core.Error
		errors.As(err, &e)
		if e == nil {
			return fmt.Sprint(err)
		}
		return e.Code
	}
	for _, choice := range []int{-1, 3} {
		if _, err := svc.Vote(ctx, fan, p.ID, choice); code(err) != "poll_choice_invalid" {
			t.Errorf("choice %d: %v", choice, err)
		}
	}
	_, err = pool.Exec(ctx, `update polls set ends_at = now() where post_id = $1`, p.ID)
	must(err)
	due("poll_ending")
	due("poll_result", owner, fan, late)
	inbox := notificationpg.Repo{DB: pg.New(pool)}
	winner, _, err := inbox.Insert(ctx, fan, owner, "poll_result", "post", p.ID)
	must(err)
	if winner != "Mørkt tema" {
		t.Errorf("winner %q", winner)
	}
	due("poll_result", owner, late)
	_, err = pool.Exec(ctx, `update poll_votes set choice = 2 where post_id = $1 and user_id = $2`, p.ID, fan)
	must(err)
	ns, err := inbox.List(ctx, fan, core.Page{Limit: 1})
	must(err)
	if len(ns) != 1 || ns[0].Winner == nil || *ns[0].Winner != "Mørkt tema, Kalender" {
		t.Errorf("tie: %+v", ns)
	}
	_, err = pool.Exec(ctx, `update poll_votes set choice = 0 where post_id = $1`, p.ID)
	must(err)
	if _, err := svc.Vote(ctx, fan, p.ID, 1); code(err) != "poll_closed" {
		t.Errorf("vote after the end: %v", err)
	}
	p, err = svc.Get(ctx, fan, p.ID)
	must(err)
	votes(p, 0, 2, 0, 0)
	if !p.Poll.Closed {
		t.Error("still open")
	}
	if len(told) > 0 {
		t.Errorf("also told %s", <-told)
	}
	must(svc.Delete(ctx, owner, p.ID))
	var left int
	must(pool.QueryRow(ctx, `select count(*) from poll_votes where post_id = $1`, p.ID).Scan(&left))
	if left != 0 {
		t.Errorf("%d votes left after deleting the poll", left)
	}
}

// Anyone who may post somewhere can make a poll there. Nobody is told until it ends; then its author and voters are.
func TestUnannouncedPolls(t *testing.T) {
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
	user := func(name string) (id string) {
		must(pool.QueryRow(ctx, `insert into users (email, handle, display_name) values ($1, $2, 'P') returning id`, name+sfx+"@t.dk", name+"_"+sfx).Scan(&id))
		t.Cleanup(func() { pool.Exec(ctx, `delete from users where id = $1`, id) })
		return
	}
	owner, author, voter, left, silent := user("uow"), user("uau"), user("uvo"), user("ule"), user("usi")
	var group, event string
	must(pool.QueryRow(ctx, `insert into communities (slug, name, visibility, owner_id) values ($1, 'P', 'private', $2) returning id`, "polls-"+sfx, owner).Scan(&group))
	_, err = pool.Exec(ctx, `insert into community_members (community_id, user_id, role) select $1, u, case when u = $2 then 'owner' else 'member' end
		from unnest($3::uuid[]) u`, group, owner, []string{owner, author, voter, left, silent})
	must(err)
	must(pool.QueryRow(ctx, `insert into events (host_id, title, starts_at) values ($1, 'P', now()) returning id`, owner).Scan(&event))

	told := make(notifier, 10)
	repo := postgres.Repo{DB: pg.New(pool)}
	svc := &posts.Service{Repo: repo, Notify: told}
	due := func(post string) (got []string) {
		t.Helper()
		notices, err := repo.PollNotices(ctx)
		must(err)
		for _, n := range notices {
			if n.PostID == post {
				got = append(got, n.Kind+" "+n.UserID)
			}
		}
		slices.Sort(got)
		return
	}
	for ttype, tid := range map[string]string{"profile": author, "community": group, "event": event} {
		p, err := svc.Create(ctx, posts.NewPost{AuthorID: author, TargetType: ttype, TargetID: tid, Body: "Hvad nu?",
			Poll: &posts.NewPoll{Options: []string{"A", "B"}, Days: 1}})
		must(err)
		if ok, err := repo.AnnouncesPoll(ctx, author, ttype, tid); ok || err != nil {
			t.Errorf("%s poll announced: %v %v", ttype, ok, err)
		}
		_, err = pool.Exec(ctx, `update polls set ends_at = now() + interval '1 hour' where post_id = $1`, p.ID)
		must(err)
		if got := due(p.ID); len(got) > 0 {
			t.Errorf("%s: due before the end: %v", ttype, got)
		}
		voters := []string{voter}
		if ttype == "community" {
			voters = append(voters, left)
		}
		for _, v := range voters {
			_, err = svc.Vote(ctx, v, p.ID, 1)
			must(err)
		}
		if ttype == "community" { // no longer sees the post, so isn't told the result
			_, err = pool.Exec(ctx, `delete from community_members where community_id = $1 and user_id = $2`, group, left)
			must(err)
		}
		_, err = pool.Exec(ctx, `update polls set ends_at = now() where post_id = $1`, p.ID)
		must(err)
		want := []string{"poll_result " + author, "poll_result " + voter}
		slices.Sort(want)
		if got := due(p.ID); !slices.Equal(got, want) {
			t.Errorf("%s: due %v, want %v", ttype, got, want)
		}
	}
	if len(told) > 0 {
		t.Errorf("told %s", <-told)
	}
}
