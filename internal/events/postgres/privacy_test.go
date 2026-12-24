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
	"zencial/internal/events/postgres"
	"zencial/internal/platform/pg"
	"zencial/internal/posts"
	postspg "zencial/internal/posts/postgres"
)

type notes []string

func (n *notes) Notify(_ context.Context, user, _, kind, _, _ string) { *n = append(*n, kind+":"+user) }

// An invite-only event, and the posts on its wall, exist only for its host, invitees and attendees.
// TEST_DATABASE_URL=postgres://zencial:zencial@localhost:5432/zencial go test ./...
func TestInviteOnlyEvent(t *testing.T) {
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
	for _, n := range []string{"host", "guest", "stranger", "pal"} {
		var id string
		must(pool.QueryRow(ctx, `insert into users (email, handle, display_name) values ($1, $2, 'X') returning id`,
			n+sfx+"@t.dk", n[:3]+"_"+sfx).Scan(&id))
		ids[n] = id
	}
	t.Cleanup(func() {
		pool.Exec(ctx, `delete from users where id in ($1, $2, $3, $4)`, ids["host"], ids["guest"], ids["stranger"], ids["pal"])
	})
	_, err = pool.Exec(ctx, `insert into friendships (requester_id, addressee_id, status) values ($1, $2, 'accepted')`, ids["host"], ids["guest"])
	must(err)

	var sent notes
	svc := &events.Service{Repo: postgres.Repo{DB: db}, Notify: &sent}
	psvc := &posts.Service{Repo: postspg.Repo{DB: db}, Notify: &sent}
	word := "lukketfest" + sfx
	title, start, vis := word, time.Now().Add(24*time.Hour), "invite_only"
	e, err := svc.Create(ctx, ids["host"], events.Fields{Title: &title, StartsAt: &start, Visibility: &vis})
	must(err)
	p, err := psvc.Create(ctx, posts.NewPost{AuthorID: ids["host"], TargetType: "event", TargetID: e.ID, Body: word})
	must(err)

	// The stranger isn't the host's friend, so only the guest is invited.
	_, err = svc.Invite(ctx, ids["host"], e.ID, []string{ids["guest"], ids["stranger"]})
	must(err)
	if got := fmt.Sprint(sent); got != "[event_invite:"+ids["guest"]+"]" {
		t.Errorf("notified %s", got)
	}
	if _, err := svc.Invite(ctx, ids["guest"], e.ID, []string{ids["host"]}); !errors.Is(err, core.ErrForbidden) {
		t.Errorf("a guest could invite: %v", err)
	}

	seen := func(viewer string) (out []string) {
		if _, err := svc.Get(ctx, viewer, e.ID); err == nil {
			out = append(out, "get")
		}
		list, err := svc.List(ctx, viewer, events.ListQuery{Limit: 100})
		must(err)
		for _, x := range list {
			if x.ID == e.ID {
				out = append(out, "list")
			}
		}
		found, err := postgres.Repo{DB: db}.Search(ctx, viewer, word, 10)
		must(err)
		if len(found) > 0 {
			out = append(out, "search")
		}
		if as, err := svc.Attendees(ctx, viewer, e.ID); err == nil && len(as) > 0 {
			out = append(out, "attendees")
		}
		if _, err := psvc.Get(ctx, viewer, p.ID); err == nil {
			out = append(out, "post")
		}
		wall, err := psvc.ByTarget(ctx, viewer, "event", e.ID, core.Page{Limit: 10})
		must(err)
		if len(wall) > 0 {
			out = append(out, "wall")
		}
		return
	}
	all := "[get list search attendees post wall]"
	for viewer, want := range map[string]string{"host": all, "guest": all, "stranger": "[]"} {
		if got := fmt.Sprint(seen(ids[viewer])); got != want {
			t.Errorf("%s sees %s, want %s", viewer, got, want)
		}
	}
	if _, err := svc.RSVP(ctx, ids["stranger"], e.ID, "going"); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("stranger RSVP: %v", err)
	}
	if _, err := psvc.Create(ctx, posts.NewPost{AuthorID: ids["stranger"], TargetType: "event", TargetID: e.ID, Body: "hej"}); !errors.Is(err, core.ErrForbidden) {
		t.Errorf("stranger posted: %v", err)
	}
	if got, err := psvc.Get(ctx, ids["host"], p.ID); err != nil || got.Shareable {
		t.Errorf("invite-only post shareable = %v, %v", got.Shareable, err)
	}

	// After an RSVP and then losing the invite, the guest is out again.
	_, err = svc.RSVP(ctx, ids["guest"], e.ID, "going")
	must(err)
	must(svc.Uninvite(ctx, ids["host"], e.ID, ids["guest"]))
	if got := fmt.Sprint(seen(ids["guest"])); got != "[]" {
		t.Errorf("uninvited guest sees %s", got)
	}

	// Made public, everyone sees it.
	pub := "public"
	_, err = svc.Update(ctx, ids["host"], e.ID, events.Fields{Visibility: &pub})
	must(err)
	if got := fmt.Sprint(seen(ids["stranger"])); got != all {
		t.Errorf("public: stranger sees %s", got)
	}
	// Anyone who sees a public event invites their own friends, but only the host sees all invites and removes them.
	_, err = svc.Invite(ctx, ids["host"], e.ID, []string{ids["guest"]})
	must(err)
	_, err = pool.Exec(ctx, `insert into friendships (requester_id, addressee_id, status) values ($1, $2, 'accepted')`, ids["pal"], ids["stranger"])
	must(err)
	mine, err := svc.Invite(ctx, ids["stranger"], e.ID, []string{ids["pal"], ids["guest"], ids["host"]})
	must(err)
	if len(mine) != 1 || mine[0].ID != ids["pal"] {
		t.Errorf("non-host sees invites %v, want only their own", mine)
	}
	if every, err := svc.Invites(ctx, ids["host"], e.ID); err != nil || len(every) != 2 {
		t.Errorf("host sees invites %v, %v", every, err)
	}
	if err := svc.Uninvite(ctx, ids["stranger"], e.ID, ids["pal"]); !errors.Is(err, core.ErrForbidden) {
		t.Errorf("non-host uninvited: %v", err)
	}
	// The edit form sends both times, so no end time there removes it; other edits leave it alone.
	end := start.Add(time.Hour)
	_, err = svc.Update(ctx, ids["host"], e.ID, events.Fields{StartsAt: &start, EndsAt: &end})
	must(err)
	if got, err := svc.Update(ctx, ids["host"], e.ID, events.Fields{Visibility: &pub}); err != nil || got.EndsAt == nil {
		t.Errorf("visibility edit: end %v, %v", got.EndsAt, err)
	}
	if got, err := svc.Update(ctx, ids["host"], e.ID, events.Fields{StartsAt: &start}); err != nil || got.EndsAt != nil {
		t.Errorf("cleared end time: %v, %v", got.EndsAt, err)
	}
	early := start.Add(-time.Hour)
	if _, err := svc.Create(ctx, ids["host"], events.Fields{Title: &title, StartsAt: &start, EndsAt: &early}); err == nil ||
		err.Error() != core.Invalid("event_end_before_start").Error() {
		t.Errorf("end before start: %v", err)
	}
	bad := "secret"
	if _, err := svc.Update(ctx, ids["host"], e.ID, events.Fields{Visibility: &bad}); err == nil {
		t.Error("accepted visibility 'secret'")
	}

	// In a community, invites go to its members, friends or not, and not to friends outside it.
	var community string
	must(pool.QueryRow(ctx, `insert into communities (slug, name, owner_id, visibility) values ($1, 'Klub', $2, 'private') returning id`,
		"klub-"+sfx, ids["host"]).Scan(&community))
	t.Cleanup(func() { pool.Exec(ctx, `delete from communities where id = $1`, community) })
	_, err = pool.Exec(ctx, `insert into community_members (community_id, user_id, role) values ($1, $2, 'owner'), ($1, $3, 'member')`,
		community, ids["host"], ids["stranger"])
	must(err)
	ce, err := svc.Create(ctx, ids["host"], events.Fields{Title: &title, StartsAt: &start, Visibility: &vis, CommunityID: &community})
	must(err)
	got, err := svc.Invite(ctx, ids["host"], ce.ID, []string{ids["guest"], ids["stranger"]})
	must(err)
	if len(got) != 1 || got[0].ID != ids["stranger"] {
		t.Errorf("community invites = %v, want only the member", got)
	}
	if _, err := svc.Get(ctx, ids["stranger"], ce.ID); err != nil {
		t.Errorf("invited member can't open the event: %v", err)
	}
	if _, err := svc.Get(ctx, ids["guest"], ce.ID); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("friend outside the community: %v", err)
	}

	// A public event in a community: its members invite each other, outsiders don't.
	_, err = pool.Exec(ctx, `update communities set visibility = 'public' where id = $1`, community)
	must(err)
	_, err = svc.Update(ctx, ids["host"], ce.ID, events.Fields{Visibility: &pub})
	must(err)
	if _, err := svc.Invite(ctx, ids["stranger"], ce.ID, []string{ids["pal"]}); err != nil {
		t.Errorf("member invites: %v", err)
	}
	if _, err := svc.Invite(ctx, ids["pal"], ce.ID, []string{ids["stranger"]}); !errors.Is(err, core.ErrForbidden) {
		t.Errorf("outsider invites to a community event: %v", err)
	}
}
