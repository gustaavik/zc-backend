// Package ffmpeg implements media.Transcoder with the ffmpeg and ffprobe binaries.
package ffmpeg

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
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
	imageFormats = "image2,png_pipe,jpeg_pipe,webp_pipe,gif,mov" // mov reads HEIC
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
// A HEIC lists the whole picture and its 512px tiles: the largest size counts, or the pixel limit is bypassed.
func (Transcoder) Probe(ctx context.Context, path string) (media.Probe, error) {
	out, err := run(ctx, "ffprobe", append([]string{"-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream_group_component=width,height:stream=width,height:stream_side_data=rotation:format=duration", "-of", "default=nw=1"}, safe(videoFormats+","+imageFormats, path)...)...)
	if err != nil {
		return media.Probe{}, err
	}
	var p media.Probe
	sideways := false
	for line := range strings.SplitSeq(out, "\n") {
		k, v, _ := strings.Cut(line, "=")
		switch k {
		case "width":
			n, _ := strconv.Atoi(v)
			p.Width = max(p.Width, n)
		case "height":
			n, _ := strconv.Atoi(v)
			p.Height = max(p.Height, n)
		case "rotation":
			r, _ := strconv.Atoi(v)
			sideways = r%180 != 0
		case "duration":
			p.Duration, _ = strconv.ParseFloat(v, 64)
		}
	}
	if p.Width == 0 || p.Height == 0 {
		return p, fmt.Errorf("no video stream")
	}
	if sideways {
		p.Width, p.Height = p.Height, p.Width
	}
	return p, nil
}

// tiled reports whether an image is stored as a grid of tiles, like HEIC photos from iPhones.
func tiled(ctx context.Context, path string) (bool, error) {
	out, err := run(ctx, "ffprobe", append([]string{"-v", "error",
		"-show_entries", "stream_group_component=nb_tiles", "-of", "default=nw=1"}, safe(imageFormats, path)...)...)
	return strings.Contains(out, "nb_tiles="), err
}

// ToWebP makes the edit, resizes to at most 2048px and strips all metadata (EXIF GPS etc.).
func (Transcoder) ToWebP(ctx context.Context, in, out string, animated bool, edit *media.Edit) error {
	codec := "libwebp"
	if animated {
		codec = "libwebp_anim"
	}
	grid, err := tiled(ctx, in)
	if err != nil {
		return err
	}
	filter, scale := "-vf", "scale='min(2048,iw)':'min(2048,ih)':force_original_aspect_ratio=decrease"
	if edit != nil {
		// ffmpeg has already turned the picture upright here, as the browser showed it. Less than 2px can't be cut out.
		scale = [4]string{"", "transpose=clock,", "hflip,vflip,", "transpose=cclock,"}[edit.Turns] +
			fmt.Sprintf("crop='max(2,iw*%f)':'max(2,ih*%f)':'iw*%f':'ih*%f',", edit.Width, edit.Height, edit.X, edit.Y) + scale
	}
	if grid {
		// ffmpeg joins the tiles in a complex filter, and refuses -vf on top of that.
		filter, scale = "-filter_complex", "[0:g:0]"+scale
	}
	_, err = run(ctx, "ffmpeg", append(append([]string{"-v", "error", "-y"}, safe(imageFormats, in)...),
		filter, scale,
		"-map_metadata", "-1", "-c:v", codec, "-quality", "82", "-loop", "0", "-frames:v", frameCap(animated), out)...)
	return err
}

func frameCap(animated bool) string {
	if animated {
		return "1000"
	}
	return "1"
}

// streamable reports whether a video already is what ToMP4 makes, which our own clients see to before uploading.
func streamable(ctx context.Context, path string) bool {
	out, err := run(ctx, "ffprobe", append([]string{"-v", "error", "-show_entries",
		"stream=codec_type,codec_name,pix_fmt,width,height,avg_frame_rate:format=bit_rate", "-of", "json"}, safe(videoFormats, path)...)...)
	var f struct {
		Streams []struct {
			Type   string `json:"codec_type"`
			Codec  string `json:"codec_name"`
			PixFmt string `json:"pix_fmt"`
			Rate   string `json:"avg_frame_rate"`
			Width  int    `json:"width"`
			Height int    `json:"height"`
		} `json:"streams"`
		Format struct {
			BitRate string `json:"bit_rate"`
		} `json:"format"`
	}
	if err != nil || json.Unmarshal([]byte(out), &f) != nil {
		return false
	}
	// Unknown (0) means transcode.
	if bits, _ := strconv.Atoi(f.Format.BitRate); bits <= 0 || bits > 5_000_000 {
		return false
	}
	video := false
	for _, s := range f.Streams {
		switch s.Type {
		case "video":
			var num, den int // 61 below, since phones' 60 fps is often a little more
			fmt.Sscanf(s.Rate, "%d/%d", &num, &den)
			// yuvj420p is the same with full-range colours: what browsers and many phones make.
			if s.Codec != "h264" || (s.PixFmt != "yuv420p" && s.PixFmt != "yuvj420p") || max(s.Width, s.Height) > 1280 || num <= 0 || num > 61*den {
				return false
			}
			video = true
		case "audio":
			if s.Codec != "aac" {
				return false
			}
		}
	}
	return video
}

// ToMP4 makes H.264/AAC with the long side at most 1280px, ready for streaming.
// A video that already is only gets repackaged, which costs almost no CPU.
func (Transcoder) ToMP4(ctx context.Context, in, out string) error {
	if streamable(ctx, in) {
		_, err := run(ctx, "ffmpeg", append(append([]string{"-v", "error", "-y"}, safe(videoFormats, in)...),
			"-map", "0:v:0", "-map", "0:a:0?", "-c", "copy", "-movflags", "+faststart", "-map_metadata", "-1", "-map_chapters", "-1", out)...)
		if err == nil {
			return nil
		}
		slog.Warn("video repackaging failed, transcoding", "err", err)
	}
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
