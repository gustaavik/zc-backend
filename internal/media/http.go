package media

import (
	"io"
	"net/http"
	"os"
	"strconv"

	"github.com/go-chi/chi/v5"

	"zencial/internal/auth"
	"zencial/internal/httpx"
)

type Handler struct{ Svc *Service }

// Public: GET /{id}, GET /{id}/poster. Authenticated: POST / (multipart field "file").
func (h *Handler) Routes(r chi.Router) {
	r.Get("/{id}", httpx.Handler(h.serve).ServeHTTP)
	r.Get("/{id}/{variant}", httpx.Handler(h.serve).ServeHTTP)
	r.With(auth.Require).Post("/", httpx.Handler(h.upload).ServeHTTP)
}

func (h *Handler) upload(w http.ResponseWriter, r *http.Request) error {
	r.Body = http.MaxBytesReader(w, r.Body, MaxVideoBytes+1<<20)
	mr, err := r.MultipartReader()
	if err != nil {
		return httpx.Invalid("bad_upload")
	}
	part, err := mr.NextPart()
	if err != nil || part.FormName() != "file" {
		return httpx.Invalid("bad_upload")
	}
	tmp, err := os.CreateTemp("", "zc-upload-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	size, err := io.Copy(tmp, part)
	tmp.Close()
	if err != nil {
		return httpx.Invalid("file_too_large")
	}
	m, err := h.Svc.Upload(r.Context(), auth.UserID(r.Context()), tmp.Name(), size)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusCreated, map[string]any{
		"id": m.ID, "kind": m.Kind, "status": m.Status, "width": m.Width, "height": m.Height,
	})
	return nil
}

func (h *Handler) serve(w http.ResponseWriter, r *http.Request) error {
	obj, err := h.Svc.Open(r.Context(), chi.URLParam(r, "id"), chi.URLParam(r, "variant"), r.Header.Get("Range"))
	if err != nil {
		return err
	}
	defer obj.Body.Close()
	hd := w.Header()
	hd.Set("Content-Type", obj.ContentType)
	hd.Set("Content-Length", strconv.FormatInt(obj.Length, 10))
	hd.Set("Accept-Ranges", "bytes")
	// Keys are content-addressed by random name and never rewritten.
	hd.Set("Cache-Control", "public, max-age=31536000, immutable")
	hd.Set("X-Content-Type-Options", "nosniff")
	status := http.StatusOK
	if obj.ContentRange != "" {
		hd.Set("Content-Range", obj.ContentRange)
		status = http.StatusPartialContent
	}
	w.WriteHeader(status)
	io.Copy(w, obj.Body)
	return nil
}
