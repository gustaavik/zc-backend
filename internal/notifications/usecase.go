package notifications

import (
	"context"
	"errors"
	"log/slog"

	"zencial/internal/core"
)

type Service struct {
	Repo Repository
	Live Live
	Push Pusher // may be nil
}

var _ core.Notifier = (*Service)(nil)

// Notify never fails the caller: a lost notification beats a failed comment.
func (s *Service) Notify(ctx context.Context, userID, actorID, kind, subjectType, subjectID string) {
	actorName, url, err := s.Repo.Insert(ctx, userID, actorID, kind, subjectType, subjectID)
	if errors.Is(err, core.ErrNotFound) {
		return
	}
	if err != nil {
		slog.Warn("notify failed", "err", err)
		return
	}
	s.Live.Notification(userID, kind)
	if s.Push != nil {
		switch subjectType {
		case "post":
			url = "/p/" + subjectID
		case "order":
			url = "/marketplace/orders/" + subjectID
		case "event":
			url = "/events/" + subjectID
		}
		go s.Push.Push(context.WithoutCancel(ctx), userID, kind, actorName, url)
	}
}

func (s *Service) List(ctx context.Context, userID string, p core.Page) ([]Notification, error) {
	return s.Repo.List(ctx, userID, p)
}

func (s *Service) MarkAllRead(ctx context.Context, userID string) error {
	return s.Repo.MarkAllRead(ctx, userID)
}
