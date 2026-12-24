package events

import (
	"context"
	"strings"

	"zencial/internal/core"
)

type Service struct {
	Repo   Repository
	Notify core.Notifier
}

const maxInvites = 50

func validVisibility(v *string) bool { return v == nil || *v == "public" || *v == "invite_only" }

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
	if !validVisibility(f.Visibility) {
		return Event{}, core.Invalid("event_visibility_invalid")
	}
	if f.EndsAt != nil && f.EndsAt.Before(*f.StartsAt) {
		return Event{}, core.Invalid("event_end_before_start")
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
	if err := s.mustHost(ctx, user, id); err != nil {
		return Event{}, err
	}
	if !validVisibility(f.Visibility) {
		return Event{}, core.Invalid("event_visibility_invalid")
	}
	// Only checkable when both come in (the edit form sends both); otherwise the table's check still holds.
	if f.EndsAt != nil && f.StartsAt != nil && f.EndsAt.Before(*f.StartsAt) {
		return Event{}, core.Invalid("event_end_before_start")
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

// mustHost returns ErrForbidden unless user hosts event id.
func (s *Service) mustHost(ctx context.Context, user, id string) error {
	host, err := s.Repo.HostID(ctx, id)
	if err != nil {
		return err
	}
	if host != user {
		return core.ErrForbidden
	}
	return nil
}

// mustInvite returns ErrForbidden unless user may invite to event id.
func (s *Service) mustInvite(ctx context.Context, user, id string) error {
	e, err := s.Repo.Get(ctx, user, id)
	if err == nil && !e.CanInvite {
		err = core.ErrForbidden
	}
	return err
}

// Invite reaches the community's members for a community event, else the user's friends, so invitees
// can always open the event. Each new invitee is notified.
func (s *Service) Invite(ctx context.Context, user, id string, users []string) ([]core.UserRef, error) {
	if len(users) == 0 || len(users) > maxInvites {
		return nil, core.Invalid("invite_count")
	}
	if err := s.mustInvite(ctx, user, id); err != nil {
		return nil, err
	}
	added, err := s.Repo.Invite(ctx, id, user, users)
	if err != nil {
		return nil, err
	}
	for _, u := range added {
		s.Notify.Notify(ctx, u, user, "event_invite", "event", id)
	}
	return s.Repo.Invites(ctx, user, id)
}

// Uninvite is for the host only: it also takes away the user's RSVP.
func (s *Service) Uninvite(ctx context.Context, host, id, user string) error {
	if err := s.mustHost(ctx, host, id); err != nil {
		return err
	}
	if user == host {
		return core.Invalid("invalid")
	}
	return s.Repo.Uninvite(ctx, id, user)
}

// Invites lists who is invited: everyone for the host, for others only those they invited themselves.
func (s *Service) Invites(ctx context.Context, user, id string) ([]core.UserRef, error) {
	if err := s.mustInvite(ctx, user, id); err != nil {
		return nil, err
	}
	return s.Repo.Invites(ctx, user, id)
}
