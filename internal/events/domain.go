// Package events handles events and RSVPs.
package events

import (
	"context"
	"time"

	"zencial/internal/core"
)

type Event struct {
	ID, Title, Description, Location string
	Visibility                       string // public or invite_only
	StartsAt                         time.Time
	EndsAt                           *time.Time
	CoverID                          *string
	Host                             core.UserRef
	Community                        *CommunityRef
	Going, Interested                int
	MyRSVP                           *string
	// CanInvite: the host always; to a public event also anyone else, or the members if it's in a community.
	CanInvite bool
}

type CommunityRef struct{ Slug, Name string }

type Attendee struct {
	User   core.UserRef
	Status string
}

// Fields is a new event or a partial edit; nil fields stay. An empty CoverID removes the cover.
// A nil EndsAt next to a StartsAt removes the end time: the two are edited together.
type Fields struct {
	Title, Description, Location *string
	StartsAt, EndsAt             *time.Time
	CoverID, CommunityID         *string
	Visibility                   *string
}

type ListQuery struct {
	Past, Mine   bool
	Community, Q string
	Limit        int
}

// Repository reads respect visibility: events of private communities exist only for their members.
type Repository interface {
	List(ctx context.Context, viewer string, q ListQuery) ([]Event, error)
	Search(ctx context.Context, viewer, q string, limit int) ([]Event, error)
	Get(ctx context.Context, viewer, id string) (Event, error)
	HostID(ctx context.Context, id string) (string, error)
	IsMember(ctx context.Context, user, communityID string) (bool, error)
	IsAdmin(ctx context.Context, user string) (bool, error)
	// Create stores the event with the host going.
	Create(ctx context.Context, host string, f Fields) (string, error)
	Update(ctx context.Context, id, host string, f Fields) error
	Delete(ctx context.Context, id string) error
	SetRSVP(ctx context.Context, id, user, status string) error
	ClearRSVP(ctx context.Context, id, user string) error
	Attendees(ctx context.Context, viewer, id string) ([]Attendee, error)
	// Invite adds the community's active members (community events) or by's friends among users,
	// and returns those newly invited.
	Invite(ctx context.Context, id, by string, users []string) ([]string, error)
	// Uninvite also clears the user's RSVP.
	Uninvite(ctx context.Context, id, user string) error
	// Invites are all of them for the host, and viewer's own for others.
	Invites(ctx context.Context, viewer, id string) ([]core.UserRef, error)
}
