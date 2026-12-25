package media

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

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
	_, err := s.Upload(context.Background(), "u", path, 8)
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
func (sidewaysCodec) ToWebP(_ context.Context, _, out string, _ bool) error {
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
		m, err := s.Upload(context.Background(), "u", path, int64(len(head)))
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
	m, err := s.Upload(context.Background(), "u", path, 4)
	if err != nil || m.Width != 1536 || m.Height != 2048 {
		t.Fatalf("%dx%d, %v", m.Width, m.Height, err)
	}
}
