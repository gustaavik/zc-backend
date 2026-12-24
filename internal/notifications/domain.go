// Package notifications stores activity notifications and delivers them live or by push.
package notifications

import (
	"context"
	"time"

	"zencial/internal/core"
)

type Notification struct {
	ID, Kind, SubjectType, SubjectID string
	CreatedAt                        time.Time
	Read                             bool
	Actor                            *core.UserRef // nil for system notifications
	Winner                           *string       // of the poll, for poll_result; nil if the poll is gone
	Slug                             *string       // of the community, for a community subject; nil if it's gone
}

type Repository interface {
	// Insert stores the notification and returns the name for the push text (the actor's, or the winning answer for
	// poll_result) and the path to open: the community's for a community subject, else the actor's profile.
	// core.ErrNotFound means it was left out: the same person's reactions to one post, and invites to one thing, count once a day.
	Insert(ctx context.Context, userID, actorID, kind, subjectType, subjectID string) (actorName, url string, err error)
	List(ctx context.Context, userID string, p core.Page) ([]Notification, error)
	MarkAllRead(ctx context.Context, userID string) error
}

// Live tells a user's open tabs that something new arrived.
type Live interface {
	Notification(userID, kind string)
}

// Pusher delivers a notification to the user's devices (Web Push and the native app).
type Pusher interface {
	Push(ctx context.Context, userID, kind, actorName, url string)
}
