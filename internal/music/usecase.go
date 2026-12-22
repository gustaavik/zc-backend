package music

import (
	"context"
	"strings"
	"sync"
	"time"

	"zencial/internal/core"
)

type Service struct {
	Catalog Catalog

	mu    sync.Mutex
	cache map[string]cached
}

type cached struct {
	url string
	at  time.Time
}

// previewTTL stays under Deezer's 15-minute preview URL lifetime.
const previewTTL = 10 * time.Minute

func (s *Service) Search(ctx context.Context, q string) ([]core.Track, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return []core.Track{}, nil
	}
	if len(q) > 100 {
		return nil, core.Invalid("query_too_long")
	}
	return s.Catalog.Search(ctx, q)
}

// Preview caches preview URLs, as every play of a post's song asks for one.
// shortcut: in-process cache, grows with distinct tracks played; fine at one replica and this scale.
func (s *Service) Preview(ctx context.Context, id string) (string, error) {
	s.mu.Lock()
	c, ok := s.cache[id]
	s.mu.Unlock()
	if ok && time.Since(c.at) < previewTTL {
		return c.url, nil
	}
	u, err := s.Catalog.Preview(ctx, id)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	if s.cache == nil || len(s.cache) > 10000 {
		s.cache = map[string]cached{}
	}
	s.cache[id] = cached{u, time.Now()}
	s.mu.Unlock()
	return u, nil
}
