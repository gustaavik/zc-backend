package media

import (
	"context"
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
