package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	authpg "zencial/internal/auth/postgres"
	"zencial/internal/core"
	"zencial/internal/invites"
	"zencial/internal/invites/postgres"
	"zencial/internal/platform/pg"
)

// An invite lets exactly max_uses accounts in, and a failed signup doesn't use it up.
// TEST_DATABASE_URL=postgres://zencial:zencial@localhost:5432/zencial go test ./...
func TestInviteClaim(t *testing.T) {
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
	repo, users := postgres.Repo{DB: db}, authpg.Repo{DB: db}
	sfx := fmt.Sprint(time.Now().UnixNano() % 1e8)
	code := fmt.Sprintf("T%07s", sfx)[:8]
	inv, err := repo.Create(ctx, "", invites.Invite{Code: code, MaxUses: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		pool.Exec(ctx, `delete from users where handle like 'inv\_%' || $1`, sfx)
		pool.Exec(ctx, `delete from invites where id = $1`, inv.ID)
	}()
	is := func(err error, code string) bool {
		var e *core.Error
		return errors.As(err, &e) && e.Code == code
	}
	invalid := func(err error) bool { return is(err, "invite_invalid") }

	signup := func(email, handle string) error {
		_, err := users.CreateUser(ctx, email+sfx+"@x.dk", "h", handle+sfx, "N", "da", code)
		return err
	}
	if err := signup("inv_a", "inv_a"); err != nil {
		t.Fatal(err)
	}
	// Taken email or handle: the insert fails, so the use is given back.
	if err := signup("inv_a", "inv_b"); !is(err, "email_taken") {
		t.Fatalf("duplicate email: want email_taken, got %v", err)
	}
	if err := signup("inv_b", "inv_a"); !is(err, "handle_taken") {
		t.Fatalf("duplicate handle: want handle_taken, got %v", err)
	}
	if err := signup("inv_c", "inv_c"); err != nil {
		t.Fatalf("second use: %v", err)
	}
	if err := signup("inv_d", "inv_d"); !invalid(err) {
		t.Fatalf("used-up invite: want invite_invalid, got %v", err)
	}
	pool.Exec(ctx, `update invites set max_uses = 5 where id = $1`, inv.ID)
	if err := repo.Revoke(ctx, inv.ID); err != nil {
		t.Fatal(err)
	}
	if err := signup("inv_e", "inv_e"); !invalid(err) {
		t.Fatalf("revoked invite: want invite_invalid, got %v", err)
	}
	var uses int
	pool.QueryRow(ctx, `select uses from invites where id = $1`, inv.ID).Scan(&uses)
	if uses != 2 {
		t.Fatalf("uses = %d, want 2", uses)
	}
	// The admin's list keeps showing the real name of someone revoked for it.
	pool.Exec(ctx, `update users set access_revoked_at = now() where handle = $1`, "inv_a"+sfx)
	all, err := repo.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, x := range all {
		if x.ID == inv.ID {
			for _, u := range x.Signups {
				got = append(got, u.User.Handle)
			}
		}
	}
	if want := []string{"inv_a" + sfx, "inv_c" + sfx}; !slices.Equal(got, want) {
		t.Fatalf("signups = %v, want %v", got, want)
	}
}
