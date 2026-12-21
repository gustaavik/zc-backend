package friends

import (
	"context"

	"zencial/internal/core"
)

type Service struct {
	Repo   Repository
	Notify core.Notifier
}

func (s *Service) Friends(ctx context.Context, viewer, userID string) ([]core.UserRef, error) {
	return s.Repo.Friends(ctx, viewer, userID)
}

func (s *Service) Requests(ctx context.Context, userID string) (Requests, error) {
	return s.Repo.Requests(ctx, userID)
}

// Add sends a request, or accepts one if the other user already asked. It returns the new relation.
func (s *Service) Add(ctx context.Context, me, them string) (string, error) {
	if me == them {
		return "", core.Invalid("self_friend")
	}
	accepted, err := s.Repo.Accept(ctx, me, them)
	if err != nil {
		return "", err
	}
	if accepted {
		s.Notify.Notify(ctx, them, me, "friend_accept", "user", me)
		return "friends", nil
	}
	if ok, err := s.Repo.TakesRequests(ctx, me, them); err != nil {
		return "", err
	} else if !ok {
		return "", core.Invalid("friend_requests_closed")
	}
	asked, err := s.Repo.Request(ctx, me, them)
	if err != nil {
		return "", err
	}
	if asked {
		s.Notify.Notify(ctx, them, me, "friend_request", "user", me)
	}
	return "outgoing", nil
}

func (s *Service) Remove(ctx context.Context, me, them string) error {
	return s.Repo.Remove(ctx, me, them)
}
