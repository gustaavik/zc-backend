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
	r.Post("/oauth/exchange", httpx.Handler(h.exchange).ServeHTTP)
}

// appReturn is where the browser sends the native app back to; the app opened the flow with this redirect.
const appReturn = "zencial://oauth"

func (h *Handler) exchange(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Code, Verifier string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	token, err := h.Svc.Exchange(r.Context(), in.Code, in.Verifier)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]string{"token": token})
}

func (h *Handler) start(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	url, err := h.Svc.Start(r.Context(), chi.URLParam(r, "provider"), httpx.Me(r), q.Get("next"), q.Get("invite"), q.Get("app_challenge"))
	if err != nil {
		return err
	}
	if authhttp.IsApp(r) { // the app fetches this with its bearer token, then opens the URL in the browser
		return httpx.OK(w, map[string]string{"url": url})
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
	if res.App {
		dest := appReturn + "?ok=1"
		if errors.As(err, &e) {
			dest = appReturn + "?error=" + e.Code
		} else if err != nil {
			return err
		} else if res.AppCode != "" {
			dest = appReturn + "?code=" + res.AppCode
		}
		http.Redirect(w, r, dest, http.StatusSeeOther)
		return nil
	}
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
