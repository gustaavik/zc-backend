// Package media takes uploads, normalises them and serves them back.
package media

import (
	"context"
	"errors"
	"io"
	"time"
)

const (
	MaxImageBytes = 20 << 20
	MaxVideoBytes = 500 << 20
	// MaxBlobBytes caps encrypted attachments, which the browser decrypts in memory.
	MaxBlobBytes = 100 << 20
	maxVideoSecs = 600
	// maxPixels caps one frame (50 MP). Decoding needs ~4 bytes a pixel, whatever the file size: a 2 MB
	// plain PNG of 40000×40000 would need 6 GB and get the API's pod killed.
	maxPixels = 50_000_000
)

type Media struct {
	ID, OwnerID, Kind, Status, Mime, Key, OutKey, PosterKey string
	Width, Height                                           int
	Size                                                    int64
}

// Object is a (possibly ranged) read of a stored blob.
type Object struct {
	Body         io.ReadCloser
	ContentType  string
	Length       int64
	ContentRange string // set for ranged reads
}

// ErrBadRange is a byte range outside the blob.
var ErrBadRange = errors.New("range not satisfiable")

type Repository interface {
	Create(ctx context.Context, m Media) (string, error)
	Get(ctx context.Context, id string) (Media, error)
	// ClaimVideo takes one queued video; core.ErrNotFound when the queue is empty.
	ClaimVideo(ctx context.Context) (Media, error)
	// MarkReady also trashes the original, or the new files when the media was deleted meanwhile.
	MarkReady(ctx context.Context, id, outKey, posterKey string, w, h int) error
	// MarkFailed gives up after the third attempt; earlier failures are retried.
	MarkFailed(ctx context.Context, id string) error
	// DeleteOrphans removes media older than age that nothing uses.
	DeleteOrphans(ctx context.Context, age time.Duration) error
	// Trash lists some storage keys of deleted media; EmptyTrash forgets them once the files are gone.
	Trash(ctx context.Context) ([]string, error)
	EmptyTrash(ctx context.Context, keys []string) error
}

// Blobs is object storage.
type Blobs interface {
	Put(ctx context.Context, key, contentType string, body io.ReadSeeker, size int64) error
	Get(ctx context.Context, key, rng string) (*Object, error)
	Delete(ctx context.Context, keys ...string) error
}

type Probe struct {
	Width, Height int
	Duration      float64
}

// Edit turns a picture clockwise by quarter turns and then cuts out a part, given as fractions of the turned picture.
// Clients do this themselves when they can. They can't for a GIF, which would stop moving, or in browsers that don't let
// a page read its own canvas, such as LibreWolf and Tor.
type Edit struct {
	Turns               int
	X, Y, Width, Height float64
}

// Valid also refuses NaN, which fails every comparison.
func (e Edit) Valid() bool {
	const slack = 1e-6 // rounding in the browser
	return e.Turns >= 0 && e.Turns <= 3 && e.X >= 0 && e.Y >= 0 && e.Width > 0 && e.Height > 0 &&
		e.X+e.Width <= 1+slack && e.Y+e.Height <= 1+slack
}

// size is what the edit leaves of a w×h picture; nil leaves all of it.
func (e *Edit) size(w, h int) (int, int) {
	if e == nil {
		return w, h
	}
	if e.Turns%2 == 1 {
		w, h = h, w
	}
	return max(1, int(float64(w)*e.Width+0.5)), max(1, int(float64(h)*e.Height+0.5))
}

// Transcoder inspects and converts files on local disk.
type Transcoder interface {
	// Probe fails for anything it can't read as video (images count as one frame), which is the real type check.
	Probe(ctx context.Context, path string) (Probe, error)
	// ToWebP makes the edit, if there is one, resizes to at most 2048px and strips all metadata (EXIF GPS etc.).
	ToWebP(ctx context.Context, in, out string, animated bool, edit *Edit) error
	ToMP4(ctx context.Context, in, out string) error
	Poster(ctx context.Context, in, out string) error
}
