package moderation

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"zencial/internal/auth"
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
		s.deleteFiles(ctx, keys)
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

// deleteFiles makes removed mean gone right away: the files go too, not only the post that showed them.
// The media cleanup tries again hourly, so a failure here only delays it.
func (s *Service) deleteFiles(ctx context.Context, keys []string) {
	if len(keys) == 0 {
		return
	}
	go func() {
		if err := s.Blobs.Delete(context.WithoutCancel(ctx), keys...); err != nil {
			slog.Error("removed content: blob delete failed", "err", err)
		}
	}()
}

// target is admin, plus that user is someone who can be moderated: admins can't lock each other out.
func (s *Service) target(ctx context.Context, admin, user string) error {
	if err := s.admin(ctx, admin); err != nil {
		return err
	}
	ok, err := s.Repo.IsAdmin(ctx, user)
	if err == nil && ok {
		return core.Invalid("revoke_admin")
	}
	return err
}

func sanction(kind, reason, note string) (Sanction, error) {
	x := Sanction{Kind: kind, Reason: reason, Note: strings.TrimSpace(note)}
	if _, ok := reasons[reason]; !ok || utf8.RuneCountInString(x.Note) > 1000 {
		return x, core.Invalid("invalid")
	}
	if reason == "other" && x.Note == "" {
		return x, core.Invalid("sanction_note")
	}
	return x, nil
}

// Suspend closes a user's account to them for days, 0 being until an admin lifts it, and tells them why.
func (s *Service) Suspend(ctx context.Context, admin, user, reason, note string, days int) error {
	if err := s.target(ctx, admin, user); err != nil {
		return err
	}
	x, err := sanction("suspension", reason, note)
	if err != nil {
		return err
	}
	if days < 0 || days > 365 {
		return core.Invalid("invalid")
	}
	if days > 0 && reason != "name" { // a bad name doesn't get better with time
		t := time.Now().AddDate(0, 0, days)
		x.Until = &t
	}
	c, err := s.Repo.Suspend(ctx, admin, user, x)
	if errors.Is(err, core.ErrNotFound) {
		return nil // already suspended: don't mail twice
	}
	if err != nil {
		return err
	}
	if s.Disconnect != nil {
		s.Disconnect(user)
	}
	return s.tell(ctx, admin, user, c, x)
}

func (s *Service) Warn(ctx context.Context, admin, user, reason, note string) error {
	if err := s.target(ctx, admin, user); err != nil {
		return err
	}
	x, err := sanction("warning", reason, note)
	if err != nil {
		return err
	}
	c, err := s.Repo.Warn(ctx, admin, user, x)
	if err != nil {
		return err
	}
	return s.tell(ctx, admin, user, c, x)
}

// Rename changes a user's username and display name, and tells them why.
func (s *Service) Rename(ctx context.Context, admin, user, handle, name, reason, note string) error {
	if err := s.target(ctx, admin, user); err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	if err := auth.ValidName(handle, name); err != nil {
		return err
	}
	x, err := sanction("renamed", reason, note)
	if err != nil {
		return err
	}
	x.NewName = fmt.Sprintf("%s (@%s)", name, handle)
	c, err := s.Repo.Rename(ctx, admin, user, handle, name, x)
	if errors.Is(err, core.ErrNotFound) {
		return nil // nothing changed: don't mail
	}
	if err != nil {
		return err
	}
	return s.tell(ctx, admin, user, c, x)
}

// tell mails the user about a sanction, and settles open reports about their profile, which it answers.
func (s *Service) tell(ctx context.Context, admin, user string, c Contact, x Sanction) error {
	if s.Mail != nil {
		go func() {
			subject, body := s.sanctioned(c.Locale, x)
			s.send(c, subject, body)
		}()
	}
	_, notices, err := s.Repo.Parties(ctx, "user", user)
	if err != nil || len(notices) == 0 {
		return err
	}
	if err := s.Repo.Close(ctx, "user", user, admin, "resolved"); err != nil {
		return err
	}
	if s.Mail != nil {
		go s.inform("user", true, nil, notices)
	}
	return nil
}

func (s *Service) Restore(ctx context.Context, admin, user string) error {
	if err := s.admin(ctx, admin); err != nil {
		return err
	}
	err := s.Repo.Restore(ctx, admin, user)
	if errors.Is(err, core.ErrNotFound) {
		return nil // already so
	}
	return err
}

// RemoveAll deletes what the user has shared, for spammers. Their communities, which others use, and messages stay.
func (s *Service) RemoveAll(ctx context.Context, admin, user string) error {
	if err := s.target(ctx, admin, user); err != nil {
		return err
	}
	keys, c, notices, err := s.Repo.RemoveAll(ctx, admin, user)
	if err != nil {
		return err
	}
	s.deleteFiles(ctx, keys)
	if s.Mail != nil {
		go func() {
			subject, body := s.sanctioned(c.Locale, Sanction{Kind: "content_removed"})
			s.send(c, subject, body)
			for stype, ns := range notices {
				s.inform(stype, true, nil, ns)
			}
		}()
	}
	return nil
}

func (s *Service) History(ctx context.Context, admin, user string) (History, error) {
	if err := s.admin(ctx, admin); err != nil {
		return History{}, err
	}
	return s.Repo.History(ctx, user)
}

func (s *Service) Suspended(ctx context.Context, admin string) ([]Suspended, error) {
	if err := s.admin(ctx, admin); err != nil {
		return nil, err
	}
	return s.Repo.Suspended(ctx)
}
