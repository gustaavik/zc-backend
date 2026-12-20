package moderation

import (
	"context"
	"strings"

	"zencial/internal/core"
)

type Service struct{ Repo Repository }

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
	status := "dismissed"
	if action == "remove" {
		if err := s.Repo.Remove(ctx, stype, sid); err != nil {
			return err
		}
		status = "resolved"
	}
	return s.Repo.Close(ctx, stype, sid, admin, status)
}
