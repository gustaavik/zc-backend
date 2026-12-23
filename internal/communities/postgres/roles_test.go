package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zencial/internal/communities"
	"zencial/internal/communities/postgres"
	"zencial/internal/core"
	"zencial/internal/platform/pg"
)

// Only owners make moderators; moderators manage members; nobody removes or replaces the owner.
// TEST_DATABASE_URL=postgres://zencial:zencial@localhost:5432/zencial go test ./...
func TestCommunityRoles(t *testing.T) {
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
	ids := map[string]string{}
	for _, n := range []string{"owner", "mod", "member", "other"} {
		var id string
		must(pool.QueryRow(ctx, `insert into users (email, handle, display_name) values ($1, $2, 'X') returning id`,
			n+sfx+"@t.dk", n[:3]+"_"+sfx).Scan(&id))
		ids[n] = id
	}
	slug := "roller-" + sfx
	t.Cleanup(func() {
		pool.Exec(ctx, `delete from communities where slug = $1`, slug)
		pool.Exec(ctx, `delete from users where id in ($1, $2, $3, $4)`, ids["owner"], ids["mod"], ids["member"], ids["other"])
	})
	svc := &communities.Service{Repo: postgres.Repo{DB: pg.New(pool)}}
	name := "Roller"
	_, err = svc.Create(ctx, ids["owner"], slug, communities.Fields{Name: &name})
	must(err)
	var ce *core.Error
	if _, err := svc.Create(ctx, ids["other"], slug, communities.Fields{Name: &name}); !errors.As(err, &ce) || ce.Code != "slug_taken" {
		t.Errorf("address in use: got %v, want slug_taken", err)
	}
	for _, n := range []string{"mod", "member", "other"} {
		_, err := svc.Join(ctx, ids[n], slug)
		must(err)
	}
	must(svc.SetMember(ctx, ids["owner"], slug, ids["mod"], "moderator"))

	role := func(n string) string {
		var r string
		err := pool.QueryRow(ctx, `select m.role from community_members m join communities c on c.id = m.community_id
			where c.slug = $1 and m.user_id = $2`, slug, ids[n]).Scan(&r)
		if errors.Is(err, pgx.ErrNoRows) {
			return "gone"
		}
		must(err)
		return r
	}
	forbidden := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, core.ErrForbidden) {
			t.Errorf("%s: got %v, want forbidden", what, err)
		}
	}
	forbidden("moderator makes a moderator", svc.SetMember(ctx, ids["mod"], slug, ids["member"], "moderator"))
	forbidden("anyone makes an owner", svc.SetMember(ctx, ids["owner"], slug, ids["member"], "owner"))
	forbidden("member kicks", svc.Kick(ctx, ids["member"], slug, ids["other"]))
	must(svc.Kick(ctx, ids["mod"], slug, ids["owner"])) // allowed call, but must do nothing
	if r := role("owner"); r != "owner" {
		t.Errorf("moderator kicked the owner: %s", r)
	}
	must(svc.SetMember(ctx, ids["mod"], slug, ids["owner"], "member"))
	if r := role("owner"); r != "owner" {
		t.Errorf("moderator demoted the owner: %s", r)
	}
	must(svc.Kick(ctx, ids["mod"], slug, ids["member"]))
	if r := role("member"); r != "gone" {
		t.Errorf("moderator couldn't kick a member: %s", r)
	}
	must(svc.Kick(ctx, ids["owner"], slug, ids["mod"]))
	if r := role("mod"); r != "gone" {
		t.Errorf("owner couldn't kick a moderator: %s", r)
	}
}
