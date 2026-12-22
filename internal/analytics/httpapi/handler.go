// Package httpapi serves admin analytics over HTTP and marks logged-in requests as activity.
package httpapi

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"zencial/internal/analytics"
	"zencial/internal/platform/httpx"
)

type Handler struct{ Svc *analytics.Service }

func (h *Handler) Routes(r chi.Router) {
	r.Get("/admin/analytics", httpx.Handler(h.stats).ServeHTTP)
}

// Track marks the logged-in user as active; mount it after the auth middleware.
func Track(t *analytics.Tracker) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if id := httpx.Me(r); id != "" {
				t.Seen(id)
			}
			next.ServeHTTP(w, r)
		})
	}
}

type day struct {
	Day      string `json:"day"`
	Signups  int    `json:"signups"`
	Active   int    `json:"active"`
	Messages int    `json:"messages"`
}

type stats struct {
	Users       int     `json:"users"`
	Users7d     int     `json:"users_7d"`
	Users30d    int     `json:"users_30d"`
	Active1d    int     `json:"active_1d"`
	Active7d    int     `json:"active_7d"`
	Active30d   int     `json:"active_30d"`
	OnlineNow   int     `json:"online_now"`
	AvgMinutes  float64 `json:"avg_minutes"`
	Messages    int     `json:"messages"`
	Messages7d  int     `json:"messages_7d"`
	Messages30d int     `json:"messages_30d"`
	Posts       int     `json:"posts"`
	Posts30d    int     `json:"posts_30d"`
	Comments    int     `json:"comments"`
	Comments30d int     `json:"comments_30d"`
	Days        []day   `json:"days"`
}

func (h *Handler) stats(w http.ResponseWriter, r *http.Request) error {
	s, err := h.Svc.Stats(r.Context(), httpx.Me(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, stats{s.Users, s.Users7d, s.Users30d, s.Active1d, s.Active7d, s.Active30d, s.OnlineNow, s.AvgMinutes,
		s.Messages, s.Messages7d, s.Messages30d, s.Posts, s.Posts30d, s.Comments, s.Comments30d,
		httpx.Map(s.Days, func(d analytics.Day) day {
			return day{d.Day.Format(time.DateOnly), d.Signups, d.Active, d.Messages}
		})})
}
