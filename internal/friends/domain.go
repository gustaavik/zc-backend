// Package friends handles friend requests and friend lists.
package friends

import (
	"context"

	"zencial/internal/core"
)

type Requests struct{ Incoming, Outgoing []core.UserRef }

type Repository interface {
	// Friends lists userID's friends, or none if their friends_visibility hides them from viewer.
	Friends(ctx context.Context, viewer, userID string) ([]core.UserRef, error)
	// TakesRequests is false when userID's requests_from doesn't let from ask them.
	TakesRequests(ctx context.Context, from, userID string) (bool, error)
	Requests(ctx context.Context, userID string) (Requests, error)
	// Accept turns them→me's pending request into a friendship; false if there was none.
	Accept(ctx context.Context, me, them string) (bool, error)
	// Request asks them; false if a request already exists.
	Request(ctx context.Context, me, them string) (bool, error)
	// Remove unfriends, cancels or declines.
	Remove(ctx context.Context, me, them string) error
}
