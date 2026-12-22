package analytics

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"zencial/internal/core"
)

type Service struct {
	Repo   Repository
	Online func() []string // users with a live connection open
}

func (s *Service) Stats(ctx context.Context, admin string) (Stats, error) {
	ok, err := s.Repo.IsAdmin(ctx, admin)
	if err != nil {
		return Stats{}, err
	}
	if !ok {
		return Stats{}, core.ErrForbidden
	}
	st, err := s.Repo.Stats(ctx)
	if err != nil {
		return Stats{}, err
	}
	st.OnlineNow = len(s.Online())
	return st, nil
}

// Tracker counts a user online for a minute when they made a request or had a live connection open in it.
// shortcut: in-process set, so the API must stay at one replica (like the realtime hub); a crash loses at most a minute.
type Tracker struct {
	Repo   Repository
	Online func() []string

	mu   sync.Mutex
	seen map[string]struct{}
}

func (t *Tracker) Seen(user string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.seen == nil {
		t.seen = map[string]struct{}{}
	}
	t.seen[user] = struct{}{}
}

// take returns this minute's users, each once, and starts the next minute.
func (t *Tracker) take() []string {
	online := t.Online()
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, u := range online {
		if t.seen == nil {
			t.seen = map[string]struct{}{}
		}
		t.seen[u] = struct{}{}
	}
	out := make([]string, 0, len(t.seen))
	for u := range t.seen {
		out = append(out, u)
	}
	t.seen = nil
	return out
}

// Run flushes once a minute, and prunes old activity once a day, until ctx ends.
func (t *Tracker) Run(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	pruned := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if today := time.Now().Format(time.DateOnly); today != pruned {
				if err := t.Repo.Prune(ctx); err != nil {
					slog.Warn("activity prune failed", "err", err)
				} else {
					pruned = today
				}
			}
			if users := t.take(); len(users) > 0 {
				if err := t.Repo.Record(ctx, users); err != nil {
					slog.Warn("activity flush failed", "err", err)
				}
			}
		}
	}
}
