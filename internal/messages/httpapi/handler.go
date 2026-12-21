// Package httpapi serves conversations over HTTP and renders live message events.
package httpapi

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/time/rate"

	"zencial/internal/messages"
	"zencial/internal/platform/httpx"
)

type Handler struct{ Svc *messages.Service }

func (h *Handler) Routes(r chi.Router) {
	r.Get("/conversations", httpx.Handler(h.list).ServeHTTP)
	// Limits on what lands in other people's inboxes; generous for real chatting.
	r.With(httpx.Limit(rate.Every(30*time.Second), 10, httpx.Me)).Post("/conversations", httpx.Handler(h.open).ServeHTTP)
	r.Get("/conversations/{id}", httpx.Handler(h.get).ServeHTTP)
	r.Get("/conversations/{id}/messages", httpx.Handler(h.messages).ServeHTTP)
	r.With(httpx.Limit(rate.Every(time.Second), 30, httpx.Me)).Post("/conversations/{id}/messages", httpx.Handler(h.send).ServeHTTP)
	r.Post("/conversations/{id}/read", httpx.Handler(h.read).ServeHTTP)
	r.Put("/messages/{id}/reaction", httpx.Handler(h.react).ServeHTTP)
	r.Delete("/messages/{id}/reaction", httpx.Handler(h.unreact).ServeHTTP)
	r.Get("/conversations/{id}/keys", httpx.Handler(h.publicKeys).ServeHTTP)
	r.Get("/e2e/key", httpx.Handler(h.keyPair).ServeHTTP)
	r.Put("/e2e/key", httpx.Handler(h.setKeyPair).ServeHTTP)
}

// keyPair: []byte fields travel as base64 in JSON.
type keyPair struct {
	PublicKey []byte `json:"public_key"`
	SealedKey []byte `json:"sealed_key"`
	Salt      []byte `json:"salt"`
}

func (h *Handler) keyPair(w http.ResponseWriter, r *http.Request) error {
	k, err := h.Svc.KeyPair(r.Context(), httpx.Me(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, keyPair(k))
}

func (h *Handler) setKeyPair(w http.ResponseWriter, r *http.Request) error {
	var in keyPair
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if err := h.Svc.SetKeyPair(r.Context(), httpx.Me(r), messages.KeyPair(in)); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (h *Handler) publicKeys(w http.ResponseWriter, r *http.Request) error {
	keys, err := h.Svc.PublicKeys(r.Context(), httpx.Me(r), chi.URLParam(r, "id"))
	if err != nil {
		return err
	}
	return httpx.OK(w, keys)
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
		Body       string            `json:"body"`
		MediaID    *string           `json:"media_id"`
		Ciphertext []byte            `json:"ciphertext"`
		Keys       map[string][]byte `json:"keys"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	m, err := h.Svc.Send(r.Context(), httpx.Me(r), chi.URLParam(r, "id"), messages.Outgoing(in))
	if err != nil {
		return err
	}
	return httpx.Created(w, messageOf(m))
}

func (h *Handler) react(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Emoji      string `json:"emoji"`
		Ciphertext []byte `json:"ciphertext"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if err := h.Svc.React(r.Context(), httpx.Me(r), chi.URLParam(r, "id"), messages.Reaction{Emoji: in.Emoji, Ciphertext: in.Ciphertext}); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (h *Handler) unreact(w http.ResponseWriter, r *http.Request) error {
	if err := h.Svc.Unreact(r.Context(), httpx.Me(r), chi.URLParam(r, "id")); err != nil {
		return err
	}
	return httpx.NoContent(w)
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

func (l Live) Reaction(userID string, e messages.ReactionEvent) {
	l.Hub.Send(userID, map[string]any{"type": "reaction", "conversation_id": e.ConversationID, "message_id": e.MessageID,
		"reaction": reactionOf(e.Reaction), "removed": e.Removed})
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
	sealed
}

// sealed: both null for a plaintext message.
type sealed struct {
	Ciphertext []byte `json:"ciphertext"`
	Key        []byte `json:"key"`
}

func conversationOf(c messages.Conversation) conversation {
	j := conversation{ID: c.ID, LastMessageAt: c.LastMessageAt, Members: httpx.Users(c.Members), Unread: c.Unread}
	if p := c.Last; p != nil {
		j.LastMessage = &preview{p.Body, p.SenderID, p.CreatedAt, p.HasMedia, sealed(p.Sealed)}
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
	Reactions      []reaction   `json:"reactions"`
	sealed
}

// reaction: emoji in a plaintext conversation, ciphertext (base64) in an encrypted one.
type reaction struct {
	UserID     string `json:"user_id"`
	Emoji      string `json:"emoji,omitempty"`
	Ciphertext []byte `json:"ciphertext,omitempty"`
}

func reactionOf(r messages.Reaction) reaction { return reaction(r) }

func messageOf(m messages.Message) message {
	j := message{ID: m.ID, ConversationID: m.ConversationID, Body: m.Body, CreatedAt: m.CreatedAt, Sender: httpx.UserOf(m.Sender), sealed: sealed(m.Sealed),
		Reactions: httpx.Map(m.Reactions, reactionOf)}
	if m.Media != nil {
		media := httpx.MediaOf(*m.Media)
		j.Media = &media
	}
	return j
}
