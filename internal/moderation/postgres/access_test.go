package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"zencial/internal/auth"
	authpg "zencial/internal/auth/postgres"
	"zencial/internal/core"
	"zencial/internal/moderation"
	"zencial/internal/moderation/postgres"
	"zencial/internal/platform/pg"
	postpg "zencial/internal/posts/postgres"
	userpg "zencial/internal/users/postgres"
)

type mails chan string

func (m mails) Send(to, _, body string) error { m <- to + "\n" + body; return nil }

// Revoking ends every session, stops new ones and hides the user from everyone but admins; restoring undoes it.
// TEST_DATABASE_URL=postgres://zencial:zencial@localhost:5432/zencial go test ./...
func TestSetAccess(t *testing.T) {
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
	db := pg.New(pool)
	sfx := fmt.Sprint(time.Now().UnixNano() % 1e8)
	ids := map[string]string{}
	for _, n := range []string{"admin", "rude", "other"} {
		var id string
		if err := pool.QueryRow(ctx, `insert into users (email, handle, display_name, locale, is_admin) values ($1, $2::text, $2::text, 'en', $3) returning id`,
			"acc_"+n+sfx+"@x.dk", "acc_"+n+sfx, n == "admin").Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids[n] = id
		defer pool.Exec(ctx, `delete from users where id = $1`, id)
	}
	sent, cut := make(mails, 4), ""
	svc := &moderation.Service{Repo: postgres.Repo{DB: db}, Mail: sent, Contact: "legal@zencial.net", Disconnect: func(u string) { cut = u }}
	sessions, people := &auth.Service{Repo: authpg.Repo{DB: db}}, userpg.Repo{DB: db}
	code := func(err error) string {
		var e *core.Error
		if errors.As(err, &e) {
			return e.Code
		}
		return fmt.Sprint(err)
	}
	seen := func(viewer string) bool {
		_, err := people.Profile(ctx, ids[viewer], "acc_rude"+sfx)
		return err == nil
	}
	found := func() int {
		ms, err := people.Search(ctx, ids["other"], "acc_rude"+sfx, 10)
		if err != nil {
			t.Fatal(err)
		}
		return len(ms)
	}

	var post string
	if err := pool.QueryRow(ctx, `insert into posts (author_id, target_type, target_id, body) values ($1, 'profile', $1, 'hi') returning id`,
		ids["rude"]).Scan(&post); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into comments (post_id, author_id, body) values ($1, $2, 'yo')`, post, ids["rude"]); err != nil {
		t.Fatal(err)
	}
	// named is whether the post and its comment, which must both stay up, show who wrote them.
	named := func() bool {
		repo := postpg.Repo{DB: db}
		p, err := repo.Get(ctx, ids["other"], post)
		if err != nil {
			t.Fatal(err)
		}
		cs, err := repo.Comments(ctx, ids["other"], post, nil, 10)
		if err != nil || len(cs) != 1 {
			t.Fatalf("comments = %v, %v", cs, err)
		}
		all := p.Author.Handle + p.Author.DisplayName + cs[0].Author.Handle + cs[0].Author.DisplayName
		n := strings.Count(all, "acc_rude"+sfx)
		if n != 0 && n != 4 {
			t.Fatalf("name only partly hidden: %q", all)
		}
		return n == 4
	}

	token, err := sessions.NewSession(ctx, ids["rude"])
	if err != nil || sessions.Authenticate(ctx, token) != ids["rude"] || !seen("other") || found() != 1 || !named() {
		t.Fatalf("before: err %v", err)
	}
	if err := svc.SetAccess(ctx, ids["other"], ids["rude"], true); code(err) != "forbidden" {
		t.Fatalf("non-admin: %v", err)
	}
	if err := svc.SetAccess(ctx, ids["admin"], ids["admin"], true); code(err) != "revoke_admin" {
		t.Fatalf("admin target: %v", err)
	}
	for range 2 { // the second changes nothing and mails nobody
		if err := svc.SetAccess(ctx, ids["admin"], ids["rude"], true); err != nil {
			t.Fatal(err)
		}
	}
	if m := <-sent; !strings.HasPrefix(m, "acc_rude"+sfx+"@x.dk") || !strings.Contains(m, "legal@zencial.net") {
		t.Fatalf("mail = %q", m)
	}
	if sessions.Authenticate(ctx, token) != "" || cut != ids["rude"] {
		t.Fatal("still logged in")
	}
	if _, err := sessions.NewSession(ctx, ids["rude"]); code(err) != "access_revoked" {
		t.Fatalf("login: %v", err)
	}
	if named() {
		t.Fatal("old posts and comments still show the name")
	}
	if seen("other") || !seen("admin") || found() != 0 {
		t.Fatal("profile and search should hide the user from all but admins")
	}
	if err := svc.SetAccess(ctx, ids["admin"], ids["rude"], false); err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.NewSession(ctx, ids["rude"]); err != nil || !seen("other") || found() != 1 || !named() {
		t.Fatalf("restored: %v", err)
	}
	if len(sent) != 0 {
		t.Fatalf("extra mail: %q", <-sent)
	}
}
