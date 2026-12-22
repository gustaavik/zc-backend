// Package httpapi serves music search and previews.
package httpapi

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/time/rate"

	"zencial/internal/core"
	"zencial/internal/music"
	"zencial/internal/platform/httpx"
)

type Handler struct{ Svc *music.Service }

type track struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Artist string `json:"artist"`
	Cover  string `json:"cover"`
}

func trackOf(t core.Track) track { return track{t.ID, t.Title, t.Artist, t.Cover} }

func (h *Handler) Routes(r chi.Router) {
	// Deezer allows 50 requests per 5 s for the whole server; keep one user from using it all.
	r.With(httpx.Limit(rate.Every(time.Second), 10, httpx.Me)).Get("/music/search", httpx.Handler(h.search).ServeHTTP)
	r.With(httpx.Limit(rate.Every(time.Second), 30, httpx.Me)).Get("/music/{id}/preview", httpx.Handler(h.preview).ServeHTTP)
}

func (h *Handler) search(w http.ResponseWriter, r *http.Request) error {
	ts, err := h.Svc.Search(r.Context(), r.URL.Query().Get("q"))
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Map(ts, trackOf))
}

// preview redirects to the catalogue's audio, so the clip streams from its CDN, not through the API.
func (h *Handler) preview(w http.ResponseWriter, r *http.Request) error {
	u, err := h.Svc.Preview(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "private, max-age=300")
	http.Redirect(w, r, u, http.StatusFound)
	return nil
}
