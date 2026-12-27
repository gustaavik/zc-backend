package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"zencial/internal/auth"
	authpg "zencial/internal/auth/postgres"
	"zencial/internal/core"
	"zencial/internal/media"
	"zencial/internal/moderation"
	"zencial/internal/moderation/postgres"
	"zencial/internal/platform/pg"
	postpg "zencial/internal/posts/postgres"
	userpg "zencial/internal/users/postgres"
)

type mails chan string

// gone is a file store where deleting always works.
type gone struct{ media.Blobs }

func (gone) Delete(context.Context, ...string) error { return nil }

func (m mails) Send(to, _, body string) error { m <- to + "\n" + body; return nil }

// Revoking ends every session, stops new ones and hides the user from everyone but admins; restoring undoes it.
// TEST_DATABASE_URL=postgres://zencial:zencial@localhost:5432/zencial go test ./...
func TestSuspend(t *testing.T) {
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

	loggedIn := func(token string) string {
		t.Helper()
		id, err := sessions.Authenticate(ctx, token)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}

	token, err := sessions.NewSession(ctx, ids["rude"])
	if err != nil || loggedIn(token) != ids["rude"] || !seen("other") || found() != 1 || !named() {
		t.Fatalf("before: err %v", err)
	}
	if err := svc.Suspend(ctx, ids["other"], ids["rude"], "name", "", 0); code(err) != "forbidden" {
		t.Fatalf("non-admin: %v", err)
	}
	if err := svc.Suspend(ctx, ids["admin"], ids["admin"], "name", "", 0); code(err) != "revoke_admin" {
		t.Fatalf("admin target: %v", err)
	}
	for range 2 { // the second changes nothing and mails nobody
		if err := svc.Suspend(ctx, ids["admin"], ids["rude"], "name", "", 7); err != nil {
			t.Fatal(err)
		}
	}
	if m := <-sent; !strings.HasPrefix(m, "acc_rude"+sfx+"@x.dk") || !strings.Contains(m, "legal@zencial.net") {
		t.Fatalf("mail = %q", m)
	}
	if loggedIn(token) != "" || cut != ids["rude"] {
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
	if err := svc.Restore(ctx, ids["admin"], ids["rude"]); err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.NewSession(ctx, ids["rude"]); err != nil || !seen("other") || found() != 1 || !named() {
		t.Fatalf("restored: %v", err)
	}
	if len(sent) != 0 {
		t.Fatalf("extra mail: %q", <-sent)
	}

	// Any other reason leaves the name and profile alone, and a dated suspension ends by itself.
	if err := svc.Suspend(ctx, ids["admin"], ids["rude"], "other", " ", 7); code(err) != "sanction_note" {
		t.Fatalf("other without a note: %v", err)
	}
	// The report about their profile is settled by it, and the reporter hears.
	if err := svc.Report(ctx, ids["other"], "user", ids["rude"], "keeps spamming"); err != nil {
		t.Fatal(err)
	}
	if err := svc.Suspend(ctx, ids["admin"], ids["rude"], "spam", "Stop the links", 7); err != nil {
		t.Fatal(err)
	}
	both := <-sent + <-sent
	if !strings.Contains(both, "Stop the links") || !strings.Contains(both, "acc_other"+sfx) || !strings.Contains(both, "have acted on it") {
		t.Fatalf("mails = %q", both)
	}
	if _, err := sessions.NewSession(ctx, ids["rude"]); code(err) != "access_revoked" || !named() || !seen("other") || found() != 1 {
		t.Fatalf("suspended for spam: %v", err)
	}
	list, err := svc.Suspended(ctx, ids["admin"])
	if err != nil || !slices.ContainsFunc(list, func(x moderation.Suspended) bool {
		return x.User.ID == ids["rude"] && x.Reason == "spam" && x.Until != nil && time.Until(*x.Until) > 6*24*time.Hour
	}) {
		t.Fatalf("suspended = %+v, %v", list, err)
	}
	pool.Exec(ctx, `update users set access_revoked_until = now() - interval '1 second' where id = $1`, ids["rude"])
	if _, err := sessions.NewSession(ctx, ids["rude"]); err != nil {
		t.Fatalf("after it ended: %v", err)
	}
	if err := svc.Warn(ctx, ids["admin"], ids["rude"], "harassment", ""); err != nil {
		t.Fatal(err)
	}
	<-sent
	if _, err := sessions.NewSession(ctx, ids["rude"]); err != nil {
		t.Fatalf("a warning shouldn't block login: %v", err)
	}
	if _, err := svc.History(ctx, ids["other"], ids["rude"]); code(err) != "forbidden" {
		t.Fatalf("history for non-admin: %v", err)
	}
	h, err := svc.History(ctx, ids["admin"], ids["rude"])
	if err != nil || h.Revoked || h.Until != nil {
		t.Fatalf("history = %+v, %v", h, err)
	}
	var kinds []string
	for _, x := range h.Sanctions {
		kinds = append(kinds, x.Kind+":"+x.Reason)
	}
	if got := strings.Join(kinds, " "); got != "warning:harassment suspension:spam restored: suspension:name" {
		t.Fatalf("sanctions = %s", got)
	}
	if len(h.Reports) != 1 || h.Reports[0].Status != "resolved" {
		t.Fatalf("reports = %+v", h.Reports)
	}
}

// Renaming changes both names, mails the person once and keeps the old name in the history.
func TestRename(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close) // after the deletes below, which are cleanups too
	sfx := fmt.Sprint(time.Now().UnixNano() % 1e8)
	user := func(n string, admin bool) (id string) {
		if err := pool.QueryRow(ctx, `insert into users (email, handle, display_name, locale, is_admin) values ($1, $2, 'Old', 'en', $3) returning id`,
			"rn_"+n+sfx+"@x.dk", "rn_"+n+sfx, admin).Scan(&id); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { pool.Exec(ctx, `delete from users where id = $1`, id) })
		return
	}
	admin, rude, other := user("admin", true), user("rude", false), user("other", false)
	names := func() (s string) {
		if err := pool.QueryRow(ctx, `select display_name || ' @' || handle::text from users where id = $1`, rude).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return
	}
	sent := make(mails, 4)
	svc := &moderation.Service{Repo: postgres.Repo{DB: pg.New(pool)}, Mail: sent}
	note := strings.Repeat("æ", 1000) // the longest allowed still fits after the names
	for _, c := range []struct{ by, who, handle, name, reason, want string }{
		{other, rude, "rn_new" + sfx, "New", "name", "forbidden"},
		{admin, admin, "rn_new" + sfx, "New", "name", "revoke_admin"},
		{admin, rude, "RN_other" + sfx, "New", "name", "handle_taken"},
		{admin, rude, "no spaces", "New", "name", "handle_invalid"},
		{admin, rude, "rn_new" + sfx, " ", "name", "name_invalid"},
		{admin, rude, "rn_new" + sfx, "New", "", "invalid"},
	} {
		var e *core.Error
		if err := svc.Rename(ctx, c.by, c.who, c.handle, c.name, c.reason, note); !errors.As(err, &e) || e.Code != c.want {
			t.Errorf("want %s, got %v", c.want, err)
		}
	}
	if got := names(); got != "Old @rn_rude"+sfx {
		t.Fatalf("a refused rename changed the name: %s", got)
	}
	for range 2 { // the second changes nothing and mails nobody
		if err := svc.Rename(ctx, admin, rude, "rn_new"+sfx, " New ", "name", note); err != nil {
			t.Fatal(err)
		}
	}
	if got := names(); got != "New @rn_new"+sfx {
		t.Fatalf("renamed to %s", got)
	}
	if m := <-sent; !strings.HasPrefix(m, "rn_rude"+sfx+"@x.dk") || !strings.Contains(m, "New (@rn_new"+sfx+")") {
		t.Fatalf("mail = %q", m)
	}
	if err := svc.Rename(ctx, admin, rude, "RN_new"+sfx, "New", "name", ""); err != nil || names() != "New @RN_new"+sfx {
		t.Fatalf("only the case changed: %v, %s", err, names())
	}
	<-sent
	h, err := svc.History(ctx, admin, rude)
	if err != nil || len(h.Sanctions) != 2 || h.Sanctions[1].Kind != "renamed" ||
		h.Sanctions[1].Note != "Old (@rn_rude"+sfx+") → New (@rn_new"+sfx+")\n"+note {
		t.Fatalf("history = %+v, %v", h, err)
	}
}

