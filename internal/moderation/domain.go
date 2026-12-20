// Package moderation takes user reports and gives admins a queue to act on (DSA notice-and-action).
package moderation

import (
	"context"
	"time"

	"zencial/internal/core"
)

type Report struct {
	ID, SubjectType, SubjectID, Reason string
	CreatedAt                          time.Time
	Reporter                           core.UserRef
	Subject                            *Preview // nil when the content is already gone
}

// Preview shows an admin what was reported, whatever its type.
type Preview struct {
	Text, Author string
	Link         *string
}

type Repository interface {
	Create(ctx context.Context, reporter, subjectType, subjectID, reason string) error
	Open(ctx context.Context) ([]Report, error)
	Subject(ctx context.Context, reportID string) (subjectType, subjectID string, err error)
	// Remove deletes the reported content and its media, returning the media's storage keys.
	// Users are never deleted here; that is a manual decision.
	Remove(ctx context.Context, subjectType, subjectID string) (keys []string, err error)
	// Close resolves every open report about the same thing.
	Close(ctx context.Context, subjectType, subjectID, by, status string) error
	IsAdmin(ctx context.Context, user string) (bool, error)
}
