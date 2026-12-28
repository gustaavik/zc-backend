package gdpr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"time"

	"zencial/internal/core"
	"zencial/internal/media"
)

type Service struct {
	Repo    Repository
	Blobs   media.Blobs
	Billing Billing // nil when memberships are off
	Mail    Mailer  // nil sends nothing
	BaseURL string
	Contact string // where to ask for deletion right away
	// Disconnect ends the user's live connections; nil does nothing.
	Disconnect func(userID string)
}

var extOf = map[string]string{"image/webp": ".webp", "video/mp4": ".mp4"}

// Export writes the user's data and uploads to a. It is best effort: by the time a part
// fails the download has started, and a mostly complete archive beats a broken one.
func (s *Service) Export(ctx context.Context, user string, a Archive) {
	for _, name := range s.Repo.Documents() {
		b, err := s.Repo.Document(ctx, name, user)
		if err != nil {
			slog.Error("export query", "file", name, "err", err)
			continue
		}
		a.Add(name, bytes.NewReader(b), true)
	}
	files, err := s.Repo.Media(ctx, user)
	if err != nil {
		slog.Error("export media list", "err", err)
		return
	}
	for _, f := range files {
		obj, err := s.Blobs.Get(ctx, f.Key, "")
		if err != nil {
			continue
		}
		a.Add(path.Join("media", f.ID+extOf[f.Mime]), obj.Body, false)
		obj.Body.Close()
	}
}

// Erase starts the deletion once the user has typed their handle: the account is hidden and logged out now, and
// deleted after Grace unless they log in again. Open orders must finish first.
func (s *Service) Erase(ctx context.Context, user, confirmHandle string) error {
	a, err := s.confirmed(ctx, user, confirmHandle)
	if err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx) // finish even if they close the page
	// Payments first. If this fails, the user can simply try again.
	if s.Billing != nil {
		if err := s.Billing.Close(ctx, user); err != nil {
			return err
		}
	}
	if err := s.Repo.RequestDeletion(ctx, user); err != nil {
		return err
	}
	if s.Disconnect != nil {
		s.Disconnect(user)
	}
	if s.Mail != nil {
		go func() {
			subject, body := s.goodbye(a.Locale, time.Now().Add(Grace))
			if err := s.Mail.Send(a.Email, subject, body); err != nil {
				slog.Error("deletion email failed", "user", user, "err", err)
			}
		}()
	}
	return nil
}

// confirmed returns the account if its handle was typed correctly and nothing stops its deletion.
func (s *Service) confirmed(ctx context.Context, user, handle string) (Account, error) {
	a, err := s.Repo.Account(ctx, user)
	if err != nil {
		return a, err
	}
	if a.Handle != handle {
		return a, core.Invalid("confirm_mismatch")
	}
	if a.OpenOrders {
		return a, core.Conflict("orders_open")
	}
	return a, nil
}

func (s *Service) goodbye(locale string, day time.Time) (subject, body string) {
	if locale == "en" {
		return "Zencial: your account will be deleted", fmt.Sprintf(
			"Your Zencial account is now hidden from others, and you are logged out everywhere. We delete it and its data on %s.\n\n"+
				"Changed your mind, or wasn't this you? Log in at %s before then and your account is back.\n\n"+
				"Want it deleted right away? Write to %s from this email address.\n",
			day.Format("2 January 2006"), s.BaseURL, s.Contact)
	}
	return "Zencial: din konto bliver slettet", fmt.Sprintf(
		"Din Zencial-konto er nu skjult for andre, og du er logget ud alle steder. Vi sletter den og dens data den %s.\n\n"+
			"Har du fortrudt, eller var det ikke dig? Log ind på %s inden da, så er din konto tilbage.\n\n"+
			"Vil du have den slettet med det samme? Skriv til %s fra denne e-mailadresse.\n",
		day.Format("02.01.2006"), s.BaseURL, s.Contact)
}

func (s *Service) admin(ctx context.Context, user string) error {
	ok, err := s.Repo.IsAdmin(ctx, user)
	if err == nil && !ok {
		return core.ErrForbidden
	}
	return err
}

// Waiting lists the accounts that will be deleted, for admins.
func (s *Service) Waiting(ctx context.Context, admin string) ([]Waiting, error) {
	if err := s.admin(ctx, admin); err != nil {
		return nil, err
	}
	return s.Repo.Waiting(ctx)
}

// EraseNow deletes a waiting account without the rest of the wait, for someone who wrote to ask for it.
func (s *Service) EraseNow(ctx context.Context, admin, user, confirmHandle string) error {
	if err := s.admin(ctx, admin); err != nil {
		return err
	}
	a, err := s.confirmed(ctx, user, confirmHandle)
	if err != nil {
		return err
	}
	if !a.Waiting { // they logged in again
		return core.ErrNotFound
	}
	keys, err := s.Repo.BlobKeys(ctx, user)
	if err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx) // finish even if the admin closes the page
	// Files first, so a finished erasure means they are gone. If this fails, the admin can simply try again.
	if err := s.Blobs.Delete(ctx, keys...); err != nil {
		return err
	}
	// Owned communities go too; their members lose them, which the owner accepted by deleting.
	if err := s.Repo.DeleteUser(ctx, user); err != nil {
		return err
	}
	slog.Info("account deleted on request", "user", user, "admin", admin)
	return nil
}

// RunPurge deletes the accounts whose wait is over, hourly.
func (s *Service) RunPurge(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		n, err := s.Repo.Purge(ctx, time.Now().Add(-Grace))
		if err != nil && !errors.Is(err, context.Canceled) {
			slog.Error("account purge failed", "err", err) // tried again next round
		} else if n > 0 {
			slog.Info("accounts deleted", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
