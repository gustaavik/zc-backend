// Package httpapi serves conversations over HTTP and renders live message events.
package httpapi

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"zencial/internal/messages"
	"zencial/internal/platform/httpx"
)

type Handler struct{ Svc *messages.Service }

func (h *Handler) Routes(r chi.Router) {
	r.Get("/conversations", httpx.Handler(h.list).ServeHTTP)
	r.Post("/conversations", httpx.Handler(h.open).ServeHTTP)
	r.Get("/conversations/{id}", httpx.Handler(h.get).ServeHTTP)
	r.Get("/conversations/{id}/messages", httpx.Handler(h.messages).ServeHTTP)
	r.Post("/conversations/{id}/messages", httpx.Handler(h.send).ServeHTTP)
	r.Post("/conversations/{id}/read", httpx.Handler(h.read).ServeHTTP)
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) error {
	cs, err := h.Svc.List(r.Context(), httpx.Me(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Map(cs, conversationOf))
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) error {
	c, err := h.Svc.Get(r.Context(), httpx.Me(r), chi.URLParam(r, "id"))
	if err != nil {
		return err
	}
	return httpx.OK(w, conversationOf(c))
}

func (h *Handler) open(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		UserIDs []string `json:"user_ids"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c, err := h.Svc.Open(r.Context(), httpx.Me(r), in.UserIDs)
	if err != nil {
		return err
	}
	return httpx.OK(w, conversationOf(c))
}

func (h *Handler) messages(w http.ResponseWriter, r *http.Request) error {
	ms, err := h.Svc.Messages(r.Context(), httpx.Me(r), chi.URLParam(r, "id"), httpx.Page(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Map(ms, messageOf))
}

func (h *Handler) send(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Body    string  `json:"body"`
		MediaID *string `json:"media_id"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	m, err := h.Svc.Send(r.Context(), httpx.Me(r), chi.URLParam(r, "id"), in.Body, in.MediaID)
	if err != nil {
		return err
	}
	return httpx.Created(w, messageOf(m))
}

func (h *Handler) read(w http.ResponseWriter, r *http.Request) error {
	if err := h.Svc.MarkRead(r.Context(), httpx.Me(r), chi.URLParam(r, "id")); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// Sender is the WebSocket hub.
type Sender interface {
	Send(userID string, event any)
}

// Live adapts the hub to messages.Live, sending the same JSON the API returns.
type Live struct{ Hub Sender }

func (l Live) Message(userID string, m messages.Message) {
	l.Hub.Send(userID, map[string]any{"type": "message", "message": messageOf(m)})
}

type conversation struct {
	ID            string       `json:"id"`
	LastMessageAt time.Time    `json:"last_message_at"`
	Members       []httpx.User `json:"members"`
	LastMessage   *preview     `json:"last_message"`
	Unread        int          `json:"unread"`
}

type preview struct {
	Body      string    `json:"body"`
	SenderID  string    `json:"sender_id"`
	CreatedAt time.Time `json:"created_at"`
	HasMedia  bool      `json:"has_media"`
}

func conversationOf(c messages.Conversation) conversation {
	j := conversation{ID: c.ID, LastMessageAt: c.LastMessageAt, Members: httpx.Users(c.Members), Unread: c.Unread}
	if p := c.Last; p != nil {
		j.LastMessage = &preview{p.Body, p.SenderID, p.CreatedAt, p.HasMedia}
	}
	return j
}

type message struct {
	ID             string       `json:"id"`
	ConversationID string       `json:"conversation_id"`
	Body           string       `json:"body"`
	CreatedAt      time.Time    `json:"created_at"`
	Sender         httpx.User   `json:"sender"`
	Media          *httpx.Media `json:"media"`
}

func messageOf(m messages.Message) message {
	j := message{ID: m.ID, ConversationID: m.ConversationID, Body: m.Body, CreatedAt: m.CreatedAt, Sender: httpx.UserOf(m.Sender)}
	if m.Media != nil {
		media := httpx.MediaOf(*m.Media)
		j.Media = &media
	}
	return j
}
