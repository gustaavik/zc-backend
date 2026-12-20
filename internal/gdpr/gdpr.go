// Package gdpr implements data export (Art. 15/20) and account erasure (Art. 17).
package gdpr

import (
	"archive/zip"
	"context"
	"io"
	"log/slog"
	"net/http"
	"path"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zencial/internal/auth"
	"zencial/internal/httpx"
	"zencial/internal/media"
)

type Handler struct {
	DB    *pgxpool.Pool
	Blobs media.Blobs
}

func (h *Handler) Routes(r chi.Router) {
	r.Get("/me/export", httpx.Handler(h.export).ServeHTTP)
	r.Delete("/me", httpx.Handler(h.erase).ServeHTTP)
}

// Each file is one query returning JSON for user $1.
var exports = map[string]string{
	"profile.json": `select row_to_json(x) from (select id, email, handle, display_name, bio, location, locale, created_at, verified_at
		from users where id = $1) x`,
	"posts.json":         `select coalesce(json_agg(x order by x.created_at), '[]') from (select id, target_type, target_id, body, shared_post_id, created_at, edited_at from posts where author_id = $1 and deleted_at is null) x`,
	"comments.json":      `select coalesce(json_agg(x order by x.created_at), '[]') from (select id, post_id, parent_id, body, created_at from comments where author_id = $1) x`,
	"reactions.json":     `select coalesce(json_agg(x), '[]') from (select subject_type, subject_id, kind, created_at from reactions where user_id = $1) x`,
	"friends.json":       `select coalesce(json_agg(x), '[]') from (select u.handle, u.display_name, f.status, f.created_at from friendships f join users u on u.id = case when f.requester_id = $1 then f.addressee_id else f.requester_id end where $1 in (f.requester_id, f.addressee_id)) x`,
	"communities.json":   `select coalesce(json_agg(x), '[]') from (select c.slug, c.name, m.role, m.status, m.created_at from community_members m join communities c on c.id = m.community_id where m.user_id = $1) x`,
	"events.json":        `select coalesce(json_agg(x), '[]') from (select e.id, e.title, e.starts_at, r.status, e.host_id = $1 as host from event_rsvps r join events e on e.id = r.event_id where r.user_id = $1) x`,
	"listings.json":      `select coalesce(json_agg(x), '[]') from (select id, title, description, price_minor, currency, category, condition, location, status, created_at from listings where seller_id = $1) x`,
	"orders.json":        `select coalesce(json_agg(x), '[]') from (select id, title, amount_minor, currency, status, created_at, case when buyer_id = $1 then 'buyer' else 'seller' end as role from orders where $1 in (buyer_id, seller_id)) x`,
	"messages.json":      `select coalesce(json_agg(x order by x.created_at), '[]') from (select m.conversation_id, m.body, m.media_id, m.created_at from messages m where m.sender_id = $1) x`,
	"notifications.json": `select coalesce(json_agg(x), '[]') from (select kind, subject_type, subject_id, created_at, read_at from notifications where user_id = $1) x`,
}

func (h *Handler) export(w http.ResponseWriter, r *http.Request) error {
	ctx, me := r.Context(), auth.UserID(r.Context())
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="zencial-data.zip"`)
	zw := zip.NewWriter(w)
	defer zw.Close()
	for name, q := range exports {
		var b []byte
		if err := h.DB.QueryRow(ctx, q, me).Scan(&b); err != nil {
			slog.Error("export query", "file", name, "err", err)
			continue // headers are sent; best effort beats a broken zip
		}
		f, _ := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Now()})
		f.Write(b)
	}
	rows, err := h.DB.Query(ctx, `select id, coalesce(out_key, key), mime from media where owner_id = $1 and status = 'ready'`, me)
	if err != nil {
		return nil
	}
	type file struct{ id, key, mime string }
	files, _ := pgx.CollectRows(rows, func(row pgx.CollectableRow) (file, error) {
		var f file
		return f, row.Scan(&f.id, &f.key, &f.mime)
	})
	for _, f := range files {
		obj, err := h.Blobs.Get(ctx, f.key, "")
		if err != nil {
			continue
		}
		ext := map[string]string{"image/webp": ".webp", "video/mp4": ".mp4"}[f.mime]
		zf, _ := zw.CreateHeader(&zip.FileHeader{Name: path.Join("media", f.id+ext), Method: zip.Store, Modified: time.Now()})
		io.Copy(zf, obj.Body)
		obj.Body.Close()
	}
	return nil
}

// erase deletes the account and its uploads. Completed orders stay (bookkeeping) without the user link.
func (h *Handler) erase(w http.ResponseWriter, r *http.Request) error {
	ctx, me := r.Context(), auth.UserID(r.Context())
	var in struct{ Handle string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	var handle string
	var open bool
	if err := h.DB.QueryRow(ctx, `select handle, exists (select 1 from orders where $1 in (buyer_id, seller_id)
		and status in ('pending', 'paid', 'shipped')) from users where id = $1`, me).Scan(&handle, &open); err != nil {
		return err
	}
	if handle != in.Handle {
		return httpx.Invalid("confirm_mismatch")
	}
	if open {
		return httpx.Conflict("orders_open")
	}
	rows, err := h.DB.Query(ctx, `select key, coalesce(out_key, ''), coalesce(poster_key, '') from media where owner_id = $1`, me)
	if err != nil {
		return err
	}
	keys, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) ([]string, error) {
		var a, b, c string
		err := row.Scan(&a, &b, &c)
		return []string{a, b, c}, err
	})
	if err != nil {
		return err
	}
	// Owned communities go too; their members lose them, which the owner accepted by deleting.
	if _, err := h.DB.Exec(ctx, `delete from users where id = $1`, me); err != nil {
		return err
	}
	go deleteBlobs(context.WithoutCancel(ctx), h.Blobs, keys)
	http.SetCookie(w, &http.Cookie{Name: auth.CookieName, Value: "", Path: "/", MaxAge: -1})
	httpx.NoContent(w)
	return nil
}

func deleteBlobs(ctx context.Context, b media.Blobs, keys [][]string) {
	for _, k := range keys {
		if err := b.Delete(ctx, k...); err != nil {
			slog.Error("blob delete failed; orphan left in bucket", "keys", k, "err", err)
		}
	}
}
