// Package moderation takes user reports and gives admins a queue to act on (DSA notice-and-action).
package moderation

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zencial/internal/auth"
	"zencial/internal/httpx"
	"zencial/internal/views"
)

type Handler struct{ DB *pgxpool.Pool }

func (h *Handler) Routes(r chi.Router) {
	r.Post("/reports", httpx.Handler(h.report).ServeHTTP)
	r.Group(func(r chi.Router) {
		r.Use(h.requireAdmin)
		r.Get("/admin/reports", httpx.Handler(h.queue).ServeHTTP)
		r.Post("/admin/reports/{id}", httpx.Handler(h.resolve).ServeHTTP)
	})
}

func (h *Handler) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var admin bool
		h.DB.QueryRow(r.Context(), `select is_admin from users where id = $1`, auth.UserID(r.Context())).Scan(&admin)
		if !admin {
			httpx.Fail(w, r, httpx.ErrForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *Handler) report(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		SubjectType string `json:"subject_type"`
		SubjectID   string `json:"subject_id"`
		Reason      string `json:"reason"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if _, err := h.DB.Exec(r.Context(), `insert into reports (reporter_id, subject_type, subject_id, reason) values ($1, $2, $3, $4)`,
		auth.UserID(r.Context()), in.SubjectType, in.SubjectID, in.Reason); err != nil {
		return err
	}
	httpx.NoContent(w)
	return nil
}

// preview shows admins what was reported, whatever its type.
const preview = `case r.subject_type
	when 'post' then (select json_build_object('text', p.body, 'author', u.handle, 'link', '/p/' || p.id) from posts p join users u on u.id = p.author_id where p.id = r.subject_id)
	when 'comment' then (select json_build_object('text', c.body, 'author', u.handle, 'link', '/p/' || c.post_id) from comments c join users u on u.id = c.author_id where c.id = r.subject_id)
	when 'listing' then (select json_build_object('text', l.title || E'\n' || l.description, 'author', u.handle, 'link', '/marketplace/' || l.id) from listings l join users u on u.id = l.seller_id where l.id = r.subject_id)
	when 'event' then (select json_build_object('text', e.title || E'\n' || e.description, 'author', u.handle, 'link', '/events/' || e.id) from events e join users u on u.id = e.host_id where e.id = r.subject_id)
	when 'community' then (select json_build_object('text', c.name || E'\n' || c.description, 'author', u.handle, 'link', '/c/' || c.slug) from communities c join users u on u.id = c.owner_id where c.id = r.subject_id)
	when 'user' then (select json_build_object('text', u.display_name || E'\n' || u.bio, 'author', u.handle, 'link', '/u/' || u.handle) from users u where u.id = r.subject_id)
	when 'message' then (select json_build_object('text', m.body, 'author', u.handle, 'link', null) from messages m join users u on u.id = m.sender_id where m.id = r.subject_id)
	end`

func (h *Handler) queue(w http.ResponseWriter, r *http.Request) error {
	b, err := views.JSON(r.Context(), h.DB, views.List(`select json_build_object('id', r.id, 'subject_type', r.subject_type,
		'subject_id', r.subject_id, 'reason', r.reason, 'created_at', r.created_at, 'reporter', `+views.User("u")+`,
		'subject', `+preview+`)
		from reports r join users u on u.id = r.reporter_id where r.status = 'open' order by r.created_at limit 100`))
	if err != nil {
		return err
	}
	httpx.JSON(w, 200, b)
	return nil
}

// remove deletes reported content by type. Users are not deleted here; that is a manual decision.
var remove = map[string]string{
	"post":      `update posts set deleted_at = now() where id = $1`,
	"comment":   `delete from comments where id = $1`,
	"listing":   `delete from listings where id = $1 and not exists (select 1 from orders o where o.listing_id = listings.id and o.status in ('pending', 'paid', 'shipped'))`,
	"event":     `delete from events where id = $1`,
	"community": `delete from communities where id = $1`,
	"message":   `delete from messages where id = $1`,
}

func (h *Handler) resolve(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Action string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx, id, me := r.Context(), chi.URLParam(r, "id"), auth.UserID(r.Context())
	var stype, sid string
	if err := h.DB.QueryRow(ctx, `select subject_type, subject_id from reports where id = $1`, id).Scan(&stype, &sid); err != nil {
		return err
	}
	status := "dismissed"
	if in.Action == "remove" {
		if q, ok := remove[stype]; ok {
			if _, err := h.DB.Exec(ctx, q, sid); err != nil {
				return err
			}
		}
		status = "resolved"
	}
	// Close every open report about the same thing.
	if _, err := h.DB.Exec(ctx, `update reports set status = $3, resolved_by = $2 where subject_type = $4 and subject_id = $1 and status = 'open'`,
		sid, me, status, stype); err != nil {
		return err
	}
	httpx.NoContent(w)
	return nil
}
