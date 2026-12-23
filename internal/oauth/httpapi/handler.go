// Package httpapi runs the OAuth redirects and callbacks.
package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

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
	if token == "" { // linked to the logged-in user, whose session stays the same
		token = authhttp.Token(r)
	}
	return httpx.OK(w, map[string]string{"token": token})
}

func (h *Handler) start(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	url, state, err := h.Svc.Start(r.Context(), chi.URLParam(r, "provider"), httpx.Me(r), q.Get("next"), q.Get("invite"), q.Get("app_challenge"))
	if err != nil {
		return err
	}
	if authhttp.IsApp(r) { // the app fetches this with its bearer token, then opens the URL in the browser
		return httpx.OK(w, map[string]string{"url": url})
	}
	h.setState(w, state, 600)
	http.Redirect(w, r, url, http.StatusFound)
	return nil
}

// appleName reads the name Apple posts next to the code, only on a person's first sign-in; "" without one.
func appleName(user string) string {
	var u struct {
		Name struct{ FirstName, LastName string }
	}
	if json.Unmarshal([]byte(user), &u) != nil {
		return ""
	}
	return strings.TrimSpace(u.Name.FirstName + " " + u.Name.LastName)
}

const stateCookie = "zc_oauth"

// setState ties the flow to this browser; maxAge -1 clears it.
func (h *Handler) setState(w http.ResponseWriter, state string, maxAge int) {
	c := &http.Cookie{Name: stateCookie, Value: state, Path: "/api/auth/oauth", MaxAge: maxAge, HttpOnly: true, SameSite: http.SameSiteLaxMode}
	if h.SecureCookie {
		c.Secure, c.SameSite = true, http.SameSiteNoneMode // Apple returns with a cross-site POST, which Lax cookies miss
	}
	http.SetCookie(w, c)
}

func (h *Handler) callback(w http.ResponseWriter, r *http.Request) error {
	name := chi.URLParam(r, "provider")
	if !h.Svc.Has(name) {
		return core.ErrNotFound
	}
	r.ParseForm() // Apple posts the code; others use the query string
	browser := ""
	if c, err := r.Cookie(stateCookie); err == nil {
		browser = c.Value
		h.setState(w, "", -1)
	}
	res, err := h.Svc.Callback(r.Context(), name, oauth.Callback{Browser: browser, State: r.Form.Get("state"), Code: r.Form.Get("code"), Error: r.Form.Get("error"),
		Name: appleName(r.Form.Get("user"))})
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
