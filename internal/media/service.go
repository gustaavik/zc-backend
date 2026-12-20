// Package media takes uploads, normalises them with ffmpeg and serves them from S3.
package media

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"zencial/internal/httpx"
	"zencial/internal/storage"
)

const (
	MaxImageBytes = 20 << 20
	MaxVideoBytes = 500 << 20
	maxVideoSecs  = 600
)

type Media struct {
	ID, OwnerID, Kind, Status, Mime, Key, OutKey, PosterKey string
	Width, Height                                           int
	Size                                                    int64
}

type Blobs interface {
	Put(ctx context.Context, key, contentType string, body io.ReadSeeker, size int64) error
	Get(ctx context.Context, key, rng string) (*storage.Object, error)
	Delete(ctx context.Context, keys ...string) error
}

type Store interface {
	Create(ctx context.Context, m Media) (string, error)
	Get(ctx context.Context, id string) (Media, error)
	ClaimVideo(ctx context.Context) (Media, error)
	MarkReady(ctx context.Context, id, outKey, posterKey string, w, h int) error
	MarkFailed(ctx context.Context, id string) error
}

type Service struct {
	Store Store
	Blobs Blobs
}

var imageTypes = map[string]bool{"image/jpeg": true, "image/png": true, "image/gif": true, "image/webp": true}

func newKey(prefix string) string {
	b := make([]byte, 16)
	rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// Upload stores the file at path (a temp file the caller removes).
// Images are converted right away; videos are queued for the worker.
func (s *Service) Upload(ctx context.Context, ownerID, path string, size int64) (Media, error) {
	head := make([]byte, 512)
	f, err := os.Open(path)
	if err != nil {
		return Media{}, err
	}
	n, _ := io.ReadFull(f, head)
	f.Close()
	mime := http.DetectContentType(head[:n])

	if imageTypes[mime] {
		if size > MaxImageBytes {
			return Media{}, httpx.Invalid("file_too_large")
		}
		return s.uploadImage(ctx, ownerID, path, mime, size)
	}
	if size > MaxVideoBytes {
		return Media{}, httpx.Invalid("file_too_large")
	}
	p, err := probeVideo(ctx, path)
	if err != nil {
		return Media{}, httpx.Invalid("media_type")
	}
	if p.Duration > maxVideoSecs {
		return Media{}, httpx.Invalid("video_too_long")
	}
	m := Media{OwnerID: ownerID, Kind: "video", Status: "processing", Mime: "video/mp4", Key: newKey("uploads/"), Size: size, Width: p.Width, Height: p.Height}
	if err := s.putFile(ctx, m.Key, "application/octet-stream", path); err != nil {
		return Media{}, err
	}
	m.ID, err = s.Store.Create(ctx, m)
	return m, err
}

func (s *Service) uploadImage(ctx context.Context, ownerID, path, mime string, size int64) (Media, error) {
	p, err := probeVideo(ctx, path) // ffprobe reads images as one-frame video
	if err != nil {
		return Media{}, httpx.Invalid("media_type")
	}
	out := path + ".webp"
	defer os.Remove(out)
	if err := toWebP(ctx, path, out, mime == "image/gif"); err != nil {
		slog.Warn("image convert failed", "err", err)
		return Media{}, httpx.Invalid("media_type")
	}
	w, h := fit(p.Width, p.Height, 2048)
	m := Media{OwnerID: ownerID, Kind: "image", Status: "ready", Mime: "image/webp", Key: newKey("media/"), Size: size, Width: w, Height: h}
	m.OutKey = m.Key
	if err := s.putFile(ctx, m.Key, m.Mime, out); err != nil {
		return Media{}, err
	}
	m.ID, err = s.Store.Create(ctx, m)
	return m, err
}

// fit scales w×h down so neither side exceeds max.
func fit(w, h, max int) (int, int) {
	if w <= max && h <= max {
		return w, h
	}
	if w >= h {
		return max, h * max / w
	}
	return w * max / h, max
}

func (s *Service) putFile(ctx context.Context, key, contentType, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	return s.Blobs.Put(ctx, key, contentType, f, st.Size())
}

// RunWorker transcodes queued videos until ctx is done.
func (s *Service) RunWorker(ctx context.Context) {
	for ctx.Err() == nil {
		m, err := s.Store.ClaimVideo(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			select {
			case <-ctx.Done():
			case <-time.After(3 * time.Second):
			}
			continue
		}
		if err != nil {
			slog.Error("claim video", "err", err)
			time.Sleep(5 * time.Second)
			continue
		}
		if err := s.processVideo(ctx, m); err != nil {
			slog.Error("video transcode failed", "media", m.ID, "err", err)
			s.Store.MarkFailed(ctx, m.ID)
		}
	}
}

func (s *Service) processVideo(ctx context.Context, m Media) error {
	dir, err := os.MkdirTemp("", "zc-video-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	in, out, post := filepath.Join(dir, "in"), filepath.Join(dir, "out.mp4"), filepath.Join(dir, "poster.webp")

	obj, err := s.Blobs.Get(ctx, m.Key, "")
	if err != nil {
		return err
	}
	f, err := os.Create(in)
	if err != nil {
		obj.Body.Close()
		return err
	}
	_, err = io.Copy(f, obj.Body)
	obj.Body.Close()
	f.Close()
	if err != nil {
		return err
	}

	if err := toMP4(ctx, in, out); err != nil {
		return err
	}
	if err := poster(ctx, out, post); err != nil {
		return err
	}
	p, err := probeVideo(ctx, out)
	if err != nil {
		return err
	}
	outKey, posterKey := newKey("media/"), newKey("media/")
	if err := s.putFile(ctx, outKey, "video/mp4", out); err != nil {
		return err
	}
	if err := s.putFile(ctx, posterKey, "image/webp", post); err != nil {
		return err
	}
	if err := s.Store.MarkReady(ctx, m.ID, outKey, posterKey, p.Width, p.Height); err != nil {
		return err
	}
	return s.Blobs.Delete(ctx, m.Key)
}

// Open returns the processed blob for a media id; variant "poster" gives a video's poster frame.
func (s *Service) Open(ctx context.Context, id, variant, rng string) (*storage.Object, error) {
	m, err := s.Store.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	key := m.OutKey
	if variant == "poster" {
		key = m.PosterKey
	}
	if m.Status != "ready" || key == "" {
		return nil, httpx.ErrNotFound
	}
	obj, err := s.Blobs.Get(ctx, key, rng)
	if err != nil && strings.Contains(err.Error(), "InvalidRange") {
		return nil, &httpx.Error{Status: http.StatusRequestedRangeNotSatisfiable, Code: "bad_range"}
	}
	return obj, err
}
