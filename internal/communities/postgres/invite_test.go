package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"zencial/internal/communities"
	"zencial/internal/communities/postgres"
	"zencial/internal/core"
	"zencial/internal/platform/pg"
)

type notes []string

func (n *notes) Notify(_ context.Context, user, _, kind, _, _ string) { *n = append(*n, kind+":"+user) }

// An invite skips approval only while its sender moderates the community, and only once.
// TEST_DATABASE_URL=postgres://zencial:zencial@localhost:5432/zencial go test ./...
func TestCommunityInvites(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close) // runs after the cleanup below, unlike a defer
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	sfx := fmt.Sprint(time.Now().UnixNano() % 1e9)
	ids := map[string]string{}
	for _, n := range []string{"owner", "member", "friend", "pal", "stranger"} {
		var id string
		must(pool.QueryRow(ctx, `insert into users (email, handle, display_name) values ($1, $2, 'X') returning id`,
			"i"+n+sfx+"@t.dk", "i"+n[:3]+"_"+sfx).Scan(&id))
		ids[n] = id
	}
	slug := "invite-" + sfx
	t.Cleanup(func() {
		pool.Exec(ctx, `delete from communities where slug = $1`, slug)
		for _, id := range ids {
			pool.Exec(ctx, `delete from users where id = $1`, id)
		}
	})
	befriend := func(a, b string) {
		_, err := pool.Exec(ctx, `insert into friendships (requester_id, addressee_id, status) values ($1, $2, 'accepted')`, ids[a], ids[b])
		must(err)
	}
	befriend("owner", "friend")
	befriend("member", "friend")
	befriend("pal", "member")

	var sent notes
	svc := &communities.Service{Repo: postgres.Repo{DB: pg.New(pool)}, Notify: &sent}
	name, private := "Invitation", "private"
	_, err = svc.Create(ctx, ids["owner"], slug, communities.Fields{Name: &name})
	must(err)
	_, err = svc.Join(ctx, ids["member"], slug)
	must(err)
	forbidden := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, core.ErrForbidden) {
			t.Errorf("%s: got %v, want forbidden", what, err)
		}
	}
	join := func(n, want string) {
		t.Helper()
		c, err := svc.Join(ctx, ids[n], slug)
		must(err)
		if c.MyRole == nil || *c.MyRole != want {
			t.Errorf("%s joined as %v, want %s", n, c.MyRole, want)
		}
	}

	// Public: a member invites friends, not strangers, and each is notified once.
	for range 2 {
		cs, err := svc.Invite(ctx, ids["member"], slug, []string{ids["friend"], ids["pal"], ids["stranger"], ids["owner"]})
		must(err)
		if len(cs) != 2 || !cs[0].Invited || !cs[1].Invited {
			t.Errorf("candidates = %+v, want the two invited friends", cs)
		}
	}
	if len(sent) != 2 {
		t.Errorf("notified %v, want friend and pal once", sent)
	}
	_, err = svc.Invite(ctx, ids["stranger"], slug, []string{ids["friend"]})
	forbidden("outsider invites", err)

	// Private: only moderators invite, and the member's earlier invite no longer opens the door.
	_, err = svc.Update(ctx, ids["owner"], slug, communities.Fields{Visibility: &private})
	must(err)
	_, err = svc.Invite(ctx, ids["member"], slug, []string{ids["friend"]})
	forbidden("member invites to a private community", err)
	_, err = svc.Candidates(ctx, ids["member"], slug)
	forbidden("member lists candidates of a private community", err)
	join("pal", "pending")

	_, err = svc.Invite(ctx, ids["owner"], slug, []string{ids["friend"]})
	must(err)
	if c, err := svc.Get(ctx, ids["friend"], slug); err != nil || !c.Invited {
		t.Errorf("invited = %v, %v", c.Invited, err)
	}
	must(svc.Uninvite(ctx, ids["member"], slug, ids["friend"])) // own invite only
	if c, _ := svc.Get(ctx, ids["friend"], slug); !c.Invited {
		t.Error("a member withdrew the owner's invite")
	}
	join("friend", "member")

	// The invite is used up: kicked means asking again.
	must(svc.Kick(ctx, ids["owner"], slug, ids["friend"]))
	join("friend", "pending")

	// A withdrawn invite gives nothing.
	must(svc.Kick(ctx, ids["owner"], slug, ids["friend"]))
	_, err = svc.Invite(ctx, ids["owner"], slug, []string{ids["friend"]})
	must(err)
	must(svc.Uninvite(ctx, ids["owner"], slug, ids["friend"]))
	join("friend", "pending")

	// Opening the community lets in whoever was waiting; other edits don't.
	_, err = svc.Update(ctx, ids["owner"], slug, communities.Fields{Name: &name})
	must(err)
	if c, err := svc.Get(ctx, ids["friend"], slug); err != nil || *c.MyRole != "pending" {
		t.Errorf("after a rename: %v, %v", *c.MyRole, err)
	}
	public := "public"
	_, err = svc.Update(ctx, ids["owner"], slug, communities.Fields{Visibility: &public})
	must(err)
	if c, err := svc.Get(ctx, ids["friend"], slug); err != nil || *c.MyRole != "member" {
		t.Errorf("after opening up: %v, %v", *c.MyRole, err)
	}
}

func TestCanInvite(t *testing.T) {
	owner, member, pending := "owner", "member", "pending"
	for _, c := range []struct {
		c    communities.Community
		want bool
	}{
		{communities.Community{Slug: "a", Visibility: "public"}, false},
		{communities.Community{Slug: "a", Visibility: "public", MyRole: &pending}, false},
		{communities.Community{Slug: "a", Visibility: "public", MyRole: &member}, true},
		{communities.Community{Slug: "a", Visibility: "private", MyRole: &member}, false},
		{communities.Community{Slug: "a", Visibility: "private", MyRole: &owner}, true},
		{communities.Community{Slug: core.SupporterCommunity, Visibility: "private", MyRole: &owner}, false},
	} {
		if got := c.c.CanInvite(); got != c.want {
			t.Errorf("CanInvite(%+v) = %v", c.c, got)
		}
	}
}
