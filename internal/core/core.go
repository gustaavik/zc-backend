// Package core is the shared kernel: the error model and the small value types
// that every feature's domain uses. It imports nothing from the outside world.
package core

import "context"

type Kind int

const (
	KindInvalid Kind = iota + 1
	KindNotFound
	KindForbidden
	KindUnauthorized
	KindConflict
)

// Error is a failure the client should see. Code is an i18n key the frontend translates.
type Error struct {
	Kind Kind
	Code string
}

func (e *Error) Error() string { return e.Code }

var (
	ErrNotFound     = &Error{KindNotFound, "not_found"}
	ErrForbidden    = &Error{KindForbidden, "forbidden"}
	ErrUnauthorized = &Error{KindUnauthorized, "unauthorized"}
)

func Invalid(code string) error  { return &Error{KindInvalid, code} }
func Conflict(code string) error { return &Error{KindConflict, code} }

// SupporterCommunity is the address of the private community for users with a paid membership.
const SupporterCommunity = "ezencials"

// UserRef is how a user appears inside other things: an author, a member, a sender.
type UserRef struct {
	ID, Handle, DisplayName string
	AvatarID                *string
	Verified, Supporter     bool
}

// MediaRef is an image or video attached to something. Width and Height are unknown until processed.
type MediaRef struct {
	ID, Kind, Status string
	Width, Height    *int
}

// Track is a song from the music catalogue, attached to a post. Cover is an image URL on the catalogue's CDN.
type Track struct{ ID, Title, Artist, Cover string }

// Page is keyset pagination: items older than Before (a UUIDv7 id), at most Limit.
type Page struct {
	Before *string
	Limit  int
}

// Notifier tells a user about activity on their things. It never fails the caller.
type Notifier interface {
	Notify(ctx context.Context, userID, actorID, kind, subjectType, subjectID string)
}
