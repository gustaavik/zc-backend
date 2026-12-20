package events

import (
	"context"
	"strings"

	"zencial/internal/core"
)

type Service struct{ Repo Repository }

func (s *Service) List(ctx context.Context, viewer string, q ListQuery) ([]Event, error) {
	return s.Repo.List(ctx, viewer, q)
}

func (s *Service) Get(ctx context.Context, viewer, id string) (Event, error) {
	return s.Repo.Get(ctx, viewer, id)
}

// Create needs an active membership for community events.
func (s *Service) Create(ctx context.Context, host string, f Fields) (Event, error) {
	if f.Title == nil || strings.TrimSpace(*f.Title) == "" || f.StartsAt == nil {
		return Event{}, core.Invalid("event_invalid")
	}
	title := strings.TrimSpace(*f.Title)
	f.Title = &title
	if f.CommunityID != nil {
		ok, err := s.Repo.IsMember(ctx, host, *f.CommunityID)
		if err != nil {
			return Event{}, err
		}
		if !ok {
			return Event{}, core.ErrNotFound
		}
	}
	id, err := s.Repo.Create(ctx, host, f)
	if err != nil {
		return Event{}, err
	}
	return s.Repo.Get(ctx, host, id)
}

// Update is for the host only. The event's community can't change.
func (s *Service) Update(ctx context.Context, user, id string, f Fields) (Event, error) {
	host, err := s.Repo.HostID(ctx, id)
	if err != nil {
		return Event{}, err
	}
	if host != user {
		return Event{}, core.ErrForbidden
	}
	if err := s.Repo.Update(ctx, id, user, f); err != nil {
		return Event{}, err
	}
	return s.Repo.Get(ctx, user, id)
}

// Delete is for the host and admins.
func (s *Service) Delete(ctx context.Context, user, id string) error {
	host, err := s.Repo.HostID(ctx, id)
	if err != nil {
		return err
	}
	if host != user {
		admin, err := s.Repo.IsAdmin(ctx, user)
		if err != nil {
			return err
		}
		if !admin {
			return core.ErrForbidden
		}
	}
	return s.Repo.Delete(ctx, id)
}

func (s *Service) RSVP(ctx context.Context, user, id, status string) (Event, error) {
	if status != "going" && status != "interested" {
		return Event{}, core.Invalid("invalid")
	}
	if _, err := s.Repo.Get(ctx, user, id); err != nil {
		return Event{}, err
	}
	if err := s.Repo.SetRSVP(ctx, id, user, status); err != nil {
		return Event{}, err
	}
	return s.Repo.Get(ctx, user, id)
}

func (s *Service) Unrsvp(ctx context.Context, user, id string) (Event, error) {
	if err := s.Repo.ClearRSVP(ctx, id, user); err != nil {
		return Event{}, err
	}
	return s.Repo.Get(ctx, user, id)
}

func (s *Service) Attendees(ctx context.Context, viewer, id string) ([]Attendee, error) {
	return s.Repo.Attendees(ctx, viewer, id)
}
