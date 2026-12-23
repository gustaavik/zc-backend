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
	AuthorID     string
	Revoked      bool // the author's access is revoked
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
	// SetAccess revokes or restores a user's access; core.ErrNotFound when it already is that way.
	SetAccess(ctx context.Context, user string, revoked bool) (Contact, error)
	// Parties returns who wrote the subject (nil when it's gone) and the open reports about it.
	Parties(ctx context.Context, subjectType, subjectID string) (author *Contact, notices []Notice, err error)
}

// Contact is where a moderation email goes, in the user's language.
type Contact struct{ Email, Locale string }

// Notice is an open report: who sent it and what they said.
type Notice struct {
	Contact
	Reason string
}

type Mailer interface {
	Send(to, subject, body string) error
}
