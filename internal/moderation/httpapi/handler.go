// Package httpapi serves reports and the admin queue over HTTP.
package httpapi

import (
	"context"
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
	r.Get("/admin/suspended", httpx.Handler(h.suspended).ServeHTTP)
	r.Get("/admin/users/{id}", httpx.Handler(h.history).ServeHTTP)
	r.Post("/admin/users/{id}/revoke", httpx.Handler(h.suspend).ServeHTTP)
	r.Delete("/admin/users/{id}/revoke", h.act((*moderation.Service).Restore))
	r.Post("/admin/users/{id}/warn", httpx.Handler(h.warn).ServeHTTP)
	r.Post("/admin/users/{id}/rename", httpx.Handler(h.rename).ServeHTTP)
	r.Delete("/admin/users/{id}/content", h.act((*moderation.Service).RemoveAll))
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
	Text     string  `json:"text"`
	Author   string  `json:"author"`
	Link     *string `json:"link"`
	AuthorID string  `json:"author_id"`
	Revoked  bool    `json:"revoked"`
}

func (h *Handler) queue(w http.ResponseWriter, r *http.Request) error {
	rs, err := h.Svc.Queue(r.Context(), httpx.Me(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Map(rs, func(x moderation.Report) report {
		j := report{x.ID, x.SubjectType, x.SubjectID, x.Reason, x.CreatedAt, httpx.UserOf(x.Reporter), nil}
		if p := x.Subject; p != nil {
			j.Subject = &preview{p.Text, p.Author, p.Link, p.AuthorID, p.Revoked}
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

// act serves an action that needs nothing but who does it to whom.
func (h *Handler) act(do func(s *moderation.Service, ctx context.Context, admin, user string) error) http.HandlerFunc {
	return httpx.Handler(func(w http.ResponseWriter, r *http.Request) error {
		if err := do(h.Svc, r.Context(), httpx.Me(r), chi.URLParam(r, "id")); err != nil {
			return err
		}
		return httpx.NoContent(w)
	}).ServeHTTP
}

func (h *Handler) suspend(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Reason string `json:"reason"`
		Note   string `json:"note"`
		Days   int    `json:"days"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if err := h.Svc.Suspend(r.Context(), httpx.Me(r), chi.URLParam(r, "id"), in.Reason, in.Note, in.Days); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (h *Handler) warn(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Reason string `json:"reason"`
		Note   string `json:"note"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if err := h.Svc.Warn(r.Context(), httpx.Me(r), chi.URLParam(r, "id"), in.Reason, in.Note); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (h *Handler) rename(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Handle      string `json:"handle"`
		DisplayName string `json:"display_name"`
		Reason      string `json:"reason"`
		Note        string `json:"note"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if err := h.Svc.Rename(r.Context(), httpx.Me(r), chi.URLParam(r, "id"), in.Handle, in.DisplayName, in.Reason, in.Note); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

type sanction struct {
	Kind      string      `json:"kind"`
	Reason    string      `json:"reason"`
	Note      string      `json:"note"`
	Until     *time.Time  `json:"until"`
	By        *httpx.User `json:"by"`
	CreatedAt time.Time   `json:"created_at"`
}

type pastReport struct {
	SubjectType string    `json:"subject_type"`
	Reason      string    `json:"reason"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"created_at"`
}

func (h *Handler) history(w http.ResponseWriter, r *http.Request) error {
	x, err := h.Svc.History(r.Context(), httpx.Me(r), chi.URLParam(r, "id"))
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{
		"revoked": x.Revoked, "until": x.Until,
		"sanctions": httpx.Map(x.Sanctions, func(s moderation.Sanction) sanction {
			return sanction{s.Kind, s.Reason, s.Note, s.Until, httpx.UserOrNil(s.By), s.CreatedAt}
		}),
		"reports": httpx.Map(x.Reports, func(p moderation.PastReport) pastReport { return pastReport(p) }),
	})
}

type suspended struct {
	httpx.User
	Reason string     `json:"reason"`
	Until  *time.Time `json:"until"`
}

func (h *Handler) suspended(w http.ResponseWriter, r *http.Request) error {
	xs, err := h.Svc.Suspended(r.Context(), httpx.Me(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Map(xs, func(x moderation.Suspended) suspended {
		return suspended{httpx.UserOf(x.User), x.Reason, x.Until}
	}))
}
