// Package httpapi serves the data export as a zip and account deletion.
package httpapi

import (
	"archive/zip"
	"io"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	authhttp "zencial/internal/auth/httpapi"
	"zencial/internal/gdpr"
	"zencial/internal/platform/httpx"
)

type Handler struct {
	Svc          *gdpr.Service
	SecureCookie bool
}

func (h *Handler) Routes(r chi.Router) {
	r.Get("/me/export", h.export)
	r.Delete("/me", httpx.Handler(h.erase).ServeHTTP)
	r.Get("/admin/deletions", httpx.Handler(h.waiting).ServeHTTP)
	r.Delete("/admin/users/{id}", httpx.Handler(h.eraseNow).ServeHTTP)
}

type zipArchive struct{ zw *zip.Writer }

func (z zipArchive) Add(name string, r io.Reader, compress bool) error {
	method := zip.Store // media is already compressed
	if compress {
		method = zip.Deflate
	}
	f, err := z.zw.CreateHeader(&zip.FileHeader{Name: name, Method: method, Modified: time.Now()})
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	return err
}

func (h *Handler) export(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="zencial-data.zip"`)
	zw := zip.NewWriter(w)
	defer zw.Close()
	h.Svc.Export(r.Context(), httpx.Me(r), zipArchive{zw})
}

func (h *Handler) erase(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Handle string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if err := h.Svc.Erase(r.Context(), httpx.Me(r), in.Handle); err != nil {
		return err
	}
	authhttp.ClearSession(w, h.SecureCookie)
	return httpx.NoContent(w)
}

type waiting struct {
	httpx.User
	Email     string    `json:"email"`
	DeletesAt time.Time `json:"deletes_at"`
}

func (h *Handler) waiting(w http.ResponseWriter, r *http.Request) error {
	xs, err := h.Svc.Waiting(r.Context(), httpx.Me(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Map(xs, func(x gdpr.Waiting) waiting {
		return waiting{httpx.UserOf(x.User), x.Email, x.RequestedAt.Add(gdpr.Grace)}
	}))
}

func (h *Handler) eraseNow(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Handle string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if err := h.Svc.EraseNow(r.Context(), httpx.Me(r), chi.URLParam(r, "id"), in.Handle); err != nil {
		return err
	}
	return httpx.NoContent(w)
}
