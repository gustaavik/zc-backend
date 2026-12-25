package ffmpeg

import (
	"os/exec"
	"path/filepath"
	"regexp"
	"testing"
)

// tiled.heic is built like an iPhone photo: 512px tiles and a 90° rotation. plain.heic is one picture.
func TestHEICBecomesOneUprightPicture(t *testing.T) {
	// Older ffmpeg can't join the tiles. Builds from git have no such version number and are tested.
	out, err := exec.Command("ffmpeg", "-version").Output()
	if err != nil || regexp.MustCompile(`^ffmpeg version n?([0-7]\.|8\.0)`).Match(out) {
		t.Skip("needs ffmpeg 8.1 or newer")
	}
	for name, want := range map[string][2]int{"tiled.heic": {800, 1200}, "plain.heic": {1200, 800}} {
		in, out := filepath.Join("testdata", name), filepath.Join(t.TempDir(), "out.webp")
		p, err := Transcoder{}.Probe(t.Context(), in)
		if err != nil || p.Width != 1200 || p.Height != 800 {
			t.Fatalf("%s: probed %dx%d, %v", name, p.Width, p.Height, err)
		}
		if err := (Transcoder{}).ToWebP(t.Context(), in, out, false); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		p, err = Transcoder{}.Probe(t.Context(), out)
		if err != nil || p.Width != want[0] || p.Height != want[1] {
			t.Errorf("%s: became %dx%d, %v", name, p.Width, p.Height, err)
		}
	}
}
