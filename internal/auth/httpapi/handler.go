// Package httpapi serves auth over HTTP and owns the session cookie.
package httpapi

import (
	"maps"
	"net"
	"net/http"
	"sync"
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

// Middleware attaches the session's user id to the request context.
func Middleware(svc *auth.Service) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if c, err := r.Cookie(CookieName); err == nil {
				if id := svc.Authenticate(r.Context(), c.Value); id != "" {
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
	r.With(limitPerIP(rate.Every(6*time.Second), 10)).Group(func(r chi.Router) {
		r.Post("/signup", httpx.Handler(h.signup).ServeHTTP)
		r.Post("/login", httpx.Handler(h.login).ServeHTTP)
		r.Post("/reset/request", httpx.Handler(h.requestReset).ServeHTTP)
		r.Post("/reset", httpx.Handler(h.reset).ServeHTTP)
		r.Post("/verify", httpx.Handler(h.verify).ServeHTTP)
		r.With(httpx.Require).Post("/verify/resend", httpx.Handler(h.resend).ServeHTTP)
	})
	r.Post("/logout", httpx.Handler(h.logout).ServeHTTP)
}

func (h *Handler) loggedIn(w http.ResponseWriter, token string) error {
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
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	token, err := h.Svc.Signup(r.Context(), auth.Signup(in))
	if err != nil {
		return err
	}
	return h.loggedIn(w, token)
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
	return h.loggedIn(w, token)
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) error {
	if c, err := r.Cookie(CookieName); err == nil {
		if err := h.Svc.Logout(r.Context(), c.Value); err != nil {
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

// limitPerIP is a token bucket per client IP (set by chi's RealIP upstream).
// shortcut: in-memory and per-process; move to Redis/Postgres if the API runs as several replicas.
func limitPerIP(every rate.Limit, burst int) func(http.Handler) http.Handler {
	var mu sync.Mutex
	buckets := map[string]*rate.Limiter{}
	go func() {
		for range time.Tick(10 * time.Minute) {
			mu.Lock()
			// Forget only limiters that have refilled; clearing all would hand every attacker a fresh budget.
			maps.DeleteFunc(buckets, func(_ string, l *rate.Limiter) bool { return l.Tokens() >= float64(burst) })
			mu.Unlock()
		}
	}()
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip := r.RemoteAddr
			if host, _, err := net.SplitHostPort(ip); err == nil {
				ip = host // without a proxy RemoteAddr carries the port, which changes per connection
			}
			mu.Lock()
			l, ok := buckets[ip]
			if !ok {
				l = rate.NewLimiter(every, burst)
				buckets[ip] = l
			}
			mu.Unlock()
			if !l.Allow() {
				httpx.JSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate_limited"})
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
