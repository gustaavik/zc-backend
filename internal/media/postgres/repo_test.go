package postgres

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"zencial/internal/platform/pg"
)

// A video that crashed the worker three times is given up on, instead of showing "processing" forever.
// TEST_DATABASE_URL=postgres://zencial:zencial@localhost:5432/zencial go test ./...
func TestCrashingVideoFails(t *testing.T) {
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
	var user, video string
	must(pool.QueryRow(ctx, `insert into users (email, handle, display_name) values ($1, $2, 'V') returning id`, "mv"+sfx+"@t.dk", "mv_"+sfx).Scan(&user))
	t.Cleanup(func() { pool.Exec(ctx, `delete from users where id = $1`, user) })
	must(pool.QueryRow(ctx, `insert into media (owner_id, kind, mime, key, size_bytes, attempts, claimed_at)
		values ($1, 'video', 'video/mp4', $2, 1, 3, now()) returning id`, user, "v"+sfx).Scan(&video))
	r := Repo{DB: pg.New(pool)}
	status := func() string {
		r.ClaimVideo(ctx) // the queue may be empty
		m, err := r.Get(ctx, video)
		must(err)
		return m.Status
	}
	if s := status(); s != "processing" {
		t.Errorf("third attempt still running, but %s", s)
	}
	_, err = pool.Exec(ctx, `update media set claimed_at = now() - interval '31 minutes' where id = $1`, video)
	must(err)
	if s := status(); s != "failed" {
		t.Errorf("after three crashes: %s", s)
	}
}
