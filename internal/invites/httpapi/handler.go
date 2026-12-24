// Package httpapi serves the admin's invite list over HTTP.
package httpapi

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"zencial/internal/invites"
	"zencial/internal/platform/httpx"
)

type Handler struct{ Svc *invites.Service }

func (h *Handler) Routes(r chi.Router) {
	r.Get("/admin/invites", httpx.Handler(h.list).ServeHTTP)
	r.Post("/admin/invites", httpx.Handler(h.create).ServeHTTP)
	r.Delete("/admin/invites/{id}", httpx.Handler(h.revoke).ServeHTTP)
}

type invite struct {
	ID        string     `json:"id"`
	Code      string     `json:"code"`
	Note      string     `json:"note"`
	MaxUses   int        `json:"max_uses"`
	Uses      int        `json:"uses"`
	ExpiresAt *time.Time `json:"expires_at"`
	RevokedAt *time.Time `json:"revoked_at"`
	CreatedAt time.Time  `json:"created_at"`
	Signups   []signup   `json:"signups"`
}

type signup struct {
	httpx.User
	Revoked bool `json:"revoked"`
}

func present(x invites.Invite) invite {
	return invite{x.ID, x.Code, x.Note, x.MaxUses, x.Uses, x.ExpiresAt, x.RevokedAt, x.CreatedAt,
		httpx.Map(x.Signups, func(s invites.Signup) signup { return signup{httpx.UserOf(s.User), s.Revoked} })}
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) error {
	xs, err := h.Svc.List(r.Context(), httpx.Me(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Map(xs, present))
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Note    string `json:"note"`
		MaxUses int    `json:"max_uses"`
		Days    int    `json:"days"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	x, err := h.Svc.Create(r.Context(), httpx.Me(r), in.Note, in.MaxUses, in.Days)
	if err != nil {
		return err
	}
	return httpx.Created(w, present(x))
}

func (h *Handler) revoke(w http.ResponseWriter, r *http.Request) error {
	if err := h.Svc.Revoke(r.Context(), httpx.Me(r), chi.URLParam(r, "id")); err != nil {
		return err
	}
	return httpx.NoContent(w)
}
