// Package notifications stores activity notifications and pushes them live.
package notifications

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zencial/internal/auth"
	"zencial/internal/httpx"
	"zencial/internal/views"
)

// Sender delivers a live event to a user's open tabs.
type Sender interface {
	Send(userID string, event any)
}

// Pusher delivers an offline notification (Web Push). May be nil.
type Pusher interface {
	Push(ctx context.Context, userID, kind, actorName, url string)
}

type Service struct {
	DB   *pgxpool.Pool
	Live Sender
	Push Pusher
}

// Notify never fails the caller: a lost notification beats a failed comment.
func (s *Service) Notify(ctx context.Context, userID, actorID, kind, subjectType, subjectID string) {
	var actorName, url string
	err := s.DB.QueryRow(ctx, `with n as (insert into notifications (user_id, actor_id, kind, subject_type, subject_id)
			values ($1, $2, $3, $4, $5))
		select display_name, '/u/' || handle from users where id = $2`, userID, actorID, kind, subjectType, subjectID).
		Scan(&actorName, &url)
	if err != nil {
		slog.Warn("notify failed", "err", err)
		return
	}
	s.Live.Send(userID, map[string]string{"type": "notification", "kind": kind})
	if s.Push != nil {
		if subjectType == "post" {
			url = "/p/" + subjectID
		}
		go s.Push.Push(context.WithoutCancel(ctx), userID, kind, actorName, url)
	}
}

func (s *Service) Routes(r chi.Router) {
	r.Get("/notifications", httpx.Handler(s.list).ServeHTTP)
	r.Post("/notifications/read", httpx.Handler(s.markRead).ServeHTTP)
}

func (s *Service) list(w http.ResponseWriter, r *http.Request) error {
	before, limit := httpx.Page(r)
	b, err := views.JSON(r.Context(), s.DB, views.List(`select json_build_object('id', n.id, 'kind', n.kind,
		'subject_type', n.subject_type, 'subject_id', n.subject_id, 'created_at', n.created_at, 'read', n.read_at is not null,
		'actor', `+views.User("u")+`)
		from notifications n left join users u on u.id = n.actor_id
		where n.user_id = $1 and ($2::uuid is null or n.id < $2) order by n.id desc limit $3`),
		auth.UserID(r.Context()), before, limit)
	if err != nil {
		return err
	}
	httpx.JSON(w, 200, b)
	return nil
}

func (s *Service) markRead(w http.ResponseWriter, r *http.Request) error {
	_, err := s.DB.Exec(r.Context(), `update notifications set read_at = now() where user_id = $1 and read_at is null`, auth.UserID(r.Context()))
	if err != nil {
		return err
	}
	httpx.NoContent(w)
	return nil
}
