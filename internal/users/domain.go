// Package users serves profiles and the logged-in user's settings.
package users

import (
	"context"
	"time"

	"zencial/internal/core"
)

// Account is the logged-in user's own view of themselves.
type Account struct {
	ID, Email, Handle, DisplayName, Bio, Location, Locale string
	AvatarID, CoverID                                     *string
	IsAdmin, Verified, HasPassword                        bool
	Providers                                             []string // linked sign-in providers
	UnreadNotifications, UnreadMessages                   int
}

// Relation is the viewer's friendship with someone: self, friends, outgoing, incoming or none.
type Relation string

type Profile struct {
	ID, Handle, DisplayName, Bio, Location string
	AvatarID, CoverID                      *string
	Verified                               bool
	CreatedAt                              time.Time
	Friendship                             Relation
	FriendCount                            int
}

type Match struct {
	User       core.UserRef
	Friendship Relation
}

// Changes is a partial update; nil fields stay. An empty AvatarID/CoverID removes the image.
type Changes struct {
	DisplayName, Bio, Location, AvatarID, CoverID, Locale *string
}

type Repository interface {
	Account(ctx context.Context, id string) (Account, error)
	Profile(ctx context.Context, viewer, handle string) (Profile, error)
	Update(ctx context.Context, id string, c Changes) error
	Search(ctx context.Context, viewer, q string, limit int) ([]Match, error)
}
