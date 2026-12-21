package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"zencial/internal/platform/pg"
)

// Every file of the data export is one hand-written query; a wrong column in any of them breaks the whole export.
// TEST_DATABASE_URL=postgres://zencial:zencial@localhost:5432/zencial go test ./...
func TestExportDocumentsRun(t *testing.T) {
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
	sfx := fmt.Sprint(time.Now().UnixNano() % 1e9)
	var user string
	if err := pool.QueryRow(ctx, `insert into users (email, handle, display_name) values ($1, $2, 'G') returning id`,
		"g"+sfx+"@t.dk", "gdpr_"+sfx).Scan(&user); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Exec(ctx, `delete from users where id = $1`, user) })
	repo := Repo{DB: pg.New(pool)}
	for name := range documents {
		b, err := repo.Document(ctx, name, user)
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else if !json.Valid(b) {
			t.Errorf("%s: not JSON: %s", name, b)
		}
	}
}
