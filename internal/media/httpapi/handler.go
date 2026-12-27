// Package httpapi takes uploads and serves media files over HTTP.
package httpapi

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/sync/semaphore"
	"golang.org/x/time/rate"

	"zencial/internal/core"
	"zencial/internal/media"
	"zencial/internal/platform/httpx"
)

type Handler struct{ Svc *media.Service }

// staging caps the bytes of uploads in /tmp at once; more wait their turn. Kubernetes stops the pod when /tmp passes
// 4 GB (deploy/k8s/api.yaml), and the video worker needs some of that.
var staging = semaphore.NewWeighted(5 << 29)

// Public: GET /{id}, GET /{id}/poster. Logged in: POST / (multipart field "file"; ?encrypted=1 stores it untouched,
// ?turns=1&x=0&y=0.25&width=1&height=0.5 turns and cuts a photo, see media.Edit).
func (h *Handler) Routes(r chi.Router) {
	r.Get("/{id}", httpx.Handler(h.serve).ServeHTTP)
	r.Get("/{id}/{variant}", httpx.Handler(h.serve).ServeHTTP)
	// 30 uploads, then one every 2 minutes: /tmp and the bucket are shared by everyone.
	r.With(httpx.Require, httpx.Limit(rate.Every(2*time.Minute), 30, httpx.Me)).Post("/", httpx.Handler(h.upload).ServeHTTP)
}

func (h *Handler) upload(w http.ResponseWriter, r *http.Request) error {
	encrypted := r.URL.Query().Get("encrypted") == "1"
	size := int64(media.MaxVideoBytes + 1<<20)
	if encrypted {
		size = media.MaxBlobBytes + 1<<20
	}
	edit, err := editOf(r.URL.Query())
	if err != nil {
		return err
	}
	if r.ContentLength > size {
		return core.Invalid("file_too_large")
	}
	if r.ContentLength >= 0 {
		size = r.ContentLength
	}
	if err := staging.Acquire(r.Context(), size); err != nil {
		return err
	}
	defer staging.Release(size)
	r.Body = http.MaxBytesReader(w, r.Body, size)
	mr, err := r.MultipartReader()
	if err != nil {
		return core.Invalid("bad_upload")
	}
	part, err := mr.NextPart()
	if err != nil || part.FormName() != "file" {
		return core.Invalid("bad_upload")
	}
	tmp, err := os.CreateTemp("", "zc-upload-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	n, err := io.Copy(tmp, part)
	tmp.Close()
	if err != nil {
		return core.Invalid("file_too_large")
	}
	var m media.Media
	if encrypted {
		m, err = h.Svc.UploadBlob(r.Context(), httpx.Me(r), tmp.Name(), n)
	} else {
		m, err = h.Svc.Upload(r.Context(), httpx.Me(r), tmp.Name(), n, edit)
	}
	if err != nil {
		return err
	}
	return httpx.Created(w, map[string]any{"id": m.ID, "kind": m.Kind, "status": m.Status, "width": m.Width, "height": m.Height})
}

// editOf reads the edit of a photo from the query; nil when there is none.
func editOf(q url.Values) (*media.Edit, error) {
	if !q.Has("turns") {
		return nil, nil
	}
	turns, err := strconv.Atoi(q.Get("turns"))
	e := media.Edit{Turns: turns}
	for k, v := range map[string]*float64{"x": &e.X, "y": &e.Y, "width": &e.Width, "height": &e.Height} {
		var bad error
		*v, bad = strconv.ParseFloat(q.Get(k), 64)
		err = errors.Join(err, bad)
	}
	if err != nil || !e.Valid() {
		return nil, core.Invalid("bad_upload")
	}
	return &e, nil
}

func (h *Handler) serve(w http.ResponseWriter, r *http.Request) error {
	obj, err := h.Svc.Open(r.Context(), chi.URLParam(r, "id"), chi.URLParam(r, "variant"), r.Header.Get("Range"))
	if errors.Is(err, media.ErrBadRange) {
		httpx.JSON(w, http.StatusRequestedRangeNotSatisfiable, map[string]string{"error": "bad_range"})
		return nil
	}
	if err != nil {
		return err
	}
	defer obj.Body.Close()
	hd := w.Header()
	hd.Set("Content-Type", obj.ContentType)
	hd.Set("Content-Length", strconv.FormatInt(obj.Length, 10))
	hd.Set("Accept-Ranges", "bytes")
	// Keys are random names and never rewritten.
	hd.Set("Cache-Control", "private, max-age=86400")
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
