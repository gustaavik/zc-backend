package ffmpeg

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"testing"

	"zencial/internal/media"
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
		if err := (Transcoder{}).ToWebP(t.Context(), in, out, false, nil); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		p, err = Transcoder{}.Probe(t.Context(), out)
		if err != nil || p.Width != want[0] || p.Height != want[1] {
			t.Errorf("%s: became %dx%d, %v", name, p.Width, p.Height, err)
		}
	}
}

// A quarter of the picture has its own colour, so what is left shows which part was cut out.
func TestEditTurnsAndThenCuts(t *testing.T) {
	in := filepath.Join(t.TempDir(), "in.png")
	// red | lime
	// blue | yellow
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=red:s=800x600,format=rgb24,drawbox=400:0:400:300:lime:fill,"+
		"drawbox=0:300:400:300:blue:fill,drawbox=400:300:400:300:yellow:fill", "-frames:v", "1", in).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg can't make the test picture: %v: %s", err, out)
	}
	topLeft := func(turns int) *media.Edit { return &media.Edit{Turns: turns, Width: 0.5, Height: 0.5} }
	for _, c := range []struct {
		edit    *media.Edit
		w, h    int
		r, g, b bool
	}{
		{topLeft(0), 400, 300, true, false, false},
		{topLeft(1), 300, 400, false, false, true},
		{topLeft(2), 400, 300, true, true, false},
		{topLeft(3), 300, 400, false, true, false},
		{&media.Edit{X: 0.5, Y: 0.5, Width: 0.5, Height: 0.5}, 400, 300, true, true, false},
	} {
		out := filepath.Join(t.TempDir(), "out.webp")
		if err := (Transcoder{}).ToWebP(t.Context(), in, out, false, c.edit); err != nil {
			t.Fatal(err)
		}
		p, err := Transcoder{}.Probe(t.Context(), out)
		if err != nil || p.Width != c.w || p.Height != c.h {
			t.Errorf("%+v: %dx%d, %v", c.edit, p.Width, p.Height, err)
		}
		px, err := exec.Command("ffmpeg", "-v", "error", "-i", out, "-vf", "scale=1:1", "-f", "rawvideo", "-pix_fmt", "rgb24", "-").Output()
		if err != nil || len(px) != 3 || (px[0] > 128) != c.r || (px[1] > 128) != c.g || (px[2] > 128) != c.b {
			t.Errorf("%+v: colour %v, %v", c.edit, px, err)
		}
	}
}

func TestEditedGIFStillMoves(t *testing.T) {
	in, out := filepath.Join(t.TempDir(), "in.gif"), filepath.Join(t.TempDir(), "out.webp")
	if msg, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=d=1:r=5:s=200x100", in).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg can't make the test GIF: %v: %s", err, msg)
	}
	if err := (Transcoder{}).ToWebP(t.Context(), in, out, true, &media.Edit{Turns: 1, Y: 0.25, Width: 1, Height: 0.5}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	// WebP: one ANMF chunk per frame; VP8X holds the size minus one, in 24 bits
	if n := bytes.Count(b, []byte("ANMF")); n != 5 {
		t.Errorf("%d frames", n)
	}
	if i := bytes.Index(b, []byte("VP8X")); i < 0 || int(b[i+12])+1 != 100 || int(b[i+15])+1 != 100 {
		t.Errorf("wrong size: % x", b[:min(len(b), 40)])
	}
}

// clip makes a one second test video; args come after the inputs.
func clip(t *testing.T, size, name string, args ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	args = append(append([]string{"-v", "error", "-f", "lavfi", "-i", "testsrc=d=1:r=30:s=" + size, "-f", "lavfi", "-i", "sine=d=1",
		"-metadata", "location=+55.6761+012.5683/", "-pix_fmt", "yuv420p", "-c:a", "aac"}, args...), path)
	if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg can't make the test video: %v: %s", err, out)
	}
	return path
}

func videoHash(t *testing.T, path string) string {
	t.Helper()
	out, err := exec.Command("ffmpeg", "-v", "error", "-i", path, "-map", "0:v:0", "-c", "copy", "-bsf:v", "h264_mp4toannexb",
		"-f", "md5", "-").Output()
	if err != nil {
		return "" // not H.264
	}
	return string(out)
}

func TestOnlyFinishedVideosAreCopied(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("needs ffmpeg")
	}
	// Turning a finished video on its side only sets a flag, as phones do.
	upright := clip(t, "1280x720", "in.mp4", "-c:v", "libx264")
	turned := filepath.Join(t.TempDir(), "turned.mp4")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-display_rotation", "90", "-i", upright, "-c", "copy", turned).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg can't rotate: %v: %s", err, out)
	}
	for name, c := range map[string]struct {
		in     string
		copied bool
		w, h   int
	}{
		"finished":     {upright, true, 1280, 720},
		"finished mov": {clip(t, "720x1280", "in.mov", "-c:v", "libx264"), true, 720, 1280},
		"full range":   {clip(t, "640x360", "in.mp4", "-c:v", "libx264", "-vf", "scale=out_range=pc", "-pix_fmt", "yuvj420p"), true, 640, 360},
		"rotated":      {turned, true, 720, 1280},
		"too large":    {clip(t, "1920x1080", "in.mp4", "-c:v", "libx264"), false, 1280, 720},
		"HEVC":         {clip(t, "1280x720", "in.mp4", "-c:v", "libx265"), false, 1280, 720},
		"other audio":  {clip(t, "1280x720", "in.mp4", "-c:v", "libx264", "-c:a", "libmp3lame"), false, 1280, 720},
		"too fast":     {clip(t, "640x360", "in.mp4", "-c:v", "libx264", "-r", "120"), false, 640, 360},
		"high bitrate": {clip(t, "1280x720", "in.mp4", "-c:v", "libx264", "-qp", "0", "-vf", "noise=alls=40:allf=t"), false, 1280, 720},
	} {
		out := filepath.Join(t.TempDir(), "out.mp4")
		if err := (Transcoder{}).ToMP4(t.Context(), c.in, out); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if copied := videoHash(t, c.in) == videoHash(t, out); copied != c.copied {
			t.Errorf("%s: copied %v, want %v", name, copied, c.copied)
		}
		if p, err := (Transcoder{}).Probe(t.Context(), out); err != nil || p.Width != c.w || p.Height != c.h {
			t.Errorf("%s: %dx%d, %v", name, p.Width, p.Height, err)
		}
		if b, _ := os.ReadFile(out); bytes.Contains(b, []byte("+55.6761")) {
			t.Errorf("%s: still says where it was filmed", name)
		}
	}
}
