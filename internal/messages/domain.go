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
	Sealed
}

type Message struct {
	ID, ConversationID, Body string
	CreatedAt                time.Time
	Sender                   core.UserRef
	Media                    *core.MediaRef
	Reactions                []Reaction
	Sealed
}

// Reaction is one member's emoji on a message: plain Emoji in a plaintext conversation, otherwise
// Ciphertext sealed with the message's own key, which the server can't read.
type Reaction struct {
	UserID, Emoji string
	Ciphertext    []byte
}

// ReactionEvent tells a member's open tabs that a reaction was set or, when Removed, taken away.
type ReactionEvent struct {
	ConversationID, MessageID string
	Reaction
	Removed bool
}

// Sealed is an end-to-end encrypted message as one reader sees it: the shared ciphertext and
// that reader's wrapped key. Both are nil for a plaintext message.
type Sealed struct{ Ciphertext, Key []byte }

// KeyPair is a user's E2E identity: the public key, and the private key sealed in the browser
// under a passphrase the server never sees.
type KeyPair struct{ PublicKey, SealedKey, Salt []byte }

// Outgoing is what a sender submits: plaintext Body, or Ciphertext plus one wrapped key per member.
type Outgoing struct {
	Body       string
	MediaID    *string
	Ciphertext []byte
	Keys       map[string][]byte
}

type Repository interface {
	List(ctx context.Context, viewer string) ([]Conversation, error)
	// Get finds a conversation the viewer is in.
	Get(ctx context.Context, viewer, id string) (Conversation, error)
	// Open returns the conversation with exactly these members, creating it if needed.
	// It fails with members_invalid when a member doesn't exist.
	Open(ctx context.Context, members []string) (string, error)
	IsMember(ctx context.Context, convID, user string) (bool, error)
	// Messages lists a conversation's messages with the viewer's wrapped keys.
	Messages(ctx context.Context, viewer, convID string, p core.Page) ([]Message, error)
	// Send stores a message; a media id that isn't the sender's own is dropped.
	Send(ctx context.Context, convID, sender string, m Outgoing) (string, error)
	// Message finds a message without any reader's key or its reactions.
	Message(ctx context.Context, id string) (Message, error)
	// AnyBlocked is true when there is a block, either way, between user and any of others.
	AnyBlocked(ctx context.Context, user string, others []string) (bool, error)
	MemberIDs(ctx context.Context, convID string) ([]string, error)
	DisplayName(ctx context.Context, user string) (string, error)
	MarkRead(ctx context.Context, convID, user string) error
	// SetReaction adds or replaces the user's reaction to a message.
	SetReaction(ctx context.Context, messageID string, r Reaction) error
	DeleteReaction(ctx context.Context, messageID, user string) error
	// KeyPair fails with core.ErrNotFound before the user has set one up.
	KeyPair(ctx context.Context, user string) (KeyPair, error)
	SetKeyPair(ctx context.Context, user string, k KeyPair) error
	// PublicKeys maps each member of the conversation who has a key to it.
	PublicKeys(ctx context.Context, convID string) (map[string][]byte, error)
}

// Live delivers a new message to a member's open tabs.
type Live interface {
	Message(userID string, m Message)
	Reaction(userID string, e ReactionEvent)
}

type Pusher interface {
	Push(ctx context.Context, userID, kind, actorName, url string)
}
