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

// Sanction is something a moderator did about a user. Kind is warning, suspension, restored, content_removed
// or renamed.
type Sanction struct {
	Kind, Reason, Note string
	Until              *time.Time // when a suspension ends; nil is until an admin lifts it
	By                 *core.UserRef
	CreatedAt          time.Time
	NewName            string // for the email when renamed; the history has it in Note
}

// PastReport is a report about something the user made, or about them.
type PastReport struct {
	SubjectType, Reason, Status string
	CreatedAt                   time.Time
}

// History is what an admin needs to judge a user.
type History struct {
	Revoked   bool
	Until     *time.Time
	Sanctions []Sanction
	Reports   []PastReport
}

type Suspended struct {
	User   core.UserRef // with the real name, even when others don't see it
	Reason string
	Until  *time.Time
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
	// Suspend revokes a user's access and records why; core.ErrNotFound when it already is revoked.
	Suspend(ctx context.Context, by, user string, x Sanction) (Contact, error)
	// Restore gives access back; core.ErrNotFound when it isn't revoked.
	Restore(ctx context.Context, by, user string) error
	Warn(ctx context.Context, by, user string, x Sanction) (Contact, error)
	// Rename changes both names and records the old ones; core.ErrNotFound when they already are so.
	Rename(ctx context.Context, by, user, handle, name string, x Sanction) (Contact, error)
	// RemoveAll deletes the user's posts, comments, listings without an open order, and events, and resolves the
	// reports about them. It returns the storage keys to delete and those reports by subject type.
	RemoveAll(ctx context.Context, by, user string) (keys []string, author Contact, notices map[string][]Notice, err error)
	History(ctx context.Context, user string) (History, error)
	Suspended(ctx context.Context) ([]Suspended, error)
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
