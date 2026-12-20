// Package ffmpeg implements media.Transcoder with the ffmpeg and ffprobe binaries.
package ffmpeg

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"

	"zencial/internal/media"
)

type Transcoder struct{}

var _ media.Transcoder = Transcoder{}

// Uploads are untrusted: ffmpeg may only read local files, and only as these containers.
// Without this a playlist (HLS, concat) in an upload makes ffmpeg fetch URLs inside our network.
const (
	videoFormats = "mov,mp4,m4a,3gp,3g2,mj2,matroska,webm,avi"
	imageFormats = "image2,png_pipe,jpeg_pipe,webp_pipe,gif"
)

func safe(formats, in string) []string {
	return []string{"-protocol_whitelist", "file", "-format_whitelist", formats, "-i", in}
}

func run(ctx context.Context, name string, args ...string) (string, error) {
	var out, errb bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// Probe returns the first video stream's size and the file duration.
// It fails for anything ffprobe can't read as video, which is our real type check.
func (Transcoder) Probe(ctx context.Context, path string) (media.Probe, error) {
	out, err := run(ctx, "ffprobe", append([]string{"-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=width,height:format=duration", "-of", "default=nw=1"}, safe(videoFormats+","+imageFormats, path)...)...)
	if err != nil {
		return media.Probe{}, err
	}
	var p media.Probe
	for line := range strings.SplitSeq(out, "\n") {
		k, v, _ := strings.Cut(line, "=")
		switch k {
		case "width":
			p.Width, _ = strconv.Atoi(v)
		case "height":
			p.Height, _ = strconv.Atoi(v)
		case "duration":
			p.Duration, _ = strconv.ParseFloat(v, 64)
		}
	}
	if p.Width == 0 || p.Height == 0 {
		return p, fmt.Errorf("no video stream")
	}
	return p, nil
}

// ToWebP resizes to at most 2048px and strips all metadata (EXIF GPS etc.).
func (Transcoder) ToWebP(ctx context.Context, in, out string, animated bool) error {
	codec := "libwebp"
	if animated {
		codec = "libwebp_anim"
	}
	_, err := run(ctx, "ffmpeg", append(append([]string{"-v", "error", "-y"}, safe(imageFormats, in)...),
		"-vf", "scale='min(2048,iw)':'min(2048,ih)':force_original_aspect_ratio=decrease",
		"-map_metadata", "-1", "-c:v", codec, "-quality", "82", "-loop", "0", "-frames:v", frameCap(animated), out)...)
	return err
}

func frameCap(animated bool) string {
	if animated {
		return "1000"
	}
	return "1"
}

// ToMP4 transcodes to H.264/AAC with the long side at most 1280px, ready for streaming.
func (Transcoder) ToMP4(ctx context.Context, in, out string) error {
	_, err := run(ctx, "ffmpeg", append(append([]string{"-v", "error", "-y"}, safe(videoFormats, in)...),
		"-vf", "scale='if(gt(iw,ih),min(1280,iw),-2)':'if(gt(iw,ih),-2,min(1280,ih))'",
		"-c:v", "libx264", "-preset", "veryfast", "-crf", "23", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-b:a", "128k", "-movflags", "+faststart", "-map_metadata", "-1", out)...)
	return err
}

// Poster grabs a representative frame as WebP.
func (Transcoder) Poster(ctx context.Context, in, out string) error {
	_, err := run(ctx, "ffmpeg", append(append([]string{"-v", "error", "-y"}, safe(videoFormats, in)...),
		"-vf", "thumbnail", "-frames:v", "1", "-c:v", "libwebp", out)...)
	return err
}
