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
	"time"

	"zencial/internal/core"
)

type Service struct {
	Repo  Repository
	Blobs Blobs
	Codec Transcoder
}

// converting caps image conversions at once: decoding one 50 MP photo takes about 200 MB.
var converting = make(chan struct{}, 2)

var imageTypes = map[string]bool{"image/jpeg": true, "image/png": true, "image/gif": true, "image/webp": true, "image/heic": true}

// isHEIC knows iPhone photos by their header: http.DetectContentType doesn't.
func isHEIC(head []byte) bool {
	if len(head) < 12 || string(head[4:8]) != "ftyp" {
		return false
	}
	brand := string(head[8:12])
	return brand == "heic" || brand == "heix" || brand == "mif1"
}

func newKey(prefix string) string {
	b := make([]byte, 16)
	rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// Upload stores the file at path (a temp file the caller removes).
// Images are converted right away; videos are queued for the worker. edit is for photos, and nil for none.
func (s *Service) Upload(ctx context.Context, ownerID, path string, size int64, edit *Edit) (Media, error) {
	head := make([]byte, 512)
	f, err := os.Open(path)
	if err != nil {
		return Media{}, err
	}
	n, _ := io.ReadFull(f, head)
	f.Close()
	mime := http.DetectContentType(head[:n])
	if isHEIC(head[:n]) {
		mime = "image/heic"
	}

	if imageTypes[mime] {
		if size > MaxImageBytes {
			return Media{}, core.Invalid("file_too_large")
		}
		return s.uploadImage(ctx, ownerID, path, mime, size, edit)
	}
	if size > MaxVideoBytes {
		return Media{}, core.Invalid("file_too_large")
	}
	p, err := s.Codec.Probe(ctx, path)
	if err != nil {
		return Media{}, core.Invalid("media_type")
	}
	if p.Width*p.Height > maxPixels {
		return Media{}, core.Invalid("image_too_large")
	}
	if p.Duration > maxVideoSecs {
		return Media{}, core.Invalid("video_too_long")
	}
	m := Media{OwnerID: ownerID, Kind: "video", Status: "processing", Mime: "video/mp4", Key: newKey("uploads/"), Size: size, Width: p.Width, Height: p.Height}
	if err := s.putFile(ctx, m.Key, "application/octet-stream", path); err != nil {
		return Media{}, err
	}
	m.ID, err = s.Repo.Create(ctx, m)
	return m, err
}

// UploadBlob stores an end-to-end encrypted file as is: the server can't read, check or convert it.
func (s *Service) UploadBlob(ctx context.Context, ownerID, path string, size int64) (Media, error) {
	if size > MaxBlobBytes {
		return Media{}, core.Invalid("file_too_large")
	}
	m := Media{OwnerID: ownerID, Kind: "blob", Status: "ready", Mime: "application/octet-stream", Key: newKey("media/"), Size: size}
	m.OutKey = m.Key
	if err := s.putFile(ctx, m.Key, m.Mime, path); err != nil {
		return Media{}, err
	}
	var err error
	m.ID, err = s.Repo.Create(ctx, m)
	return m, err
}

func (s *Service) uploadImage(ctx context.Context, ownerID, path, mime string, size int64, edit *Edit) (Media, error) {
	p, err := s.Codec.Probe(ctx, path)
	if err != nil {
		return Media{}, core.Invalid("media_type")
	}
	if p.Width*p.Height > maxPixels {
		return Media{}, core.Invalid("image_too_large")
	}
	select {
	case converting <- struct{}{}:
		defer func() { <-converting }()
	case <-ctx.Done():
		return Media{}, ctx.Err()
	}
	if mime == "image/gif" {
		edit = nil // no client edits these, and their size below is taken from the upload
	}
	out := path + ".webp"
	defer os.Remove(out)
	if err := s.Codec.ToWebP(ctx, path, out, mime == "image/gif", edit); err != nil {
		slog.Warn("image convert failed", "err", err)
		return Media{}, core.Invalid("media_type")
	}
	w, h := fit(p.Width, p.Height, 2048)
	// Phone photos are often stored sideways with an EXIF rotation, which the conversion applies: measure the result.
	// GIFs have no EXIF, and production's ffprobe can't read the animated WebP they become.
	if mime != "image/gif" {
		if p, err = s.Codec.Probe(ctx, out); err != nil {
			return Media{}, err
		}
		w, h = p.Width, p.Height
	}
	m := Media{OwnerID: ownerID, Kind: "image", Status: "ready", Mime: "image/webp", Key: newKey("media/"), Size: size, Width: w, Height: h}
	m.OutKey = m.Key
	if err := s.putFile(ctx, m.Key, m.Mime, out); err != nil {
		return Media{}, err
	}
	m.ID, err = s.Repo.Create(ctx, m)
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
		m, err := s.Repo.ClaimVideo(ctx)
		if errors.Is(err, core.ErrNotFound) {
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
		// Below the 30-minute reclaim, so a stuck ffmpeg is killed before another worker takes the video.
		jobCtx, cancel := context.WithTimeout(ctx, 20*time.Minute)
		err = s.processVideo(jobCtx, m)
		cancel()
		if err != nil {
			slog.Error("video transcode failed", "media", m.ID, "err", err)
			s.Repo.MarkFailed(context.WithoutCancel(ctx), m.ID) // also on shutdown, or it isn't retried for 30 minutes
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

	if err := s.Codec.ToMP4(ctx, in, out); err != nil {
		return err
	}
	if err := s.Codec.Poster(ctx, out, post); err != nil {
		return err
	}
	p, err := s.Codec.Probe(ctx, out)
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
	return s.Repo.MarkReady(ctx, m.ID, outKey, posterKey, p.Width, p.Height)
}

// RunCleanup deletes uploads that were never attached to anything within a day, and the files of all deleted media, hourly.
func (s *Service) RunCleanup(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		if err := s.cleanup(ctx); err != nil && !errors.Is(err, context.Canceled) {
			slog.Error("media cleanup failed", "err", err) // what is left stays in the trash for the next round
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Service) cleanup(ctx context.Context) error {
	if err := s.Repo.DeleteOrphans(ctx, 24*time.Hour); err != nil {
		return err
	}
	for {
		keys, err := s.Repo.Trash(ctx)
		if err != nil || len(keys) == 0 {
			return err
		}
		if err := s.Blobs.Delete(ctx, keys...); err != nil {
			return err
		}
		if err := s.Repo.EmptyTrash(ctx, keys); err != nil {
			return err
		}
	}
}

// Open returns the processed blob for a media id; variant "poster" gives a video's poster frame.
func (s *Service) Open(ctx context.Context, id, variant, rng string) (*Object, error) {
	m, err := s.Repo.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	key := m.OutKey
	if variant == "poster" {
		key = m.PosterKey
	}
	if m.Status != "ready" || key == "" {
		return nil, core.ErrNotFound
	}
	return s.Blobs.Get(ctx, key, rng)
}
