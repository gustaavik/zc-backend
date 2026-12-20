package auth

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/time/rate"

	"zencial/internal/httpx"
)

const CookieName = "zc_session"

type ctxKey struct{}

// UserID is the logged-in user's id, or "" for anonymous requests.
func UserID(ctx context.Context) string {
	id, _ := ctx.Value(ctxKey{}).(string)
	return id
}

func WithUser(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, ctxKey{}, id)
}

// Middleware attaches the session's user id to the request context.
func (s *Service) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie(CookieName); err == nil {
			if id := s.Authenticate(r.Context(), c.Value); id != "" {
				r = r.WithContext(WithUser(r.Context(), id))
			}
		}
		next.ServeHTTP(w, r)
	})
}

// Require rejects anonymous requests.
func Require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if UserID(r.Context()) == "" {
			httpx.Fail(w, r, httpx.ErrUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type Handler struct {
	Svc          *Service
	SecureCookie bool
}

func (h *Handler) Routes(r chi.Router) {
	r.Use(limitPerIP(rate.Every(6*time.Second), 10))
	r.Post("/signup", httpx.Handler(h.signup).ServeHTTP)
	r.Post("/login", httpx.Handler(h.login).ServeHTTP)
	r.Post("/logout", httpx.Handler(h.logout).ServeHTTP)
	r.Post("/reset/request", httpx.Handler(h.requestReset).ServeHTTP)
	r.Post("/reset", httpx.Handler(h.reset).ServeHTTP)
}

func (h *Handler) setCookie(w http.ResponseWriter, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: CookieName, Value: token, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: h.SecureCookie, SameSite: http.SameSiteLaxMode,
	})
}

func (h *Handler) signup(w http.ResponseWriter, r *http.Request) error {
	var in SignupInput
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	token, err := h.Svc.Signup(r.Context(), in)
	if err != nil {
		return err
	}
	h.setCookie(w, token, int(SessionTTL.Seconds()))
	httpx.NoContent(w)
	return nil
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
	h.setCookie(w, token, int(SessionTTL.Seconds()))
	httpx.NoContent(w)
	return nil
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) error {
	if c, err := r.Cookie(CookieName); err == nil {
		if err := h.Svc.Logout(r.Context(), c.Value); err != nil {
			return err
		}
	}
	h.setCookie(w, "", -1)
	httpx.NoContent(w)
	return nil
}

func (h *Handler) requestReset(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Email string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if err := h.Svc.RequestReset(r.Context(), in.Email); err != nil {
		return err
	}
	httpx.NoContent(w)
	return nil
}

func (h *Handler) reset(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Token, Password string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if err := h.Svc.ResetPassword(r.Context(), in.Token, in.Password); err != nil {
		return err
	}
	httpx.NoContent(w)
	return nil
}

// limitPerIP is a token bucket per client IP (set by chi's RealIP upstream).
// shortcut: in-memory and per-process; move to Redis/Postgres if the API runs as several replicas.
func limitPerIP(every rate.Limit, burst int) func(http.Handler) http.Handler {
	var mu sync.Mutex
	buckets := map[string]*rate.Limiter{}
	go func() {
		for range time.Tick(10 * time.Minute) {
			mu.Lock()
			clear(buckets)
			mu.Unlock()
		}
	}()
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			l, ok := buckets[r.RemoteAddr]
			if !ok {
				l = rate.NewLimiter(every, burst)
				buckets[r.RemoteAddr] = l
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
