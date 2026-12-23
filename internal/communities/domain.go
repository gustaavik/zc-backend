// Package communities handles groups: create, join, members and moderation roles.
package communities

import (
	"context"
	"time"

	"zencial/internal/core"
)

type Community struct {
	ID, Slug, Name, Description, Visibility string
	AvatarID, CoverID                       *string
	CreatedAt                               time.Time
	MemberCount                             int
	MyRole                                  *string // owner, moderator, member, pending, or nil when not joined
	ViewerSupports                          bool    // the viewer has a paid membership
}

// SupportersOnly communities let supporters in without approval, and nobody else.
func (c Community) SupportersOnly() bool { return c.Slug == core.SupporterCommunity }

func (c Community) CanJoin() bool { return !c.SupportersOnly() || c.ViewerSupports }

type Member struct {
	User core.UserRef
	Role string
}

// Fields is a partial edit; nil fields stay. An empty AvatarID/CoverID removes the image.
type Fields struct {
	Name, Description, Visibility, AvatarID, CoverID *string
}

type ListQuery struct {
	Mine  bool   // only joined ones
	Q     string // search
	Limit int
}

type Repository interface {
	IsAdmin(ctx context.Context, user string) (bool, error)
	List(ctx context.Context, viewer string, q ListQuery) ([]Community, error)
	Search(ctx context.Context, viewer, q string, limit int) ([]Community, error)
	Get(ctx context.Context, viewer, slug string) (Community, error)
	// Create also makes the owner a member.
	Create(ctx context.Context, owner, slug string, f Fields) error
	// Role is the user's active role, or "" when not an active member.
	Role(ctx context.Context, user, slug string) (id, role string, err error)
	Update(ctx context.Context, id, by string, f Fields) error
	// Join is instant for public communities and the supporters' one, and a request for private ones.
	Join(ctx context.Context, user, slug string) error
	Leave(ctx context.Context, id, user string) error
	Members(ctx context.Context, id, status string) ([]Member, error)
	// SetMember approves or re-roles a member; only an owner (byRole) may change a moderator.
	SetMember(ctx context.Context, id, user, role, byRole string) error
	// Kick removes a member, or a moderator when by is the owner; never the owner.
	Kick(ctx context.Context, id, user, byRole string) error
}
