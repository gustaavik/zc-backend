// Package httpapi runs the OAuth redirects and callbacks.
package httpapi

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"zencial/internal/auth"
	authhttp "zencial/internal/auth/httpapi"
	"zencial/internal/core"
	"zencial/internal/oauth"
	"zencial/internal/platform/httpx"
)

type Handler struct {
	Svc          *oauth.Service
	BaseURL      string // public site, e.g. https://zencial.net
	SecureCookie bool
}

func (h *Handler) Routes(r chi.Router) {
	r.Get("/providers", httpx.Handler(func(w http.ResponseWriter, r *http.Request) error { return httpx.OK(w, h.Svc.Names()) }).ServeHTTP)
	r.Get("/oauth/{provider}", httpx.Handler(h.start).ServeHTTP)
	r.Get("/oauth/{provider}/callback", httpx.Handler(h.callback).ServeHTTP)
	r.Post("/oauth/{provider}/callback", httpx.Handler(h.callback).ServeHTTP)
}

func (h *Handler) start(w http.ResponseWriter, r *http.Request) error {
	url, err := h.Svc.Start(r.Context(), chi.URLParam(r, "provider"), httpx.Me(r), r.URL.Query().Get("next"), r.URL.Query().Get("invite"))
	if err != nil {
		return err
	}
	http.Redirect(w, r, url, http.StatusFound)
	return nil
}

func (h *Handler) callback(w http.ResponseWriter, r *http.Request) error {
	name := chi.URLParam(r, "provider")
	if !h.Svc.Has(name) {
		return core.ErrNotFound
	}
	r.ParseForm() // Apple posts the code; others use the query string
	res, err := h.Svc.Callback(r.Context(), name, oauth.Callback{State: r.Form.Get("state"), Code: r.Form.Get("code"), Error: r.Form.Get("error")})
	var e *core.Error
	if errors.As(err, &e) { // tell the user on the page they came from
		dest := "/login"
		if res.Linking {
			dest = "/settings"
		}
		http.Redirect(w, r, h.BaseURL+dest+"?error="+e.Code, http.StatusSeeOther)
		return nil
	}
	if err != nil {
		return err
	}
	if res.Session != "" {
		authhttp.SetSession(w, res.Session, int(auth.SessionTTL.Seconds()), h.SecureCookie)
	}
	http.Redirect(w, r, h.BaseURL+res.Next, http.StatusSeeOther)
	return nil
}
