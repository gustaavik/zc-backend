// Package httpapi serves reports and the admin queue over HTTP.
package httpapi

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/time/rate"

	"zencial/internal/moderation"
	"zencial/internal/platform/httpx"
)

type Handler struct{ Svc *moderation.Service }

func (h *Handler) Routes(r chi.Router) {
	r.With(httpx.Limit(rate.Every(time.Minute), 10, httpx.Me)).Post("/reports", httpx.Handler(h.report).ServeHTTP)
	r.Get("/admin/reports", httpx.Handler(h.queue).ServeHTTP)
	r.Post("/admin/reports/{id}", httpx.Handler(h.resolve).ServeHTTP)
}

func (h *Handler) report(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		SubjectType string `json:"subject_type"`
		SubjectID   string `json:"subject_id"`
		Reason      string `json:"reason"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if err := h.Svc.Report(r.Context(), httpx.Me(r), in.SubjectType, in.SubjectID, in.Reason); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

type report struct {
	ID          string     `json:"id"`
	SubjectType string     `json:"subject_type"`
	SubjectID   string     `json:"subject_id"`
	Reason      string     `json:"reason"`
	CreatedAt   time.Time  `json:"created_at"`
	Reporter    httpx.User `json:"reporter"`
	Subject     *preview   `json:"subject"`
}

type preview struct {
	Text   string  `json:"text"`
	Author string  `json:"author"`
	Link   *string `json:"link"`
}

func (h *Handler) queue(w http.ResponseWriter, r *http.Request) error {
	rs, err := h.Svc.Queue(r.Context(), httpx.Me(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Map(rs, func(x moderation.Report) report {
		j := report{x.ID, x.SubjectType, x.SubjectID, x.Reason, x.CreatedAt, httpx.UserOf(x.Reporter), nil}
		if p := x.Subject; p != nil {
			j.Subject = &preview{p.Text, p.Author, p.Link}
		}
		return j
	}))
}

func (h *Handler) resolve(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Action string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if err := h.Svc.Resolve(r.Context(), httpx.Me(r), chi.URLParam(r, "id"), in.Action); err != nil {
		return err
	}
	return httpx.NoContent(w)
}
