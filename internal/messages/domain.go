// Package messages handles private conversations (1:1 and small groups).
package messages

import (
	"context"
	"time"

	"zencial/internal/core"
)

type Conversation struct {
	ID            string
	LastMessageAt time.Time
	Members       []core.UserRef // everyone except the viewer
	Last          *Preview
	Unread        int
}

type Preview struct {
	Body, SenderID string
	CreatedAt      time.Time
	HasMedia       bool
}

type Message struct {
	ID, ConversationID, Body string
	CreatedAt                time.Time
	Sender                   core.UserRef
	Media                    *core.MediaRef
}

type Repository interface {
	List(ctx context.Context, viewer string) ([]Conversation, error)
	// Get finds a conversation the viewer is in.
	Get(ctx context.Context, viewer, id string) (Conversation, error)
	// Open returns the conversation with exactly these members, creating it if needed.
	// It fails with members_invalid when a member doesn't exist.
	Open(ctx context.Context, members []string) (string, error)
	IsMember(ctx context.Context, convID, user string) (bool, error)
	Messages(ctx context.Context, convID string, p core.Page) ([]Message, error)
	// Send stores a message; a media id that isn't the sender's own is dropped.
	Send(ctx context.Context, convID, sender, body string, mediaID *string) (string, error)
	Message(ctx context.Context, id string) (Message, error)
	MemberIDs(ctx context.Context, convID string) ([]string, error)
	DisplayName(ctx context.Context, user string) (string, error)
	MarkRead(ctx context.Context, convID, user string) error
}

// Live delivers a new message to a member's open tabs.
type Live interface {
	Message(userID string, m Message)
}

type Pusher interface {
	Push(ctx context.Context, userID, kind, actorName, url string)
}
