// Package posts covers posts, comments, reactions, shares and the feed.
// This file holds the entities and the ports the use cases need; adapters live in postgres/ and httpapi/.
package posts

import (
	"context"
	"time"

	"zencial/internal/core"
)

type Post struct {
	ID, Body             string
	CreatedAt            time.Time
	EditedAt             *time.Time
	TargetType, TargetID string
	Author               core.UserRef
	Community            *CommunityRef // set for community posts
	Event                *EventRef     // set for event posts
	Wall                 *core.UserRef // set for profile posts: whose profile
	Media                []core.MediaRef
	Reactions            map[string]int
	MyReaction           *string
	CommentCount, Shares int
	Shareable            bool // false inside private communities and for non-public profile posts
	Shared               *SharedPost
	Listing              *ListingRef // set for the post announcing a listing in a group
	Music                *core.Track
	MusicStart           int // seconds into the preview where the post's clip starts
	Poll                 *Poll
}

// Poll is a single-choice vote on the question in the post's body.
type Poll struct {
	Options  []string
	Votes    []int // per option
	MyChoice *int  // index into Options
	EndsAt   time.Time
	Closed   bool
}

// ShowsResults hides how others voted until the viewer has, so the count doesn't sway them.
func (p Poll) ShowsResults() bool { return p.Closed || p.MyChoice != nil }

// PollNotice is due to a user: poll_ending in an announced poll's last day if they haven't voted, poll_result once a poll has ended.
type PollNotice struct{ Kind, PostID, AuthorID, UserID string }

type NewPoll struct {
	Options []string
	Days    int // how long it runs
}

type CommunityRef struct{ Slug, Name string }
type EventRef struct{ ID, Title string }

type ListingRef struct {
	ID, Title, Currency, Status string
	PriceMinor                  int64
	CoverID                     *string
}

// SharedPost is the original a share points at.
type SharedPost struct {
	ID, Body  string
	CreatedAt time.Time
	Author    core.UserRef
	Media     []core.MediaRef
}

type Comment struct {
	ID, PostID string
	ParentID   *string
	Body       string
	CreatedAt  time.Time
	Author     core.UserRef
	Reactions  map[string]int
	MyReaction *string
}

type NewPost struct {
	AuthorID, TargetType, TargetID, Body string
	MediaIDs                             []string
	SharedPostID                         *string
	MusicID                              *string
	Music                                *core.Track // looked up from MusicID by the use case
	MusicStart                           int
	Poll                                 *NewPoll
}

// Tracks looks up songs in the music catalogue; core.ErrNotFound for unknown ids.
type Tracks interface {
	Track(ctx context.Context, id string) (core.Track, error)
}

// Meta is what the rules need to know about an existing post.
type Meta struct {
	AuthorID, TargetType, TargetID string
	SharedPostID                   *string
	Visible                        bool
	Restricted                     bool // can't be shared: private community, or a profile post not for everyone
}

type CommentMeta struct {
	PostID, AuthorID string
	ParentID         *string
}

type FeedQuery struct {
	Top    bool // ranked by engagement and age instead of newest first
	Offset int  // paging for Top, which can't use keyset paging
	core.Page
}

type Repository interface {
	Feed(ctx context.Context, viewer string, q FeedQuery) ([]Post, error)
	ByTarget(ctx context.Context, viewer, ttype, tid string, p core.Page) ([]Post, error)
	Search(ctx context.Context, viewer, q string, limit int) ([]Post, error)
	Get(ctx context.Context, viewer, id string) (Post, error)
	Meta(ctx context.Context, viewer, id string) (Meta, error)
	CanPostTo(ctx context.Context, author, ttype, tid string) (bool, error)
	CanModerate(ctx context.Context, user, ttype, tid string) (bool, error)
	// AnnouncesPoll is true for those who run the supporters' community, posting in it: its members are told about the poll.
	AnnouncesPoll(ctx context.Context, user, ttype, tid string) (bool, error)
	// CommunityMembers returns the ids of a community's active members.
	CommunityMembers(ctx context.Context, community string) ([]string, error)
	// PollNotices lists the notices that are due and haven't been sent: to all members for an announced poll,
	// otherwise only the result, to the author and those who voted.
	PollNotices(ctx context.Context) ([]PollNotice, error)
	// Vote sets or changes user's choice; false when the poll has ended.
	Vote(ctx context.Context, user, postID string, choice int) (open bool, err error)
	OwnsMedia(ctx context.Context, user string, ids []string) (bool, error)
	Create(ctx context.Context, p NewPost) (string, error)
	// Update saves a new body and the order of the post's media; nil mediaIDs keeps the order.
	Update(ctx context.Context, id, body string, mediaIDs []string) error
	Delete(ctx context.Context, id string) error

	Comments(ctx context.Context, viewer, postID string, after *string, limit int) ([]Comment, error)
	Comment(ctx context.Context, viewer, id string) (Comment, error)
	CreateComment(ctx context.Context, postID, author string, parentID *string, body string) (string, error)
	CommentMeta(ctx context.Context, id string) (CommentMeta, error)
	DeleteComment(ctx context.Context, id string) error
	// FriendsByHandle returns the ids of user's accepted friends among handles.
	FriendsByHandle(ctx context.Context, user string, handles []string) ([]string, error)

	SubjectOwner(ctx context.Context, stype, id string) (owner, postID string, err error)
	React(ctx context.Context, user, stype, id, kind string) error
	Unreact(ctx context.Context, user, stype, id string) error
}
