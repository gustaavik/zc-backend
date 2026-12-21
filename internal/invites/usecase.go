package invites

import (
	"context"
	"crypto/rand"
	"strings"
	"time"
	"unicode/utf8"

	"zencial/internal/core"
)

type Service struct{ Repo Repository }

// alphabet leaves out look-alikes (0/O, 1/I/L) so codes survive being read aloud.
const alphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"

func newCode() string {
	b := make([]byte, 8)
	rand.Read(b)
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}

// Normalize turns what a user typed or a link carried ("k7pm-3qxd ") into the stored form.
func Normalize(code string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' {
			return r - 'a' + 'A'
		}
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return -1
	}, code)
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

func (s *Service) List(ctx context.Context, admin string) ([]Invite, error) {
	if err := s.admin(ctx, admin); err != nil {
		return nil, err
	}
	return s.Repo.List(ctx)
}

// Create makes an invite for maxUses signups; days 0 means it never expires.
func (s *Service) Create(ctx context.Context, admin, note string, maxUses, days int) (Invite, error) {
	if err := s.admin(ctx, admin); err != nil {
		return Invite{}, err
	}
	note = strings.TrimSpace(note)
	if maxUses < 1 || maxUses > 1000 || days < 0 || days > 365 || utf8.RuneCountInString(note) > 200 {
		return Invite{}, core.Invalid("invite_settings")
	}
	in := Invite{Code: newCode(), Note: note, MaxUses: maxUses}
	if days > 0 {
		t := time.Now().AddDate(0, 0, days)
		in.ExpiresAt = &t
	}
	return s.Repo.Create(ctx, admin, in)
}

func (s *Service) Revoke(ctx context.Context, admin, id string) error {
	if err := s.admin(ctx, admin); err != nil {
		return err
	}
	return s.Repo.Revoke(ctx, id)
}
