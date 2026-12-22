// Package music lets posts carry a song: catalogue search and short previews.
package music

import (
	"context"

	"zencial/internal/core"
)

// Catalog is a music service. Track and Preview give core.ErrNotFound for unknown ids.
type Catalog interface {
	Search(ctx context.Context, q string) ([]core.Track, error)
	Track(ctx context.Context, id string) (core.Track, error)
	// Preview is a short, time-limited URL of an audio clip of the track.
	Preview(ctx context.Context, id string) (string, error)
}
