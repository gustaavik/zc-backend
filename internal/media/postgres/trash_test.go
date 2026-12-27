package postgres

import (
	"context"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"zencial/internal/platform/pg"
)

// No file may be lost track of: the original of a converted video, everything of an erased account,
// and a conversion that finishes after that.
// TEST_DATABASE_URL=postgres://zencial:zencial@localhost:5432/zencial go test ./...
func TestTrash(t *testing.T) {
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
	var user, done, late string
	must(pool.QueryRow(ctx, `insert into users (email, handle, display_name) values ($1, $2, 'T') returning id`, "mt"+sfx+"@t.dk", "mt_"+sfx).Scan(&user))
	t.Cleanup(func() { pool.Exec(ctx, `delete from users where id = $1`, user) })
	video := `insert into media (owner_id, kind, mime, key, size_bytes) values ($1, 'video', 'video/mp4', $2, 1) returning id`
	must(pool.QueryRow(ctx, video, user, "in1"+sfx).Scan(&done))
	must(pool.QueryRow(ctx, video, user, "in2"+sfx).Scan(&late))
	r := Repo{DB: pg.New(pool)}
	trashed := func(want ...string) {
		t.Helper()
		var got []string
		must(pool.QueryRow(ctx, `select coalesce(array_agg(key order by key), '{}') from blob_trash where key like '%' || $1`, sfx).Scan(&got))
		for i := range want {
			want[i] += sfx
		}
		if !slices.Equal(got, want) {
			t.Fatalf("trash = %v, want %v", got, want)
		}
	}
	must(r.MarkReady(ctx, done, "out1"+sfx, "post1"+sfx, 1, 1))
	trashed("in1")
	_, err = pool.Exec(ctx, `delete from users where id = $1`, user)
	must(err)
	trashed("in1", "in2", "out1", "post1")
	must(r.MarkReady(ctx, late, "out2"+sfx, "post2"+sfx, 1, 1))
	trashed("in1", "in2", "out1", "out2", "post1", "post2")
	must(r.EmptyTrash(ctx, []string{"in1" + sfx, "in2" + sfx, "out1" + sfx, "out2" + sfx, "post1" + sfx, "post2" + sfx}))
	trashed()
}
