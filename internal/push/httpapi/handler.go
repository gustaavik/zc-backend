// Package httpapi serves Web Push subscriptions over HTTP.
package httpapi

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"zencial/internal/platform/httpx"
	"zencial/internal/push"
)

type Handler struct{ Svc *push.Service }

func (h *Handler) Routes(r chi.Router) {
	r.Get("/push/key", httpx.Handler(func(w http.ResponseWriter, r *http.Request) error {
		return httpx.OK(w, map[string]string{"key": h.Svc.PublicKey})
	}).ServeHTTP)
	r.Post("/push/subscribe", httpx.Handler(h.subscribe).ServeHTTP)
	r.Post("/push/unsubscribe", httpx.Handler(h.unsubscribe).ServeHTTP)
}

type subscription struct {
	Endpoint string `json:"endpoint"`
	Keys     struct {
		P256dh string `json:"p256dh"`
		Auth   string `json:"auth"`
	} `json:"keys"`
}

func (h *Handler) subscribe(w http.ResponseWriter, r *http.Request) error {
	var in subscription
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if err := h.Svc.Subscribe(r.Context(), httpx.Me(r), push.Subscription{Endpoint: in.Endpoint, P256dh: in.Keys.P256dh, Auth: in.Keys.Auth}); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (h *Handler) unsubscribe(w http.ResponseWriter, r *http.Request) error {
	var in subscription
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if err := h.Svc.Unsubscribe(r.Context(), httpx.Me(r), in.Endpoint); err != nil {
		return err
	}
	return httpx.NoContent(w)
}
