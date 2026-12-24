// Package invites gates signup during the beta: admins make codes, and a new account needs one.
package invites

import (
	"context"
	"time"

	"zencial/internal/core"
)

type Invite struct {
	ID, Code, Note       string
	MaxUses, Uses        int
	ExpiresAt, RevokedAt *time.Time
	CreatedAt            time.Time
	Signups              []Signup // oldest first; deleted accounts are gone, so it can be shorter than Uses
}

type Signup struct {
	User    core.UserRef
	Revoked bool // a moderator closed the account
}

type Repository interface {
	List(ctx context.Context) ([]Invite, error)
	Create(ctx context.Context, by string, in Invite) (Invite, error)
	Revoke(ctx context.Context, id string) error
	IsAdmin(ctx context.Context, user string) (bool, error)
}
