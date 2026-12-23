// Package httpapi serves friendships and blocks over HTTP.
package httpapi

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/time/rate"

	"zencial/internal/friends"
	"zencial/internal/platform/httpx"
)

type Handler struct{ Svc *friends.Service }

func (h *Handler) Routes(r chi.Router) {
	r.Get("/users/{id}/friends", httpx.Handler(h.list).ServeHTTP)
	r.Get("/friends/requests", httpx.Handler(h.requests).ServeHTTP)
	r.With(httpx.Limit(rate.Every(30*time.Second), 20, httpx.Me)).Post("/friends/{id}", httpx.Handler(h.add).ServeHTTP)
	r.Delete("/friends/{id}", httpx.Handler(h.remove).ServeHTTP)
	r.Get("/blocks", httpx.Handler(h.blocks).ServeHTTP)
	r.Put("/blocks/{id}", httpx.Handler(h.block).ServeHTTP)
	r.Delete("/blocks/{id}", httpx.Handler(h.unblock).ServeHTTP)
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) error {
	us, err := h.Svc.Friends(r.Context(), httpx.Me(r), chi.URLParam(r, "id"))
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Users(us))
}

func (h *Handler) requests(w http.ResponseWriter, r *http.Request) error {
	q, err := h.Svc.Requests(r.Context(), httpx.Me(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string][]httpx.User{"incoming": httpx.Users(q.Incoming), "outgoing": httpx.Users(q.Outgoing)})
}

func (h *Handler) add(w http.ResponseWriter, r *http.Request) error {
	rel, err := h.Svc.Add(r.Context(), httpx.Me(r), chi.URLParam(r, "id"))
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]string{"friendship": rel})
}

func (h *Handler) remove(w http.ResponseWriter, r *http.Request) error {
	if err := h.Svc.Remove(r.Context(), httpx.Me(r), chi.URLParam(r, "id")); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (h *Handler) blocks(w http.ResponseWriter, r *http.Request) error {
	us, err := h.Svc.Blocks(r.Context(), httpx.Me(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Users(us))
}

func (h *Handler) block(w http.ResponseWriter, r *http.Request) error {
	if err := h.Svc.Block(r.Context(), httpx.Me(r), chi.URLParam(r, "id")); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (h *Handler) unblock(w http.ResponseWriter, r *http.Request) error {
	if err := h.Svc.Unblock(r.Context(), httpx.Me(r), chi.URLParam(r, "id")); err != nil {
		return err
	}
	return httpx.NoContent(w)
}