// Removing everything takes the spammer's posts, comments, listings and events, and nobody else's things.
func TestRemoveAll(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close) // after the deletes below, which are cleanups too
	sfx := fmt.Sprint(time.Now().UnixNano() % 1e8)
	id := func(sql string, args ...any) (s string) {
		t.Helper()
		if err := pool.QueryRow(ctx, sql+` returning id`, args...).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return
	}
	user := func(n string, admin bool) string {
		u := id(`insert into users (email, handle, display_name, locale, is_admin) values ($1, $2, 'N', 'en', $3)`, "ra_"+n+sfx+"@x.dk", "ra_"+n+sfx, admin)
		t.Cleanup(func() { pool.Exec(ctx, `delete from users where id = $1`, u) })
		return u
	}
	admin, spam, other := user("admin", true), user("spam", false), user("other", false)
	post := func(by string) string {
		return id(`insert into posts (author_id, target_type, target_id, body) values ($1::uuid, 'profile', $1::uuid, 'x')`, by)
	}
	mine, theirs := post(spam), post(other)
	comment := func(by string) string {
		return id(`insert into comments (post_id, author_id, body) values ($1, $2, 'x')`, theirs, by)
	}
	myComment, theirComment := comment(spam), comment(other)
	media := id(`insert into media (owner_id, kind, status, key, mime, size_bytes) values ($1, 'image', 'ready', $2, 'image/webp', 1)`, spam, "ra/"+sfx)
	if _, err := pool.Exec(ctx, `insert into post_media (post_id, media_id, position) values ($1, $2, 0)`, mine, media); err != nil {
		t.Fatal(err)
	}
	listing := func() string {
		return id(`insert into listings (seller_id, title, price_minor) values ($1, 'x', 100)`, spam)
	}
	free, sold := listing(), listing()
	order := id(`insert into orders (listing_id, buyer_id, seller_id, title, amount_minor, fee_minor, currency) values ($1, $2, $3, 'x', 100, 0, 'DKK')`, sold, other, spam)
	id(`insert into order_events (order_id, status) values ($1, 'pending')`, order)
	event := id(`insert into events (host_id, title, starts_at) values ($1, 'x', now())`, spam)
	community := id(`insert into communities (owner_id, slug, name) values ($1, $2, 'x')`, spam, "ra-"+sfx)

	sent := make(mails, 4)
	svc := &moderation.Service{Repo: postgres.Repo{DB: pg.New(pool)}, Mail: sent, Blobs: gone{}}
	if err := svc.Report(ctx, other, "comment", myComment, "junk"); err != nil {
		t.Fatal(err)
	}
	if err := svc.RemoveAll(ctx, other, spam); err == nil {
		t.Fatal("a non-admin removed everything")
	}
	if err := svc.RemoveAll(ctx, admin, spam); err != nil {
		t.Fatal(err)
	}
	if both := <-sent + <-sent; !strings.Contains(both, "ra_spam") || !strings.Contains(both, "ra_other") {
		t.Fatalf("mails = %q", both)
	}
	for _, c := range []struct {
		what, sql, id string
		left          bool
	}{
		{"their post", `select 1 from posts where id = $1 and deleted_at is null`, mine, false},
		{"their comment", `select 1 from comments where id = $1`, myComment, false},
		{"their file", `select 1 from media where id = $1`, media, false},
		{"their listing", `select 1 from listings where id = $1`, free, false},
		{"their event", `select 1 from events where id = $1`, event, false},
		{"an open report", `select 1 from reports where subject_id = $1 and status = 'open'`, myComment, false},
		{"the listing being bought", `select 1 from listings where id = $1`, sold, true},
		{"their community", `select 1 from communities where id = $1`, community, true},
		{"someone else's post", `select 1 from posts where id = $1 and deleted_at is null`, theirs, true},
		{"someone else's comment", `select 1 from comments where id = $1`, theirComment, true},
	} {
		var left bool
		if err := pool.QueryRow(ctx, `select exists (`+c.sql+`)`, c.id).Scan(&left); err != nil || left != c.left {
			t.Errorf("%s: left = %v, want %v (%v)", c.what, left, c.left, err)
		}
	}
}
