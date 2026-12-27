package media

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"zencial/internal/core"
)

type bigCodec struct{ Transcoder }

func (bigCodec) Probe(context.Context, string) (Probe, error) {
	return Probe{Width: 40000, Height: 40000}, nil
}

// A small file can still decode to gigabytes: it is refused on its pixel count, before ffmpeg decodes it.
func TestUploadRefusesPixelBombs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bomb")
	if err := os.WriteFile(path, []byte("\x89PNG\r\n\x1a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Service{Codec: bigCodec{}}
	_, err := s.Upload(context.Background(), "u", path, 8, nil)
	if err == nil || err.Error() != core.Invalid("image_too_large").Error() {
		t.Fatalf("got %v", err)
	}
}

// sidewaysCodec is a phone photo: stored landscape, upright once converted.
type sidewaysCodec struct{ Transcoder }

func (sidewaysCodec) Probe(_ context.Context, path string) (Probe, error) {
	if filepath.Ext(path) == ".webp" {
		return Probe{Width: 1536, Height: 2048}, nil
	}
	return Probe{Width: 4000, Height: 3000}, nil
}
func (sidewaysCodec) ToWebP(_ context.Context, _, out string, _ bool, _ *Edit) error {
	return os.WriteFile(out, []byte("x"), 0o600)
}

// Go's own sniffing doesn't know HEIC, and an MP4 starts almost the same way.
func TestUploadTellsHEICFromVideo(t *testing.T) {
	for head, kind := range map[string]string{
		"\x00\x00\x00\x24ftypheic": "image",
		"\x00\x00\x00\x24ftypmif1": "image",
		"\x00\x00\x00\x20ftypisom": "video",
	} {
		path := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(path, []byte(head), 0o600); err != nil {
			t.Fatal(err)
		}
		s := &Service{Codec: sidewaysCodec{}, Blobs: noBlobs{}, Repo: noRepo{}}
		m, err := s.Upload(context.Background(), "u", path, int64(len(head)), nil)
		if err != nil || m.Kind != kind {
			t.Errorf("%q: got %q, %v", head, m.Kind, err)
		}
	}
}

type noBlobs struct{ Blobs }

func (noBlobs) Put(context.Context, string, string, io.ReadSeeker, int64) error { return nil }

type noRepo struct{ Repository }

func (noRepo) Create(context.Context, Media) (string, error) { return "m", nil }

func TestRotatedPhotoKeepsItsShownSize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "photo")
	if err := os.WriteFile(path, []byte("\xff\xd8\xff\xe0"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Service{Codec: sidewaysCodec{}, Blobs: noBlobs{}, Repo: noRepo{}}
	m, err := s.Upload(context.Background(), "u", path, 4, nil)
	if err != nil || m.Width != 1536 || m.Height != 2048 {
		t.Fatalf("%dx%d, %v", m.Width, m.Height, err)
	}
}

// Production's ffprobe can't read animated WebP, so a GIF's size is worked out from the edit.
func TestEditedGIFGetsItsNewSize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gif")
	if err := os.WriteFile(path, []byte("GIF89a"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Service{Codec: sidewaysCodec{}, Blobs: noBlobs{}, Repo: noRepo{}} // 4000×3000
	for _, c := range []struct {
		edit *Edit
		w, h int
	}{
		{nil, 2048, 1536},
		{&Edit{Turns: 1, X: 0.1, Width: 0.5, Height: 0.25}, 1500, 1000},
	} {
		m, err := s.Upload(context.Background(), "u", path, 6, c.edit)
		if err != nil || m.Width != c.w || m.Height != c.h {
			t.Errorf("%+v: %dx%d, %v", c.edit, m.Width, m.Height, err)
		}
	}
}

type trashRepo struct {
	Repository
	trash []string
}

func (r *trashRepo) DeleteOrphans(context.Context, time.Duration) error { return nil }
func (r *trashRepo) Trash(context.Context) ([]string, error)            { return r.trash, nil }
func (r *trashRepo) EmptyTrash(context.Context, []string) error {
	r.trash = nil
	return nil
}

type flakyBlobs struct {
	Blobs
	down bool
}

func (b *flakyBlobs) Delete(context.Context, ...string) error {
	if b.down {
		return errors.New("storage down")
	}
	return nil
}

// A file is only forgotten once it is gone from storage.
func TestCleanupKeepsWhatItCouldNotDelete(t *testing.T) {
	repo, blobs := &trashRepo{trash: []string{"k"}}, &flakyBlobs{down: true}
	s := &Service{Repo: repo, Blobs: blobs}
	if err := s.cleanup(context.Background()); err == nil || len(repo.trash) != 1 {
		t.Fatalf("storage down: err %v, trash %v", err, repo.trash)
	}
	blobs.down = false
	if err := s.cleanup(context.Background()); err != nil || len(repo.trash) != 0 {
		t.Fatalf("storage back: err %v, trash %v", err, repo.trash)
	}
}
