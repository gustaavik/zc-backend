// Package friends handles friend requests and friend lists.
package friends

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zencial/internal/auth"
	"zencial/internal/httpx"
	"zencial/internal/views"
)

type Notifier interface {
	Notify(ctx context.Context, userID, actorID, kind, subjectType, subjectID string)
}

type Handler struct {
	DB     *pgxpool.Pool
	Notify Notifier
}

func (h *Handler) Routes(r chi.Router) {
	r.Get("/users/{id}/friends", httpx.Handler(h.list).ServeHTTP)
	r.Get("/friends/requests", httpx.Handler(h.requests).ServeHTTP)
	r.Post("/friends/{id}", httpx.Handler(h.add).ServeHTTP)
	r.Delete("/friends/{id}", httpx.Handler(h.remove).ServeHTTP)
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) error {
	b, err := views.JSON(r.Context(), h.DB, views.List(`select `+views.User("u")+` from friendships f
		join users u on u.id = case when f.requester_id = $1 then f.addressee_id else f.requester_id end
		where f.status = 'accepted' and $1 in (f.requester_id, f.addressee_id) order by u.display_name`), chi.URLParam(r, "id"))
	if err != nil {
		return err
	}
	httpx.JSON(w, 200, b)
	return nil
}

func (h *Handler) requests(w http.ResponseWriter, r *http.Request) error {
	b, err := views.JSON(r.Context(), h.DB, `select json_build_object(
		'incoming', coalesce((select json_agg(`+views.User("u")+` order by f.created_at desc) from friendships f
			join users u on u.id = f.requester_id where f.addressee_id = $1 and f.status = 'pending'), '[]'::json),
		'outgoing', coalesce((select json_agg(`+views.User("u")+` order by f.created_at desc) from friendships f
			join users u on u.id = f.addressee_id where f.requester_id = $1 and f.status = 'pending'), '[]'::json))`,
		auth.UserID(r.Context()))
	if err != nil {
		return err
	}
	httpx.JSON(w, 200, b)
	return nil
}

// add sends a request, or accepts one if the other user already asked.
func (h *Handler) add(w http.ResponseWriter, r *http.Request) error {
	me, them := auth.UserID(r.Context()), chi.URLParam(r, "id")
	if me == them {
		return httpx.Invalid("self_friend")
	}
	tag, err := h.DB.Exec(r.Context(), `update friendships set status = 'accepted'
		where requester_id = $2 and addressee_id = $1 and status = 'pending'`, me, them)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 1 {
		h.Notify.Notify(r.Context(), them, me, "friend_accept", "user", me)
		httpx.JSON(w, 200, map[string]string{"friendship": "friends"})
		return nil
	}
	tag, err = h.DB.Exec(r.Context(), `insert into friendships (requester_id, addressee_id) values ($1, $2) on conflict do nothing`, me, them)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 1 {
		h.Notify.Notify(r.Context(), them, me, "friend_request", "user", me)
	}
	httpx.JSON(w, 200, map[string]string{"friendship": "outgoing"})
	return nil
}

// remove unfriends, cancels or declines.
func (h *Handler) remove(w http.ResponseWriter, r *http.Request) error {
	_, err := h.DB.Exec(r.Context(), `delete from friendships where
		(requester_id = $1 and addressee_id = $2) or (requester_id = $2 and addressee_id = $1)`,
		auth.UserID(r.Context()), chi.URLParam(r, "id"))
	if err != nil {
		return err
	}
	httpx.NoContent(w)
	return nil
}
