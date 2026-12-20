// Package users serves profiles and the logged-in user's settings.
package users

import (
	"context"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zencial/internal/auth"
	"zencial/internal/httpx"
	"zencial/internal/views"
)

type Update struct {
	DisplayName *string `json:"display_name"`
	Bio         *string `json:"bio"`
	Location    *string `json:"location"`
	AvatarID    *string `json:"avatar_id"`
	CoverID     *string `json:"cover_id"`
	Locale      *string `json:"locale"`
}

type Store interface {
	Me(ctx context.Context, id string) ([]byte, error)
	Profile(ctx context.Context, viewer, handle string) ([]byte, error)
	Update(ctx context.Context, id string, u Update) error
	Search(ctx context.Context, viewer, q string, limit int) ([]byte, error)
}

type Handler struct{ Store Store }

func (h *Handler) Routes(r chi.Router) {
	r.Get("/me", httpx.Handler(h.me).ServeHTTP)
	r.Patch("/me", httpx.Handler(h.update).ServeHTTP)
	r.Get("/users", httpx.Handler(h.search).ServeHTTP)
	r.Get("/users/{handle}", httpx.Handler(h.profile).ServeHTTP)
}

func (h *Handler) me(w http.ResponseWriter, r *http.Request) error {
	b, err := h.Store.Me(r.Context(), auth.UserID(r.Context()))
	if err != nil {
		return err
	}
	httpx.JSON(w, 200, b)
	return nil
}

func (h *Handler) profile(w http.ResponseWriter, r *http.Request) error {
	b, err := h.Store.Profile(r.Context(), auth.UserID(r.Context()), chi.URLParam(r, "handle"))
	if err != nil {
		return err
	}
	httpx.JSON(w, 200, b)
	return nil
}

func (h *Handler) search(w http.ResponseWriter, r *http.Request) error {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if utf8.RuneCountInString(q) < 2 {
		httpx.JSON(w, 200, []byte("[]"))
		return nil
	}
	_, limit := httpx.Page(r)
	b, err := h.Store.Search(r.Context(), auth.UserID(r.Context()), q, limit)
	if err != nil {
		return err
	}
	httpx.JSON(w, 200, b)
	return nil
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request) error {
	var u Update
	if err := httpx.Decode(w, r, &u); err != nil {
		return err
	}
	if u.DisplayName != nil {
		*u.DisplayName = strings.TrimSpace(*u.DisplayName)
	}
	if u.Locale != nil && *u.Locale != "da" && *u.Locale != "en" {
		return httpx.Invalid("locale_invalid")
	}
	if err := h.Store.Update(r.Context(), auth.UserID(r.Context()), u); err != nil {
		return err
	}
	return h.me(w, r)
}

type PG struct{ DB *pgxpool.Pool }

func (p PG) Me(ctx context.Context, id string) ([]byte, error) {
	return views.JSON(ctx, p.DB, `select json_build_object('id', id, 'email', email, 'handle', handle,
		'display_name', display_name, 'bio', bio, 'location', location, 'avatar_id', avatar_id, 'cover_id', cover_id,
		'locale', locale, 'is_admin', is_admin, 'verified', verified_at is not null, 'has_password', password_hash is not null,
		'providers', coalesce((select json_agg(provider) from oauth_identities o where o.user_id = users.id), '[]'::json),
		'unread_notifications', (select count(*) from notifications n where n.user_id = users.id and n.read_at is null),
		'unread_messages', (select count(*) from conversation_members cm join messages m on m.conversation_id = cm.conversation_id
			where cm.user_id = users.id and m.created_at > cm.last_read_at and m.sender_id <> users.id))
		from users where id = $1`, id)
}

// friendship is the viewer's ($1) relation to user u.
const friendship = `case when u.id = $1 then 'self'
	when exists (select 1 from friendships f where f.status = 'accepted' and
		((f.requester_id = $1 and f.addressee_id = u.id) or (f.requester_id = u.id and f.addressee_id = $1))) then 'friends'
	when exists (select 1 from friendships f where f.requester_id = $1 and f.addressee_id = u.id) then 'outgoing'
	when exists (select 1 from friendships f where f.requester_id = u.id and f.addressee_id = $1) then 'incoming'
	else 'none' end`

func (p PG) Profile(ctx context.Context, viewer, handle string) ([]byte, error) {
	return views.JSON(ctx, p.DB, `select json_build_object('id', u.id, 'handle', u.handle, 'display_name', u.display_name,
		'bio', u.bio, 'location', u.location, 'avatar_id', u.avatar_id, 'cover_id', u.cover_id,
		'verified', u.verified_at is not null, 'created_at', u.created_at,
		'friendship', `+friendship+`,
		'friend_count', (select count(*) from friendships f where f.status = 'accepted' and u.id in (f.requester_id, f.addressee_id)))
		from users u where u.handle = $2`, viewer, handle)
}

func (p PG) Update(ctx context.Context, id string, u Update) error {
	// Avatar/cover must be the user's own ready image.
	_, err := p.DB.Exec(ctx, `update users set
		display_name = coalesce($2, display_name), bio = coalesce($3, bio), location = coalesce($4, location),
		avatar_id = case when $5::text is null then avatar_id when $5 = '' then null
			else (select m.id from media m where m.id = $5::uuid and m.owner_id = $1 and m.kind = 'image') end,
		cover_id = case when $6::text is null then cover_id when $6 = '' then null
			else (select m.id from media m where m.id = $6::uuid and m.owner_id = $1 and m.kind = 'image') end,
		locale = coalesce($7, locale)
		where id = $1`, id, u.DisplayName, u.Bio, u.Location, u.AvatarID, u.CoverID, u.Locale)
	return err
}

func (p PG) Search(ctx context.Context, viewer, q string, limit int) ([]byte, error) {
	return views.JSON(ctx, p.DB, views.List(`select json_build_object('user', `+views.User("u")+`, 'friendship', `+friendship+`)
		from users u where (u.handle::text || ' ' || u.display_name) ilike '%' || $2 || '%'
		order by similarity(u.handle::text || ' ' || u.display_name, $2) desc limit $3`), viewer, escapeLike(q), limit)
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
