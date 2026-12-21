package users

import (
	"context"
	"strings"
	"unicode/utf8"

	"zencial/internal/core"
)

type Service struct{ Repo Repository }

func (s *Service) Account(ctx context.Context, id string) (Account, error) {
	return s.Repo.Account(ctx, id)
}

func (s *Service) Profile(ctx context.Context, viewer, handle string) (Profile, error) {
	return s.Repo.Profile(ctx, viewer, handle)
}

func (s *Service) Update(ctx context.Context, id string, c Changes) (Account, error) {
	if c.DisplayName != nil {
		*c.DisplayName = strings.TrimSpace(*c.DisplayName)
	}
	if c.Locale != nil && *c.Locale != "da" && *c.Locale != "en" {
		return Account{}, core.Invalid("locale_invalid")
	}
	for _, v := range []*string{c.PostsVisibility, c.FriendsVisibility, c.LocationVisibility} {
		if v != nil && *v != "everyone" && *v != "friends" && *v != "only_me" {
			return Account{}, core.Invalid("privacy_invalid")
		}
	}
	if c.RequestsFrom != nil && *c.RequestsFrom != "everyone" && *c.RequestsFrom != "friends_of_friends" && *c.RequestsFrom != "nobody" {
		return Account{}, core.Invalid("privacy_invalid")
	}
	if err := s.Repo.Update(ctx, id, c); err != nil {
		return Account{}, err
	}
	return s.Repo.Account(ctx, id)
}

// Search finds people by handle or name; under two characters finds nobody.
func (s *Service) Search(ctx context.Context, viewer, q string, limit int) ([]Match, error) {
	q = strings.TrimSpace(q)
	if utf8.RuneCountInString(q) < 2 {
		return []Match{}, nil
	}
	return s.Repo.Search(ctx, viewer, q, limit)
}
