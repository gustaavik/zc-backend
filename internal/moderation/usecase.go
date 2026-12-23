package moderation

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"zencial/internal/core"
	"zencial/internal/media"
)

type Service struct {
	Repo    Repository
	Blobs   media.Blobs
	Mail    Mailer // nil sends nothing
	BaseURL string
	Contact string // where users contest a decision (DSA art. 12)
	// Disconnect ends the user's live connections when their access is revoked; nil does nothing.
	Disconnect func(userID string)
}

func (s *Service) Report(ctx context.Context, reporter, subjectType, subjectID, reason string) error {
	return s.Repo.Create(ctx, reporter, subjectType, subjectID, strings.TrimSpace(reason))
}

func (s *Service) admin(ctx context.Context, user string) error {
	ok, err := s.Repo.IsAdmin(ctx, user)
	if err != nil {
		return err
	}
	if !ok {
		return core.ErrForbidden
	}
	return nil
}

func (s *Service) Queue(ctx context.Context, admin string) ([]Report, error) {
	if err := s.admin(ctx, admin); err != nil {
		return nil, err
	}
	return s.Repo.Open(ctx)
}

// Resolve removes the content ("remove") or dismisses the report (anything else).
func (s *Service) Resolve(ctx context.Context, admin, reportID, action string) error {
	if err := s.admin(ctx, admin); err != nil {
		return err
	}
	stype, sid, err := s.Repo.Subject(ctx, reportID)
	if err != nil {
		return err
	}
	author, notices, err := s.Repo.Parties(ctx, stype, sid) // before Remove: afterwards the author is gone
	if err != nil {
		return err
	}
	status := "dismissed"
	if action == "remove" {
		keys, err := s.Repo.Remove(ctx, stype, sid)
		if err != nil {
			return err
		}
		// Removed means gone: the files go too, not only the post that showed them.
		if len(keys) > 0 {
			go func() {
				if err := s.Blobs.Delete(context.WithoutCancel(ctx), keys...); err != nil {
					slog.Error("removed content: blob delete failed", "err", err)
				}
			}()
		}
		status = "resolved"
	}
	if err := s.Repo.Close(ctx, stype, sid, admin, status); err != nil {
		return err
	}
	if s.Mail != nil {
		go s.inform(stype, status == "resolved", author, notices)
	}
	return nil
}

// SetAccess closes a user's account to them because of their name, telling them why, or opens it again.
func (s *Service) SetAccess(ctx context.Context, admin, user string, revoked bool) error {
	if err := s.admin(ctx, admin); err != nil {
		return err
	}
	if target, err := s.Repo.IsAdmin(ctx, user); err != nil {
		return err
	} else if target {
		return core.Invalid("revoke_admin")
	}
	c, err := s.Repo.SetAccess(ctx, user, revoked)
	if errors.Is(err, core.ErrNotFound) {
		return nil // already so: don't mail twice
	}
	if err != nil || !revoked {
		return err
	}
	if s.Disconnect != nil {
		s.Disconnect(user)
	}
	if s.Mail != nil {
		go func() {
			subject, body := s.closed(c.Locale)
			if err := s.Mail.Send(c.Email, subject, body); err != nil {
				slog.Error("moderation email failed", "err", err)
			}
		}()
	}
	return nil
}
