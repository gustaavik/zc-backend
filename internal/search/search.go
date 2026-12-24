// Package search runs one query across people, posts, communities, events and listings.
// Each feature's repository does its own searching; this use case only fans out and caps.
package search

import (
	"context"
	"strings"
	"unicode/utf8"

	"zencial/internal/communities"
	"zencial/internal/events"
	"zencial/internal/marketplace"
	"zencial/internal/posts"
	"zencial/internal/users"
)

type People interface {
	Search(ctx context.Context, viewer, q string, limit int) ([]users.Match, error)
}
type Posts interface {
	Search(ctx context.Context, viewer, q string, limit int) ([]posts.Post, error)
}
type Communities interface {
	Search(ctx context.Context, viewer, q string, limit int) ([]communities.Community, error)
}
type Events interface {
	Search(ctx context.Context, viewer, q string, limit int) ([]events.Event, error)
}
type Listings interface {
	Search(ctx context.Context, viewer, q string, limit int) ([]marketplace.Listing, error)
}

type Results struct {
	People      []users.Match
	Posts       []posts.Post
	Communities []communities.Community
	Events      []events.Event
	Listings    []marketplace.Listing
}

type Service struct {
	People      People
	Posts       Posts
	Communities Communities
	Events      Events
	Listings    Listings
}

// Search returns up to 5 of each kind, or 30 of one kind when only is set
// (people, posts, communities, events or listings).
func (s *Service) Search(ctx context.Context, viewer, q, only string) (Results, error) {
	var res Results
	q = strings.TrimSpace(q)
	if utf8.RuneCountInString(q) < 2 || len(q) > 200 {
		return res, nil
	}
	limit := 5
	if only != "" {
		limit = 30
	}
	want := func(kind string) bool { return only == "" || only == kind }
	var err error
	if want("people") {
		if res.People, err = s.People.Search(ctx, viewer, q, limit); err != nil {
			return res, err
		}
	}
	if want("posts") {
		if res.Posts, err = s.Posts.Search(ctx, viewer, q, limit); err != nil {
			return res, err
		}
	}
	if want("communities") {
		if res.Communities, err = s.Communities.Search(ctx, viewer, q, limit); err != nil {
			return res, err
		}
	}
	if want("events") {
		if res.Events, err = s.Events.Search(ctx, viewer, q, limit); err != nil {
			return res, err
		}
	}
	if want("listings") {
		res.Listings, err = s.Listings.Search(ctx, viewer, q, limit)
	}
	return res, err
}
