// Package httpapi serves auth over HTTP and owns the session cookie.
package httpapi

import (
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/time/rate"

	"zencial/internal/auth"
	"zencial/internal/platform/httpx"
)

const CookieName = "zc_session"

// SetSession writes the session cookie; an empty token with maxAge -1 clears it.
func SetSession(w http.ResponseWriter, token string, maxAge int, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name: CookieName, Value: token, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode,
	})
}

func ClearSession(w http.ResponseWriter, secure bool) { SetSession(w, "", -1, secure) }

// Token is the session token of a request: the native app sends it as a bearer token, the web as the cookie.
func Token(r *http.Request) string {
	if t, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		return t
	}
	if c, err := r.Cookie(CookieName); err == nil {
		return c.Value
	}
	return ""
}

// IsApp says the request comes from the native app, which keeps the token itself instead of a cookie.
func IsApp(r *http.Request) bool { return r.Header.Get("X-Client") == "app" }

// Middleware attaches the session's user id to the request context.
func Middleware(svc *auth.Service) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if t := Token(r); t != "" {
				id, err := svc.Authenticate(r.Context(), t)
				if err != nil { // not a 401: clients would think the user is logged out
					httpx.Fail(w, r, err)
					return
				}
				if id != "" {
					r = r.WithContext(httpx.WithUser(r.Context(), id))
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

type Handler struct {
	Svc          *auth.Service
	SecureCookie bool
}

func (h *Handler) Routes(r chi.Router) {
	// Only the endpoints that take a password, token or email are limited; logout and OAuth must always work.
	r.With(httpx.Limit(rate.Every(6*time.Second), 10, httpx.ClientIP)).Group(func(r chi.Router) {
		r.Post("/signup", httpx.Handler(h.signup).ServeHTTP)
		r.Post("/login", httpx.Handler(h.login).ServeHTTP)
		r.Post("/reset/request", httpx.Handler(h.requestReset).ServeHTTP)
		r.Post("/reset", httpx.Handler(h.reset).ServeHTTP)
		r.Post("/verify", httpx.Handler(h.verify).ServeHTTP)
		r.With(httpx.Require).Post("/verify/resend", httpx.Handler(h.resend).ServeHTTP)
	})
	r.Post("/logout", httpx.Handler(h.logout).ServeHTTP)
	r.Get("/signup", httpx.Handler(func(w http.ResponseWriter, r *http.Request) error {
		return httpx.OK(w, map[string]bool{"invite_only": h.Svc.InviteOnly})
	}).ServeHTTP)
}

func (h *Handler) loggedIn(w http.ResponseWriter, r *http.Request, token string) error {
	if IsApp(r) {
		return httpx.OK(w, map[string]string{"token": token})
	}
	SetSession(w, token, int(auth.SessionTTL.Seconds()), h.SecureCookie)
	return httpx.NoContent(w)
}

func (h *Handler) signup(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Email       string `json:"email"`
		Password    string `json:"password"`
		Handle      string `json:"handle"`
		DisplayName string `json:"display_name"`
		Locale      string `json:"locale"`
		AcceptTerms bool   `json:"accept_terms"`
		Invite      string `json:"invite"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	token, err := h.Svc.Signup(r.Context(), auth.Signup(in))
	if err != nil {
		return err
	}
	return h.loggedIn(w, r, token)
}

func (h *Handler) login(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Email, Password string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	token, err := h.Svc.Login(r.Context(), in.Email, in.Password)
	if err != nil {
		return err
	}
	return h.loggedIn(w, r, token)
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) error {
	if t := Token(r); t != "" {
		if err := h.Svc.Logout(r.Context(), t); err != nil {
			return err
		}
	}
	ClearSession(w, h.SecureCookie)
	return httpx.NoContent(w)
}

func (h *Handler) requestReset(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Email string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if err := h.Svc.RequestReset(r.Context(), in.Email); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (h *Handler) reset(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Token, Password string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if err := h.Svc.ResetPassword(r.Context(), in.Token, in.Password); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (h *Handler) verify(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Token string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if err := h.Svc.VerifyEmail(r.Context(), in.Token); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (h *Handler) resend(w http.ResponseWriter, r *http.Request) error {
	if err := h.Svc.ResendVerification(r.Context(), httpx.Me(r)); err != nil {
		return err
	}
	return httpx.NoContent(w)
}
