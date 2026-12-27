package postgres_test

import (
	"context"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"zencial/internal/platform/pg"
	"zencial/internal/posts"
	"zencial/internal/posts/postgres"
)

// Editing a post can change the order of its media; leaving the order out keeps it.
// TEST_DATABASE_URL=postgres://zencial:zencial@localhost:5432/zencial go test ./...
func TestEditReordersMedia(t *testing.T) {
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
	user := id(`insert into users (email, handle, display_name) values ($1, $2, 'R')`, "ro"+sfx+"@t.dk", "ro_"+sfx)
	t.Cleanup(func() { pool.Exec(ctx, `delete from users where id = $1`, user) })
	var ids []string
	for range 3 {
		ids = append(ids, id(`insert into media (owner_id, kind, status, mime, key, width, height, size_bytes) values ($1, 'image', 'ready', 'image/webp', 'k', 1, 1, 1)`, user))
	}
	repo := postgres.Repo{DB: pg.New(pool)}
	svc := &posts.Service{Repo: repo}
	post, err := repo.Create(ctx, posts.NewPost{AuthorID: user, TargetType: "profile", TargetID: user, Body: "hej", MediaIDs: ids})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{ids[2], ids[0], ids[1]}
	for _, order := range [][]string{want, nil} {
		p, err := svc.Edit(ctx, user, post, "hej igen", order)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, m := range p.Media {
			got = append(got, m.ID)
		}
		if !slices.Equal(got, want) || p.Body != "hej igen" {
			t.Fatalf("order %v: got %v %q, want %v", order, got, p.Body, want)
		}
	}
}
