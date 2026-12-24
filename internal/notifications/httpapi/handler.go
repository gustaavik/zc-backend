// Package httpapi serves notifications over HTTP and the WebSocket hub.
package httpapi

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"zencial/internal/notifications"
	"zencial/internal/platform/httpx"
)

type Handler struct{ Svc *notifications.Service }

func (h *Handler) Routes(r chi.Router) {
	r.Get("/notifications", httpx.Handler(h.list).ServeHTTP)
	r.Post("/notifications/read", httpx.Handler(h.markRead).ServeHTTP)
}

type notification struct {
	ID          string      `json:"id"`
	Kind        string      `json:"kind"`
	SubjectType string      `json:"subject_type"`
	SubjectID   string      `json:"subject_id"`
	CreatedAt   time.Time   `json:"created_at"`
	Read        bool        `json:"read"`
	Actor       *httpx.User `json:"actor"`
	Winner      *string     `json:"winner"`
	Slug        *string     `json:"slug"`
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) error {
	ns, err := h.Svc.List(r.Context(), httpx.Me(r), httpx.Page(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Map(ns, func(n notifications.Notification) notification {
		return notification{n.ID, n.Kind, n.SubjectType, n.SubjectID, n.CreatedAt, n.Read, httpx.UserOrNil(n.Actor), n.Winner, n.Slug}
	}))
}

func (h *Handler) markRead(w http.ResponseWriter, r *http.Request) error {
	if err := h.Svc.MarkAllRead(r.Context(), httpx.Me(r)); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// Sender is the WebSocket hub.
type Sender interface {
	Send(userID string, event any)
}

// Live adapts the hub to notifications.Live.
type Live struct{ Hub Sender }

func (l Live) Notification(userID, kind string) {
	l.Hub.Send(userID, map[string]string{"type": "notification", "kind": kind})
}
