package gdpr

import (
	"bytes"
	"context"
	"log/slog"
	"path"

	"zencial/internal/core"
	"zencial/internal/media"
)

type Service struct {
	Repo    Repository
	Blobs   media.Blobs
	Billing Billing // nil when memberships are off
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

// Erase deletes the account once the user has typed their handle. Open orders must finish first.
func (s *Service) Erase(ctx context.Context, user, confirmHandle string) error {
	handle, open, err := s.Repo.Account(ctx, user)
	if err != nil {
		return err
	}
	if handle != confirmHandle {
		return core.Invalid("confirm_mismatch")
	}
	if open {
		return core.Conflict("orders_open")
	}
	keys, err := s.Repo.BlobKeys(ctx, user)
	if err != nil {
		return err
	}
	// Payments and files first: once the rows are gone nothing knows about them. If this fails, the user can simply try again.
	ctx = context.WithoutCancel(ctx) // finish even if they close the page
	if s.Billing != nil {
		if err := s.Billing.Close(ctx, user); err != nil {
			return err
		}
	}
	if err := s.Blobs.Delete(ctx, keys...); err != nil {
		return err
	}
	// Owned communities go too; their members lose them, which the owner accepted by deleting.
	return s.Repo.DeleteUser(ctx, user)
}
